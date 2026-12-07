package vaultsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	// hostConflictRe matches any character outside [a-z0-9-].
	hostConflictRe = regexp.MustCompile(`[^a-z0-9-]`)

	// testConflictCopyPreHook is called before resolving an unmerged path.
	testConflictCopyPreHook func(p string) error

	// testConflictCopyPostHook is called after resolving an unmerged path.
	testConflictCopyPostHook func(p string) error

	// testRebaseContinueHook is called before rebase --continue for tests.
	testRebaseContinueHook func() error

	// testNowFunc overrides time.Now in tests.
	testNowFunc func() time.Time
)

// SetTestConflictCopyPostHook sets testConflictCopyPostHook for tests.
func SetTestConflictCopyPostHook(fn func(p string) error) {
	testConflictCopyPostHook = fn
}

// SetTestRebaseContinueHook sets testRebaseContinueHook for tests.
func SetTestRebaseContinueHook(fn func() error) {
	testRebaseContinueHook = fn
}

// unmergedPaths returns the sorted list of unmerged paths (diff-filter=U)
// from the index, slash-separated.
func (r *runner) unmergedPaths(ctx context.Context) ([]string, error) {
	out, err := r.gitCall(ctx, call{args: []string{"diff", "--name-only", "--diff-filter=U", "-z"}})
	if err != nil {
		return nil, wrap("diff --name-only", err)
	}
	parts := strings.Split(out, "\x00")
	var paths []string
	for _, p := range parts {
		if p != "" {
			paths = append(paths, filepath.ToSlash(p))
		}
	}
	sort.Strings(paths)
	return paths, nil
}

// stageBlob reads blob contents at stage (2 or 3) for path p.
// It returns (bytes, true, nil) if present, (nil, false, nil) if not in that stage,
// or an error if git failed unexpectedly.
func (r *runner) stageBlob(ctx context.Context, stage int, p string) ([]byte, bool, error) {
	var buf bytes.Buffer
	_, err := r.gitCall(ctx, call{
		args:   []string{"cat-file", "blob", fmt.Sprintf(":%d:%s", stage, p)},
		stdout: &buf,
	})
	if err == nil {
		return buf.Bytes(), true, nil
	}
	var ce *cmdError
	if errors.As(err, &ce) && (strings.Contains(ce.stderr, "not at stage") || strings.Contains(ce.stderr, "does not exist in the index") || strings.Contains(ce.stderr, "not in the index")) {
		return nil, false, nil
	}
	return nil, false, wrap("cat-file blob", err)
}

// conflictHost returns commitHost() lower-cased with any character outside
// [a-z0-9-] replaced by "-".
func conflictHost() string {
	h := strings.ToLower(commitHost())
	clean := hostConflictRe.ReplaceAllString(h, "-")
	if clean == "" {
		return "localhost"
	}
	return clean
}

// conflictCopyCandidate finds an available conflict copy path for relPath.
// Format: <stem>.conflict-<host>-<YYYYMMDD>-<HHMMSS><ext>
// (-2, -3... before <ext> when taken).
func (r *runner) conflictCopyCandidate(relPath string, alreadyCreated []string) (string, error) {
	now := time.Now()
	if testNowFunc != nil {
		now = testNowFunc()
	}
	timeStr := now.Format("20060102-150405")
	host := conflictHost()

	dir := path.Dir(relPath)
	base := path.Base(relPath)
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)

	prefix := ""
	if dir != "." && dir != "" {
		prefix = dir + "/"
	}

	targetDir := filepath.Join(r.o.Dir, filepath.FromSlash(dir))
	entries, _ := os.ReadDir(targetDir)

	isTaken := func(name, full, rel string) bool {
		for _, taken := range alreadyCreated {
			if strings.EqualFold(taken, rel) {
				return true
			}
		}
		for _, entry := range entries {
			if strings.EqualFold(entry.Name(), name) {
				return true
			}
		}
		if _, err := os.Lstat(full); !os.IsNotExist(err) {
			return true
		}
		return false
	}

	buildCandidate := func(seq int) (string, string, string) {
		var candidateName string
		if seq == 1 {
			candidateName = fmt.Sprintf("%s.conflict-%s-%s%s", stem, host, timeStr, ext)
		} else {
			candidateName = fmt.Sprintf("%s.conflict-%s-%s-%d%s", stem, host, timeStr, seq, ext)
		}
		relCandidate := prefix + candidateName
		full := filepath.Join(r.o.Dir, filepath.FromSlash(relCandidate))
		return relCandidate, candidateName, full
	}

	for seq := 1; ; seq++ {
		relCandidate, candidateName, full := buildCandidate(seq)
		if !isTaken(candidateName, full, relCandidate) {
			return relCandidate, nil
		}
	}
}

const (
	keptRefPrefix = "refs/lw/kept/"
	maxKeptRefs   = 20
)

// replayingCommitTime returns the committer unix timestamp of the local commit
// currently being replayed by git rebase.
func (r *runner) replayingCommitTime(ctx context.Context) (int64, error) {
	out, err := r.out(ctx, "show", "-s", "--format=%ct", "REBASE_HEAD")
	if err != nil {
		p, perr := r.gitPath(ctx, "rebase-merge/stopped-sha")
		if perr != nil {
			return 0, err
		}
		b, rerr := os.ReadFile(p)
		if rerr != nil {
			return 0, err
		}
		sha := strings.TrimSpace(string(b))
		if sha == "" {
			return 0, err
		}
		out, err = r.out(ctx, "show", "-s", "--format=%ct", sha)
		if err != nil {
			return 0, err
		}
	}
	ts, err := strconv.ParseInt(strings.TrimSpace(out), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("vaultsync: parse replaying commit time %q: %w", out, err)
	}
	return ts, nil
}

// remotePathCommit returns the committer unix timestamp and 7-char sha of the
// last commit on HEAD that touched path p.
func (r *runner) remotePathCommit(ctx context.Context, p string) (int64, string, error) {
	out, err := r.out(ctx, "log", "-1", "--format=%ct %H", "HEAD", "--", p)
	if err != nil {
		return 0, "", err
	}
	fields := strings.Fields(out)
	if len(fields) != 2 {
		return 0, "", fmt.Errorf("vaultsync: unexpected git log output %q for %s", out, p)
	}
	ts, err := strconv.ParseInt(fields[0], 10, 64)
	if err != nil {
		return 0, "", fmt.Errorf("vaultsync: parse remote commit time %q: %w", fields[0], err)
	}
	sha7 := fields[1]
	if len(sha7) > 7 {
		sha7 = sha7[:7]
	}
	return ts, sha7, nil
}

// ensureKeptRef creates refs/lw/kept/<YYYYMMDD-HHMMSS> (UTC, with -2, -3...
// suffix when taken) pointing at pre, once per rebase.
func (r *runner) ensureKeptRef(ctx context.Context, pre string, keptRef *string) (string, error) {
	if *keptRef != "" {
		return *keptRef, nil
	}
	now := time.Now()
	if testNowFunc != nil {
		now = testNowFunc()
	}
	base := keptRefPrefix + now.UTC().Format("20060102-150405")
	name := base
	for n := 2; r.hasRef(ctx, name); n++ {
		name = fmt.Sprintf("%s-%d", base, n)
	}
	if _, err := r.out(ctx, "update-ref", name, pre); err != nil {
		return "", err
	}
	*keptRef = name
	return name, nil
}

// pruneKeptRefs deletes all but the newest maxKeptRefs refs under refs/lw/kept/
// by name order.
func (r *runner) pruneKeptRefs(ctx context.Context) {
	out, err := r.out(ctx, "for-each-ref", "--format=%(refname)", keptRefPrefix)
	if err != nil || out == "" {
		return
	}
	var refs []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			refs = append(refs, line)
		}
	}
	sort.Strings(refs)
	if len(refs) <= maxKeptRefs {
		return
	}
	for _, ref := range refs[:len(refs)-maxKeptRefs] {
		_, _ = r.out(ctx, "update-ref", "-d", ref)
	}
}

// resolveConflictPaths resolves each unmerged path in unmerged.
// Paths matched by NewestWins (checked before ConflictCopy) keep the side
// whose last commit is newer (088 A1). Other paths use conflict copy (083 S1b):
//   - both exist: write this PC's bytes (stage 3) to conflict copy, git add copy;
//     write remote bytes (stage 2) to p, git add p.
//   - stage 3 only: this PC edited, remote deleted. Write stage 3 bytes to p, git add p.
//   - stage 2 only: remote edited, this PC deleted. Write stage 2 bytes to p, git add p.
//
// Returns the conflict copies created and newest-wins resolutions recorded.
func (r *runner) resolveConflictPaths(ctx context.Context, unmerged []string, allCopies []string, createdFiles *[]string, pre string, keptRef *string) ([]string, []KeptNewest, error) {
	var copies []string
	var kept []KeptNewest
	for _, p := range unmerged {
		if testConflictCopyPreHook != nil {
			if err := testConflictCopyPreHook(p); err != nil {
				return nil, nil, err
			}
		}
		b2, has2, err := r.stageBlob(ctx, 2, p)
		if err != nil {
			return nil, nil, err
		}
		b3, has3, err := r.stageBlob(ctx, 3, p)
		if err != nil {
			return nil, nil, err
		}

		absP := filepath.Join(r.o.Dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(absP), 0o755); err != nil {
			return nil, nil, fmt.Errorf("vaultsync: %w", err)
		}

		newest := r.o.NewestWins != nil && r.o.NewestWins(p)

		switch {
		case has2 && has3 && newest:
			localTS, err := r.replayingCommitTime(ctx)
			if err != nil {
				return nil, nil, err
			}
			remoteTS, remoteSHA7, err := r.remotePathCommit(ctx, p)
			if err != nil {
				return nil, nil, err
			}
			if localTS >= remoteTS {
				if err := os.WriteFile(absP, b3, 0o644); err != nil {
					return nil, nil, fmt.Errorf("vaultsync: %w", err)
				}
				if _, err := r.out(ctx, "add", p); err != nil {
					return nil, nil, err
				}
				kept = append(kept, KeptNewest{
					Path:   p,
					Winner: "local",
					Other:  "commit " + remoteSHA7,
				})
			} else {
				ref, err := r.ensureKeptRef(ctx, pre, keptRef)
				if err != nil {
					return nil, nil, err
				}
				if err := os.WriteFile(absP, b2, 0o644); err != nil {
					return nil, nil, fmt.Errorf("vaultsync: %w", err)
				}
				if _, err := r.out(ctx, "add", p); err != nil {
					return nil, nil, err
				}
				kept = append(kept, KeptNewest{
					Path:   p,
					Winner: "remote",
					Other:  ref,
				})
			}

		case has2 && has3:
			// Both edited:
			// Safety property: Write conflict copy to disk and git add it
			// BEFORE overwriting note path p with remote's bytes.
			candidate, err := r.conflictCopyCandidate(p, append(allCopies, copies...))
			if err != nil {
				return nil, nil, err
			}
			absCopy := filepath.Join(r.o.Dir, filepath.FromSlash(candidate))
			if err := os.MkdirAll(filepath.Dir(absCopy), 0o755); err != nil {
				return nil, nil, fmt.Errorf("vaultsync: %w", err)
			}
			if err := os.WriteFile(absCopy, b3, 0o644); err != nil {
				return nil, nil, fmt.Errorf("vaultsync: %w", err)
			}
			*createdFiles = append(*createdFiles, absCopy)
			if _, err := r.out(ctx, "add", candidate); err != nil {
				return nil, nil, err
			}

			// Now overwrite note path p with remote's bytes
			if err := os.WriteFile(absP, b2, 0o644); err != nil {
				return nil, nil, fmt.Errorf("vaultsync: %w", err)
			}
			if _, err := r.out(ctx, "add", p); err != nil {
				return nil, nil, err
			}
			copies = append(copies, candidate)

		case has3 && !has2:
			// Remote deleted, this PC edited: edit wins (keep this PC's bytes)
			if err := os.WriteFile(absP, b3, 0o644); err != nil {
				return nil, nil, fmt.Errorf("vaultsync: %w", err)
			}
			if _, err := r.out(ctx, "add", p); err != nil {
				return nil, nil, err
			}

		case has2 && !has3:
			// This PC deleted, remote edited: edit wins (keep remote's bytes)
			if err := os.WriteFile(absP, b2, 0o644); err != nil {
				return nil, nil, fmt.Errorf("vaultsync: %w", err)
			}
			if _, err := r.out(ctx, "add", p); err != nil {
				return nil, nil, err
			}

		default:
			_ = os.Remove(absP)
			_, _ = r.out(ctx, "rm", "-f", "--ignore-unmatch", p)
		}

		if testConflictCopyPostHook != nil {
			if err := testConflictCopyPostHook(p); err != nil {
				return nil, nil, err
			}
		}
	}
	return copies, kept, nil
}

// continueOrSkip continues the rebase or skips the commit if it became empty.
func (r *runner) continueOrSkip(ctx context.Context) error {
	// Check if there are staged changes relative to HEAD
	_, diffErr := r.gitCall(ctx, call{args: []string{"diff", "--cached", "--quiet"}})
	if diffErr == nil {
		// Nothing staged: commit became empty. Skip it.
		_, serr := r.gitCall(ctx, call{
			args: []string{"-c", "rebase.autoStash=false", "-c", "rebase.updateRefs=false", "-c", "rerere.enabled=false",
				"-c", "core.editor=true", "rebase", "--skip"},
			env: []string{"GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true"},
		})
		if serr != nil {
			if !r.gitRebaseRunning(ctx) {
				return wrap("rebase --skip", serr)
			}
			unmerged, _ := r.unmergedPaths(ctx)
			if len(unmerged) == 0 {
				return wrap("rebase --skip", serr)
			}
		}
		return nil
	}

	// Changes are staged: continue rebase
	var cerr error
	if testRebaseContinueHook != nil {
		cerr = testRebaseContinueHook()
	}
	if cerr == nil {
		_, cerr = r.gitCall(ctx, call{
			args: []string{"-c", "rebase.autoStash=false", "-c", "rebase.updateRefs=false", "-c", "rerere.enabled=false",
				"-c", "core.editor=true", "rebase", "--continue"},
			env: []string{"GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true"},
		})
	}
	if cerr != nil {
		if !r.gitRebaseRunning(ctx) {
			return wrap("rebase --continue", cerr)
		}
		// If rebase is still running, check if it failed because the commit was empty
		var ce *cmdError
		if errors.As(cerr, &ce) && (strings.Contains(ce.stderr, "empty") || strings.Contains(ce.stderr, "No changes")) {
			_, serr := r.gitCall(ctx, call{
				args: []string{"-c", "rebase.autoStash=false", "-c", "rebase.updateRefs=false", "-c", "rerere.enabled=false",
					"-c", "core.editor=true", "rebase", "--skip"},
				env: []string{"GIT_EDITOR=true", "GIT_SEQUENCE_EDITOR=true"},
			})
			if serr != nil {
				if !r.gitRebaseRunning(ctx) {
					return wrap("rebase --skip", serr)
				}
				unmerged, _ := r.unmergedPaths(ctx)
				if len(unmerged) == 0 {
					return wrap("rebase --skip", serr)
				}
			}
			return nil
		}
		unmerged, _ := r.unmergedPaths(ctx)
		if len(unmerged) == 0 {
			return wrap("rebase --continue", cerr)
		}
	}
	return nil
}
