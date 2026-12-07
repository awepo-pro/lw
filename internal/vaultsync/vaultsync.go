// Package vaultsync moves a vault between PCs through a storage-only git
// remote (042, remote vault). Each PC keeps a full local vault; `lw sync`
// commits the vault's state to git and exchanges it with a bare repo on a
// server that has nothing but sshd and git — no lw, no API key. git gives
// the three properties the job needs for free: an atomic remote update, a
// refusal when the remote moved, and transport over the user's own ssh.
//
// lw shells out to the user's git and ssh. It links no git library and
// stores no credentials; ssh does the authentication, and shares one
// authenticated connection between the steps of a sync and the verbs that
// follow it (mux.go) unless the user's ssh configuration already does. Divergence (both
// sides committed since the last sync) is detected and refused, never
// resolved: every operation here is fast-forward only, and TakeRemote is
// the escape hatch that keeps a backup branch of whatever it discards.
//
// The package is a leaf: it imports nothing from lw, so cmd/lw can wire it
// to the engine, the config and the vault lock without a cycle.
package vaultsync

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/awepo-pro/lw/internal/vault"
)

// IgnoreVersion is the version of the managed .gitignore (088 A5).
// Version 1 is unstamped so Ignore stays byte-identical to v2.68.0.
const IgnoreVersion = 1

// Ignore is the managed .gitignore: the per-PC state that never syncs. The
// index is derived and rebuilt after a pull, the cache, tmp, lock, logs and
// traces belong to the machine that produced them, an open changeset is
// work in progress on the PC that staged it, and sync.json is this very
// package's bookkeeping (042 D2). Obsidian rewrites its workspace files
// whenever the vault is open, and macOS drops .DS_Store in every folder it
// shows; synced, either would leave each such PC "ahead" and diverged on
// every sync (A-042-3). Receipts under /ledger/receipts/ are per-PC bytes
// until lw storage carries them (074 S2). Obsidian's settings and plugins still sync.
// CommitWork rewrites the file whenever its bytes differ, unless the file
// carries a "# lw-ignore-version: N" stamp with N > IgnoreVersion. A future
// change to the list must bump IgnoreVersion and add the stamp line to Ignore.
const Ignore = "# managed by lw sync: per-PC state, never synced\n" +
	"/.llmwiki/index.gob\n" +
	"/.llmwiki/cache/\n" +
	"/.llmwiki/tmp/\n" +
	"/.llmwiki/lock\n" +
	"/.llmwiki/logs/\n" +
	"/.llmwiki/traces/\n" +
	"/.llmwiki/changesets/open/\n" +
	"/.llmwiki/sync.json\n" +
	"/.obsidian/workspace.json\n" +
	"/.obsidian/workspace-mobile.json\n" +
	"/.obsidian/cache\n" +
	"/" + vault.StorageDir + "/\n" +
	"/ledger/receipts/\n" +
	"/.llmwiki/.storage-json-tmp-*\n" +
	"*.lw-tmp\n" +
	"/.trash/\n" +
	".#*\n" +
	"\\#*#\n" +
	"*~\n" +
	".*.sw?\n" +
	".DS_Store\n"

// Branch is the one branch lw sync uses, locally and on the remote.
const Branch = "main"

// Options says which vault to sync and how to reach the remote.
type Options struct {
	Dir         string        // the vault root = the git work tree
	Remotes     []string      // tried in order: scp-like "host:path", ssh:// URL, or a local path (no ':' before the first '/', or file://)
	Interactive bool          // false ⇒ ssh -o BatchMode=yes -o ConnectTimeout=5, and Timeout bounds each network git call
	Timeout     time.Duration // per network git call when !Interactive; 0 ⇒ 30 s
	Stderr      io.Writer     // git/ssh progress and prompts when Interactive; nil ⇒ discarded; git is asked for progress only when it is a terminal

	// AppendOnly lists vault-relative, slash-separated paths of files that are
	// only ever appended to — the journal. Pull may carry uncommitted lines of
	// such a file across a fast-forward instead of refusing (A-042-7 a): an
	// open changeset has appended to the journal, and the PC that holds one
	// must still be able to take another PC's commits.
	AppendOnly []string

	// NewestWins reports whether an unmerged path from a rebase conflict is
	// settled by keeping the side whose last commit is newer (088 A1). Checked
	// before ConflictCopy. nil = no path is.
	NewestWins func(path string) bool

	// ConflictCopy reports whether an unmerged path from a rebase conflict
	// may be resolved as a conflict copy (083 S1b). When nil, every conflict
	// is refused.
	ConflictCopy func(path string) bool

	// Quiesce, when set, is called to hold off every other writer of the
	// append-only files for the length of a local mutation of the work tree —
	// carrying a tail, a fast-forward, a rebase, take-remote's reset, a
	// recovery — and the function it returns is called to let them go. It is
	// never held across a network call, and never nested: a mutation takes it
	// once, after the fetch that decides whether there is one. An error from it
	// stops the step before anything has changed. cmd/lw wires it to the
	// exclusive side of the journal lock (stage.QuiesceJournal), which every
	// journal append takes shared, together with the vault lock that keeps a
	// commit from landing in the middle (A-042-10); without it a line another
	// lw process appends while the tail is set aside is overwritten (A-042-9).
	Quiesce func() (release func(), err error)
}

// State is what one call learned about the vault and the remote, and what it
// did about it.
type State struct {
	Remote       string // the remote that answered ("" before any network step)
	Ahead        int    // commits on HEAD the remote tip lacks
	Behind       int    // commits on the remote tip HEAD lacks
	Pulled       int    // commits fast-forwarded by this call
	Pushed       int    // commits pushed by this call
	RemoteFormat int    // "version" in the remote tip's .llmwiki/format; 1 when absent; 0 when the remote has no commit

	// Rebased is how many local commits this call replayed on the remote's tip
	// to resolve a divergence (A-042-8). When it is more than 0, Pulled is the
	// remote commits now underneath them, Ahead the replayed commits still to
	// push (or, from Push, 0 once they are pushed), and Behind 0.
	Rebased int

	// ConflictCopies lists the vault-relative paths of conflict copies
	// written during rebase conflict resolution (083 S1b).
	ConflictCopies []string

	// KeptNewest lists the paths NewestWins settled during the rebase (088 A1).
	KeptNewest []KeptNewest
}

// KeptNewest describes a path settled by Options.NewestWins during a rebase.
type KeptNewest struct {
	Path   string // vault-relative, slash-separated
	Winner string // "local" (this PC) or "remote"
	Other  string // where the losing bytes are: "commit <sha7>" (remote lost) or "refs/lw/kept/<name>" (local lost)
}

// Diverged reports that both sides have commits the other lacks.
func (s State) Diverged() bool { return s.Ahead > 0 && s.Behind > 0 }

// ErrNoGit is returned when git is not on PATH. Sync cannot work without it,
// and the message is for the person who has to install it.
var ErrNoGit = errors.New("git not found on PATH")

// ErrNotRepo is returned when the vault has not been put under lw sync.
var ErrNotRepo = errors.New("the vault is not under lw sync yet — run lw sync init <remote> or lw sync clone")

// ErrDirty is what Pull's refusal wraps when the work tree has uncommitted
// changes it cannot carry over: callers commit (CommitWork) and pull again, or
// tell the user. The State returned beside it is the fetched one, so a caller
// can see whether the remote had anything to pull at all.
var ErrDirty = errors.New("the vault has uncommitted changes")

// dirtyError is ErrDirty with the sentence the user acts on.
type dirtyError struct{ dir string }

func (e *dirtyError) Error() string {
	return fmt.Sprintf("%s — run git -C %s status", ErrDirty.Error(), e.dir)
}

func (e *dirtyError) Unwrap() error { return ErrDirty }

// ErrDiverged is returned by Pull and Push when both sides have commits the
// other lacks. The State returned beside it carries the counts; nothing was
// changed.
var ErrDiverged = errors.New("diverged")

// ErrUnrelated is returned when the remote holds a history with no commit in
// common with this vault (084 B1a).
var ErrUnrelated = errors.New("vaultsync: the remote holds a different vault")

// FormatError says the remote vault's on-disk format is newer than this lw
// can write safely. An older lw that wrote it anyway would silently drop the
// fields it does not know (encoding/json ignores unknown fields), so the
// pull is refused before anything is merged (042 D4/P2).
type FormatError struct {
	Remote string // the remote that answered
	Have   int    // the format the remote tip declares
	Max    int    // the newest format this lw supports
}

func (e *FormatError) Error() string {
	return fmt.Sprintf("the remote vault is format %d; this lw supports %d — upgrade lw on this PC, then lw sync", e.Have, e.Max)
}

// RemoteError means no remote answered. Tried lists every remote attempted
// in order and Errs[i] is why Tried[i] failed.
type RemoteError struct {
	Tried []string
	Errs  []error
}

func (e *RemoteError) Error() string {
	if len(e.Tried) == 0 {
		return "no remote answered"
	}
	parts := make([]string, len(e.Tried))
	for i, r := range e.Tried {
		var err error = errors.New("failed")
		if i < len(e.Errs) && e.Errs[i] != nil {
			err = e.Errs[i]
		}
		parts[i] = r + ": " + err.Error()
	}
	return strings.Join(parts, "; ")
}

// Unwrap exposes the per-remote errors to errors.Is and errors.As, so a
// caller can tell a timeout from a refusal.
func (e *RemoteError) Unwrap() []error { return e.Errs }
