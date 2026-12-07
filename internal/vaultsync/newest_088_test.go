package vaultsync

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func newestSettingsPred(p string) bool {
	return p == ".gitignore" || strings.HasPrefix(p, ".obsidian/")
}

func newestNotePred(p string) bool {
	return strings.HasPrefix(p, "notes/")
}

func commitAt(t *testing.T, dir, remote string, files map[string]string, when time.Time, push bool) {
	t.Helper()
	for rel, body := range files {
		put(t, dir, rel, body)
	}
	ts := when.UTC().Format(time.RFC3339)
	t.Setenv("GIT_AUTHOR_DATE", ts)
	t.Setenv("GIT_COMMITTER_DATE", ts)
	if c, err := CommitWork(opts(dir, remote), "lw sync"); err != nil || !c {
		t.Fatalf("CommitWork(%s) = %v, %v", dir, c, err)
	}
	if push {
		if st, err := Push(t.Context(), opts(dir, remote)); err != nil || st.Pushed != 1 {
			t.Fatalf("Push(%s) = %+v, %v", dir, st, err)
		}
	}
}

func listKeptRefs(t *testing.T, dir string) []string {
	t.Helper()
	out := git(t, dir, "for-each-ref", "--format=%(refname)", "refs/lw/kept/")
	if out == "" {
		return nil
	}
	refs := strings.Split(out, "\n")
	sort.Strings(refs)
	return refs
}

func hasConflictCopyFile(t *testing.T, dir string) bool {
	t.Helper()
	found := false
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() && strings.Contains(d.Name(), ".conflict-") {
			found = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

// A1-1: remote commit time later -> remote bytes kept, local saved in refs/lw/kept/*, no conflict copy.
func TestNewestWinsRemoteNewer(t *testing.T) {
	hermetic(t)
	p := newPair(t)

	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	commitAt(t, p.a, p.remote, map[string]string{".obsidian/graph.json": `{"v":0}` + "\n"}, t0, true)
	if _, err := Pull(t.Context(), opts(p.b, p.remote), 1); err != nil {
		t.Fatalf("B initial Pull: %v", err)
	}

	localBytes := `{"v":"local-older"}` + "\n"
	remoteBytes := `{"v":"remote-newer"}` + "\n"
	commitAt(t, p.b, p.remote, map[string]string{".obsidian/graph.json": localBytes}, t0.Add(1*time.Minute), false)
	commitAt(t, p.a, p.remote, map[string]string{".obsidian/graph.json": remoteBytes}, t0.Add(5*time.Minute), true)

	o := opts(p.b, p.remote)
	o.NewestWins = newestSettingsPred
	st, err := Pull(t.Context(), o, 1)
	if err != nil {
		t.Fatalf("B Pull: %v", err)
	}

	if got := readFile(t, filepath.Join(p.b, ".obsidian/graph.json")); got != remoteBytes {
		t.Fatalf("graph.json = %q, want remote %q", got, remoteBytes)
	}
	refs := listKeptRefs(t, p.b)
	if len(refs) != 1 {
		t.Fatalf("refs/lw/kept/ = %v, want 1 ref", refs)
	}
	if got := gitRaw(t, p.b, "show", refs[0]+":.obsidian/graph.json"); got != localBytes {
		t.Fatalf("git show %s:.obsidian/graph.json = %q, want local %q", refs[0], got, localBytes)
	}
	if len(st.KeptNewest) != 1 {
		t.Fatalf("KeptNewest = %+v, want 1 entry", st.KeptNewest)
	}
	k := st.KeptNewest[0]
	if k.Path != ".obsidian/graph.json" || k.Winner != "remote" || k.Other != refs[0] {
		t.Fatalf("KeptNewest[0] = %+v, want {.obsidian/graph.json remote %s}", k, refs[0])
	}
	if hasConflictCopyFile(t, p.b) {
		t.Fatal("unexpected *.conflict-* file written for NewestWins path")
	}
}

// A1-2: local commit time later -> local bytes kept, Winner "local", Other starts "commit ", no new ref.
func TestNewestWinsLocalNewer(t *testing.T) {
	hermetic(t)
	p := newPair(t)

	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	commitAt(t, p.a, p.remote, map[string]string{".obsidian/graph.json": `{"v":0}` + "\n"}, t0, true)
	if _, err := Pull(t.Context(), opts(p.b, p.remote), 1); err != nil {
		t.Fatalf("B initial Pull: %v", err)
	}

	remoteBytes := `{"v":"remote-older"}` + "\n"
	localBytes := `{"v":"local-newer"}` + "\n"
	commitAt(t, p.a, p.remote, map[string]string{".obsidian/graph.json": remoteBytes}, t0.Add(1*time.Minute), true)
	commitAt(t, p.b, p.remote, map[string]string{".obsidian/graph.json": localBytes}, t0.Add(5*time.Minute), false)

	remoteSHA := git(t, p.a, "rev-parse", "HEAD")

	o := opts(p.b, p.remote)
	o.NewestWins = newestSettingsPred
	st, err := Pull(t.Context(), o, 1)
	if err != nil {
		t.Fatalf("B Pull: %v", err)
	}

	if got := readFile(t, filepath.Join(p.b, ".obsidian/graph.json")); got != localBytes {
		t.Fatalf("graph.json = %q, want local %q", got, localBytes)
	}
	if refs := listKeptRefs(t, p.b); len(refs) != 0 {
		t.Fatalf("unexpected kept refs: %v", refs)
	}
	if len(st.KeptNewest) != 1 {
		t.Fatalf("KeptNewest = %+v, want 1 entry", st.KeptNewest)
	}
	k := st.KeptNewest[0]
	wantOther := "commit " + remoteSHA[:7]
	if k.Path != ".obsidian/graph.json" || k.Winner != "local" || k.Other != wantOther {
		t.Fatalf("KeptNewest[0] = %+v, want {.obsidian/graph.json local %s}", k, wantOther)
	}
	if hasConflictCopyFile(t, p.b) {
		t.Fatal("unexpected *.conflict-* file written for NewestWins path")
	}
}

// A1-3: same rebase clashes on notes/a.md and .obsidian/graph.json -> note gets conflict copy, graph.json newest-wins, both reported.
func TestNewestWinsMixedWithNote(t *testing.T) {
	hermetic(t)
	p := newPair(t)

	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	commitAt(t, p.a, p.remote, map[string]string{
		".obsidian/graph.json": `{"v":0}` + "\n",
		"notes/a.md":           "base\n",
	}, t0, true)
	if _, err := Pull(t.Context(), opts(p.b, p.remote), 1); err != nil {
		t.Fatalf("B initial Pull: %v", err)
	}

	commitAt(t, p.a, p.remote, map[string]string{
		".obsidian/graph.json": `{"v":"remote-older"}` + "\n",
		"notes/a.md":           "remote note\n",
	}, t0.Add(1*time.Minute), true)
	commitAt(t, p.b, p.remote, map[string]string{
		".obsidian/graph.json": `{"v":"local-newer"}` + "\n",
		"notes/a.md":           "local note\n",
	}, t0.Add(5*time.Minute), false)

	o := opts(p.b, p.remote)
	o.NewestWins = newestSettingsPred
	o.ConflictCopy = newestNotePred
	st, err := Pull(t.Context(), o, 1)
	if err != nil {
		t.Fatalf("B Pull: %v", err)
	}

	if got := readFile(t, filepath.Join(p.b, ".obsidian/graph.json")); got != `{"v":"local-newer"}`+"\n" {
		t.Fatalf("graph.json = %q, want local-newer", got)
	}
	if got := readFile(t, filepath.Join(p.b, "notes/a.md")); got != "remote note\n" {
		t.Fatalf("notes/a.md = %q, want remote note", got)
	}
	if len(st.ConflictCopies) != 1 || !strings.HasPrefix(st.ConflictCopies[0], "notes/a.conflict-") {
		t.Fatalf("ConflictCopies = %v, want 1 copy of notes/a.md", st.ConflictCopies)
	}
	if got := readFile(t, filepath.Join(p.b, st.ConflictCopies[0])); got != "local note\n" {
		t.Fatalf("conflict copy = %q, want local note", got)
	}
	if len(st.KeptNewest) != 1 || st.KeptNewest[0].Path != ".obsidian/graph.json" || st.KeptNewest[0].Winner != "local" {
		t.Fatalf("KeptNewest = %+v, want graph.json local", st.KeptNewest)
	}
}

// A1-4: clash on .obsidian/app.json AND wiki/x.md -> ErrDiverged, tree and HEAD unchanged, no refs/lw/kept/* left.
func TestNewestWinsWikiStillRefuses(t *testing.T) {
	hermetic(t)
	p := newPair(t)

	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	commitAt(t, p.a, p.remote, map[string]string{
		".obsidian/app.json": `{"a":0}` + "\n",
		"wiki/x.md":          "base\n",
	}, t0, true)
	if _, err := Pull(t.Context(), opts(p.b, p.remote), 1); err != nil {
		t.Fatalf("B initial Pull: %v", err)
	}

	// Put app.json in commit 1 (remote newer, would create kept ref if resolved)
	// and wiki/x.md in commit 2 (unresolvable -> giveUp must remove kept ref too).
	commitAt(t, p.a, p.remote, map[string]string{
		".obsidian/app.json": `{"a":"remote"}` + "\n",
		"wiki/x.md":          "remote wiki\n",
	}, t0.Add(5*time.Minute), true)
	commitAt(t, p.b, p.remote, map[string]string{
		".obsidian/app.json": `{"a":"local"}` + "\n",
	}, t0.Add(1*time.Minute), false)
	commitAt(t, p.b, p.remote, map[string]string{
		"wiki/x.md": "local wiki\n",
	}, t0.Add(2*time.Minute), false)

	headBefore := git(t, p.b, "rev-parse", "HEAD")
	treeBefore := workTree(t, p.b)

	o := opts(p.b, p.remote)
	o.NewestWins = newestSettingsPred
	o.ConflictCopy = newestNotePred
	_, err := Pull(t.Context(), o, 1)
	if !errors.Is(err, ErrDiverged) {
		t.Fatalf("Pull err = %v, want ErrDiverged", err)
	}
	if got := git(t, p.b, "rev-parse", "HEAD"); got != headBefore {
		t.Fatalf("HEAD moved: %s, want %s", got, headBefore)
	}
	sameTree(t, workTree(t, p.b), treeBefore, "after refused mixed rebase")
	if refs := listKeptRefs(t, p.b); len(refs) != 0 {
		t.Fatalf("refs/lw/kept/ left behind on giveUp: %v", refs)
	}
}

// A1-5: after more than 20 remote-wins rebases, only the newest 20 refs under refs/lw/kept/ remain.
func TestNewestWinsKeepsTwentyRefs(t *testing.T) {
	hermetic(t)
	p := newPair(t)

	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	commitAt(t, p.a, p.remote, map[string]string{".obsidian/graph.json": `{"v":0}` + "\n"}, t0, true)
	if _, err := Pull(t.Context(), opts(p.b, p.remote), 1); err != nil {
		t.Fatalf("B initial Pull: %v", err)
	}

	// Pre-populate 21 older refs under refs/lw/kept/ plus trigger one more rebase -> 22 total -> pruned to 20.
	baseHead := git(t, p.b, "rev-parse", "HEAD")
	for i := 1; i <= 21; i++ {
		ref := fmt.Sprintf("refs/lw/kept/20261201-0000%02d", i)
		git(t, p.b, "update-ref", ref, baseHead)
	}

	fixed := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	testNowFunc = func() time.Time { return fixed }
	defer func() { testNowFunc = nil }()

	commitAt(t, p.b, p.remote, map[string]string{".obsidian/graph.json": `{"v":"local"}` + "\n"}, t0.Add(1*time.Minute), false)
	commitAt(t, p.a, p.remote, map[string]string{".obsidian/graph.json": `{"v":"remote"}` + "\n"}, t0.Add(5*time.Minute), true)

	o := opts(p.b, p.remote)
	o.NewestWins = newestSettingsPred
	st, err := Pull(t.Context(), o, 1)
	if err != nil {
		t.Fatalf("B Pull: %v", err)
	}
	if len(st.KeptNewest) != 1 || st.KeptNewest[0].Other != "refs/lw/kept/20261201-120000" {
		t.Fatalf("KeptNewest = %+v", st.KeptNewest)
	}

	refs := listKeptRefs(t, p.b)
	if len(refs) != 20 {
		t.Fatalf("kept ref count = %d, want 20: %v", len(refs), refs)
	}
	if refs[0] != "refs/lw/kept/20261201-000003" {
		t.Fatalf("oldest surviving ref = %q, want refs/lw/kept/20261201-000003", refs[0])
	}
	if refs[len(refs)-1] != "refs/lw/kept/20261201-120000" {
		t.Fatalf("newest surviving ref = %q, want refs/lw/kept/20261201-120000", refs[len(refs)-1])
	}
}
