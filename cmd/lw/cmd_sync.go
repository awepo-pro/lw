package main

// cmd_sync.go implements `lw sync` (042 D5): the four verbs that move a vault
// between PCs through a storage-only git remote, and the config lines that
// make the first one stick.
//
//	lw sync [--take-remote]       commit, pull, push
//	lw sync status                ahead/behind, changing nothing
//	lw sync init <remote>         put this vault under lw sync, push it
//	lw sync clone <remote> <dir>  copy a synced vault to this PC
//
// These are the explicit verbs: interactive (ssh may prompt, git's progress
// passes through to stderr, nothing is bounded but the user's patience — a
// first push through a slow tunnel can take minutes) and loud (an error is an
// error and exits 1). Auto-sync (sync_auto.go) is the quiet counterpart that
// runs inside the other verbs. Both do their git work through internal/vaultsync
// and stay out of the vault's .gitignore: lw sync OWNS that file and rewrites it
// to the managed bytes whenever they differ, which is why the help says so.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"

	"github.com/awepo-pro/lw/internal/config"
	"github.com/awepo-pro/lw/internal/stage"
	"github.com/awepo-pro/lw/internal/vault"
	"github.com/awepo-pro/lw/internal/vaultsync"
)

// syncUsage is the help for the sync verbs.
func syncUsage(w io.Writer) {
	fmt.Fprint(w, `usage: lw sync [--take-remote] [--vault P]    pull then push the vault through its [sync] remotes
       lw sync status [--vault P]               show ahead/behind against the remote, without changing anything
       lw sync init <remote> [--vault P]        put this vault under lw sync and push it to an empty remote
       lw sync clone <remote> <dir>             copy a synced vault from its remote to this PC
       lw sync watch [--vault P] [--interval D] [--quiet D] [--collect] [--no-notify]
                                                sync continuously when the tree is dirty or remote moves
       lw sync install --print [--vault P] [--collect]
                                                print systemd user service or launchd plist

A remote is host:path (over ssh), an ssh:// URL or a local path; the server needs
only sshd and git. [sync] remotes in config.toml lists them, tried in order.

lw sync owns the vault's .gitignore: it rewrites it to the per-PC state it keeps
out of the remote (the search index, caches, logs, locks), whenever the bytes differ.
When this PC and the remote have both committed, lw sync replays this PC's commits on
the remote's (a rebase) if nothing conflicts — notes written on two PCs, edits to
different pages — and pushes them; HEAD from before is kept in refs/lw/pre-rebase.
A conflict (the same page edited on both, or an lw commit on each side) is refused
and nothing changes; --take-remote then keeps the remote and saves this PC's
commits on a branch named lw-diverged-<time>.

lw sync watch runs unattended: it never passes --take-remote (diverged commits must
be inspected by hand), and it holds every cycle if more than 20 tracked files and
more than a quarter of the vault are deleted until confirmed with plain lw sync or restored.

Files stored with lw storage travel beside git, never inside it: lw sync uploads the
ones the catalog names to <remote>.storage/objects/ before it pulls (so before it
pushes), removes the ones the catalog dropped, and fetches the ones this PC lacks.
It never deletes or replaces a file it stored unless it has just seen a copy on the
remote: it uploads the file first, or keeps it and says so. A storage problem never
stops the wiki from syncing; it is printed after the push, lw sync exits 1, and the
next lw sync tries again.
`)
}

// errNoSyncRemotes is what every sync verb says when the config names none.
var errNoSyncRemotes = errors.New("no [sync] remotes in config — run lw sync init <host:path> first")

// cmdSync dispatches the sync verbs. Flags may precede or follow a
// subcommand word; --take-remote belongs to the bare verb alone.
func cmdSync(args []string) error {
	// Help is a request, not a mistake: it prints to stdout and succeeds, the
	// way lw --help does. The flag package would print it to stderr and make
	// the caller exit 2, so the words are found first.
	if wantsHelp(args) {
		syncUsage(os.Stdout)
		return nil
	}
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { syncUsage(os.Stderr) }
	vaultPath := fs.String("vault", "", "vault root (default: nearest ancestor directory containing SCHEMA.md)")
	takeRemote := fs.Bool("take-remote", false, "keep the remote's vault and save this PC's commits on a backup branch")
	if err := fs.Parse(args); err != nil {
		return &exitError{code: 2}
	}

	rest := fs.Args()
	if len(rest) == 0 {
		return syncRun(*vaultPath, *takeRemote)
	}
	if *takeRemote {
		fmt.Fprintln(os.Stderr, "lw sync: --take-remote takes no subcommand")
		return &exitError{code: 2}
	}
	switch sub, subArgs := rest[0], rest[1:]; sub {
	case "status":
		vp, pos, err := parseSyncSub("status", subArgs, *vaultPath)
		if err != nil {
			return err
		}
		if len(pos) != 0 {
			fmt.Fprintf(os.Stderr, "lw sync status: unexpected argument %q\n", pos[0])
			return &exitError{code: 2}
		}
		return syncStatus(vp)
	case "init":
		vp, pos, err := parseSyncSub("init", subArgs, *vaultPath)
		if err != nil {
			return err
		}
		if len(pos) != 1 {
			fmt.Fprintln(os.Stderr, "usage: lw sync init <remote> [--vault P]")
			return &exitError{code: 2}
		}
		return syncInit(vp, pos[0])
	case "clone":
		_, pos, err := parseSyncSub("clone", subArgs, "")
		if err != nil {
			return err
		}
		if len(pos) != 2 {
			fmt.Fprintln(os.Stderr, "usage: lw sync clone <remote> <dir>")
			return &exitError{code: 2}
		}
		return syncClone(pos[0], pos[1])
	case "watch":
		return cmdSyncWatch(subArgs, *vaultPath)
	case "install":
		return cmdSyncInstall(subArgs, *vaultPath)
	}
	fmt.Fprintf(os.Stderr, "lw sync: unknown subcommand %q\n", rest[0])
	syncUsage(os.Stderr)
	return &exitError{code: 2}
}

// parseSyncSub parses a subcommand's arguments: --vault, defaulting to the one
// given before the subcommand word, and the positional words, which may be
// mixed with flags (`lw sync init host:path --vault P`) — the flag package
// stops at the first positional, so each is taken off and parsing resumes.
func parseSyncSub(name string, args []string, vaultDefault string) (vaultPath string, positional []string, err error) {
	fs := flag.NewFlagSet("sync "+name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.Usage = func() { syncUsage(os.Stderr) }
	vp := fs.String("vault", vaultDefault, "vault root (default: nearest ancestor directory containing SCHEMA.md)")
	for {
		if perr := fs.Parse(args); perr != nil {
			return "", nil, &exitError{code: 2}
		}
		if fs.NArg() == 0 {
			return *vp, positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

// wantsHelp reports whether args ask for help: -h, -help or --help anywhere.
func wantsHelp(args []string) bool {
	for _, a := range args {
		if a == "-h" || a == "-help" || a == "--help" {
			return true
		}
	}
	return false
}

// syncContext is the context of an explicit sync step: cancelled by Ctrl-C,
// bounded by nothing else (vaultsync's interactive calls are unbounded by
// design — a person is watching).
func syncContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt)
}

// syncMode says what a sync verb is about to do to the vault, which decides
// whether a checkout collision stops it and whether it may create the log
// directory.
type syncMode int

const (
	syncModeWrite syncMode = iota // commit, pull, push: refused while a collision is unresolved
	syncModeTake                  // --take-remote: the way out of a collision, so never refused
	syncModeRead                  // status: changes nothing, joins the log, creates none
)

// syncSetup is what every sync verb but clone and init starts from: the vault
// root, and the options to sync it with.
func syncSetup(vaultPath string, mode syncMode) (root string, o vaultsync.Options, err error) {
	if mode == syncModeWrite {
		root, err = writableVaultRoot(vaultPath)
	} else {
		root, err = findVaultRoot(vaultPath)
	}
	if err != nil {
		return "", o, err
	}
	if root, err = filepath.Abs(root); err != nil {
		return "", o, err
	}
	if mode == syncModeRead {
		attachLoggingAt(root)
	} else {
		initLoggingAt(root)
	}

	cfg, err := config.Load()
	if err != nil {
		return "", o, fmt.Errorf("load config: %w", err)
	}
	remotes := cfg.Sync.RemoteList()
	if len(remotes) == 0 {
		return "", o, errNoSyncRemotes
	}
	if !underLWSync(root) {
		return "", o, vaultsync.ErrNotRepo
	}
	return root, vaultsync.Options{
		Dir:          root,
		Remotes:      orderedRemotes(root, remotes),
		Interactive:  true,
		Stderr:       os.Stderr,
		AppendOnly:   syncAppendOnly,
		Quiesce:      quiesceVault(root),
		ConflictCopy: isConflictCopyableNote,
	}, nil
}

// a088DivergedError preserves vaultsync.ErrDiverged identity while keeping the
// user-facing message byte-identical (088 A2).
type a088DivergedError struct {
	msg string
}

func (e *a088DivergedError) Error() string { return e.msg }
func (e *a088DivergedError) Unwrap() error { return vaultsync.ErrDiverged }

// syncExplicitErr is the error an explicit sync shows for a vaultsync error: a
// divergence gets the long sentence that names the way out; every other error
// (the format, the remotes, the repo) already reads as the message.
func syncExplicitErr(err error, st vaultsync.State) error {
	switch {
	case errors.Is(err, errSyncBusy):
		// The vault became busy between the check and the quiesce; vaultsync
		// wraps what the quiesce says.
		return errBusyTryAgain
	case errors.Is(err, errCommitInterrupted):
		return errCommitInterrupted
	}
	if errors.Is(err, vaultsync.ErrUnrelated) {
		return fmt.Errorf("%s holds a different vault (no commit in common with this one); nothing was changed - check [sync] remotes in the config", st.Remote)
	}
	if errors.Is(err, vaultsync.ErrDiverged) {
		return &a088DivergedError{msg: fmt.Sprintf("diverged from %s: this PC has %d commit(s) the remote lacks, the remote has %d this PC lacks; "+
			"nothing was changed \u2014 lw sync --take-remote keeps the remote and saves this PC's commits on a backup branch",
			st.Remote, st.Ahead, st.Behind)}
	}
	return err
}

// syncRecover undoes a rebase a crashed sync left in the vault, before this one
// builds on it, and says so on stderr (A-042-8).
func syncRecover(ctx context.Context, o vaultsync.Options) error {
	note, err := vaultsync.Recover(ctx, o)
	if note != "" {
		fmt.Fprintln(os.Stderr, "sync: "+note)
	}
	return err
}

// errBusyTryAgain is what an explicit sync says of a vault whose lock is held.
var errBusyTryAgain = errors.New("vault is busy (a commit is in progress) — try again")

// syncGuard takes the vault lock and checks no commit is half-applied — the two
// things a sync step that holds the lock throughout (init, clone) does before it
// changes the vault. The returned release is a no-op after a refusal.
func syncGuard(root string) (release func(), err error) {
	release, err = lockVault(root)
	if err != nil {
		if errors.Is(err, errSyncBusy) {
			return nil, errBusyTryAgain
		}
		return nil, err
	}
	if err := noInterruptedCommit(root); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// syncPreflight is the check an explicit sync makes before it starts: the vault
// is not busy and no commit is half-applied. The lock is held only to ask; the
// local mutation takes it for itself, inside vaultsync's quiesce, so the fetch
// that comes first is not under it (A-042-10).
func syncPreflight(root string) error {
	release, err := syncGuard(root)
	if err != nil {
		return err
	}
	release()
	return nil
}

// syncPrePushHook is a test hook called immediately before syncPush in runSyncCycle.
var syncPrePushHook func()

// syncPreRetryPushHook is a test hook called immediately before the retry syncPush.
var syncPreRetryPushHook func()

// syncRun is `lw sync` and `lw sync --take-remote`.
//
// The plain verb pulls first (A-042-7 b): a PC whose only uncommitted change is
// journal lines takes the remote's commits with those lines carried across. A
// work tree with anything else uncommitted comes back ErrDirty, and only then is
// it committed and the pull tried again — which may diverge, correctly, because
// by then there is a local commit. Whatever is left uncommitted after the pull
// (the carried lines) is committed, and the commit pushed. The vault lock covers
// each commit, and the pull's local mutation inside its quiesce; the fetch and
// the push run without it (A-042-7 d, A-042-10).
//
// 066: files stored with `lw storage` ride beside git, and none of it may stand
// between the wiki and the remote. The payloads go up FIRST - before the pull, so a
// pull that is refused or reshaped (a divergence, --take-remote) cannot strand a
// file whose only copy is here (FIX1 X-2, F-1); that is also before the push, with
// nothing in between that could add a payload to upload (Y-7). After the pull the PC
// reconciles storage/ with the catalog; after the git phase it fetches the ones it
// lacks. A storage failure is printed once, after the push, and exits 1.
func syncRun(vaultPath string, takeRemote bool) error {
	mode := syncModeWrite
	if takeRemote {
		mode = syncModeTake
	}
	root, o, err := syncSetup(vaultPath, mode)
	if err != nil {
		return err
	}
	o.NewestWins = isNewestWinsPath
	tracker := newWaitingNoteTracker(root)
	ctx, stop := syncContext()
	defer stop()

	return runSyncCycle(ctx, root, o, os.Stdout, os.Stderr, takeRemote, false, tracker, nil)
}

type conflictTracker struct {
	last []string
}

func runSyncCycle(ctx context.Context, root string, o vaultsync.Options, stdout, stderr io.Writer, takeRemote, quietUpToDate bool, tracker *waitingNoteTracker, ct *conflictTracker) error {
	// 066: what storage does is told AFTER the git phase (R5), so its errors are
	// collected, not returned. If the git phase itself fails they are only logged:
	// the lines say "wiki synced", and it did not.
	var issues storageIssues
	if warn := storageUnsupportedWarning(root, o); warn != "" {
		fmt.Fprintln(stderr, warn)
	}
	// X-2: the payloads this PC holds go up before anything can refuse or reshape
	// the vault, and on EVERY run, not only when it pushes (C-066-1): a failed upload
	// leaves git pushed and nothing ahead, so the "run lw sync again" it asks for would
	// otherwise find no push to hang the upload on. A catalog edit that is about to be
	// taken away (--take-remote) or rebased still names bytes that must exist
	// somewhere afterwards. Content before pointer (B6).
	endNotice := slowNotice(stderr, "uploading storage files")
	issues.add(storageUpload(ctx, root, o))
	endNotice()

	if takeRemote {
		if err := syncPreflight(root); err != nil {
			return err
		}
		if err := syncRecover(ctx, o); err != nil {
			return err
		}
		if err := syncTake(ctx, root, o); err != nil {
			return syncExplicitErr(err, vaultsync.State{})
		}
		if err := issues.finish(stderr); err != nil {
			return err
		}
		if tracker != nil {
			tracker.maybePrintNote(nil)
		}
		return nil
	}

	st, committed, err := syncPullAndCommit(ctx, root, o)
	if err != nil {
		recordSyncAhead(root, "", err, st.Ahead)
		return syncExplicitErr(err, st)
	}
	// The pull may have brought a catalog without files this PC holds; deleting
	// them is storageReconcile's job and nothing else's (B1: `lw storage rm` came
	// back), and it never deletes the only copy (B7).
	issues.add(storageReconcile(ctx, root, o))
	pulled := st.Pulled
	remote := st.Remote
	if pulled > 0 {
		fmt.Fprintf(stdout, "pulled %d commit(s) from %s\n", pulled, remote)
		if err := printIndexRebuildTo(stdout, root); err != nil {
			return err
		}
	}
	if st.Rebased > 0 {
		// A divergence that conflicted with nothing: the local commits now sit
		// on the remote's, and the push below sends them.
		fmt.Fprintln(stdout, rebasedLine("", st.Rebased, remote))
		printConflictCopiesKept(stdout, "", st.ConflictCopies)
	}
	a088PrintKeptNewest(stdout, "", st.KeptNewest)

	// Only a commit this run made, or one that was already waiting (Ahead), has
	// anything to push — and a second fetch to pay for.
	pushed := 0
	if committed || st.Ahead > 0 {
		if syncPrePushHook != nil {
			hook := syncPrePushHook
			syncPrePushHook = nil
			hook()
		}
		pst, err := syncPush(ctx, o)
		if err != nil && errors.Is(err, vaultsync.ErrDiverged) && ctx.Err() == nil {
			// Remote moved meanwhile: pull and push ONCE more inside the same cycle.
			st2, _, errPull2 := syncPullAndCommit(ctx, root, o)
			if errPull2 != nil {
				recordSyncAhead(root, "", errPull2, st2.Ahead)
				return syncExplicitErr(errPull2, st2)
			}
			issues.add(storageReconcile(ctx, root, o))
			if st2.Pulled > 0 {
				fmt.Fprintf(stdout, "pulled %d commit(s) from %s\n", st2.Pulled, st2.Remote)
				if err := printIndexRebuildTo(stdout, root); err != nil {
					return err
				}
			}
			if st2.Rebased > 0 {
				fmt.Fprintln(stdout, rebasedLine("", st2.Rebased, st2.Remote))
				printConflictCopiesKept(stdout, "", st2.ConflictCopies)
			}
			a088PrintKeptNewest(stdout, "", st2.KeptNewest)
			if syncPreRetryPushHook != nil {
				hook := syncPreRetryPushHook
				syncPreRetryPushHook = nil
				hook()
			}
			pst2, errPush2 := syncPush(ctx, o)
			if errPush2 != nil {
				recordSyncAhead(root, "", errPush2, pst2.Ahead)
				return syncExplicitErr(errPush2, pst2)
			}
			pst = pst2
			err = nil
			pulled += st2.Pulled
			st.Rebased += st2.Rebased
		}
		if err != nil {
			recordSyncAhead(root, "", err, pst.Ahead)
			return syncExplicitErr(err, pst)
		}
		pushed, remote = pst.Pushed, pst.Remote
	}
	recordSync(root, remote, nil)

	switch {
	case pushed > 0:
		fmt.Fprintf(stdout, "pushed %d commit(s) to %s\n", pushed, remote)
	case pulled == 0 && st.Rebased == 0:
		if !quietUpToDate {
			fmt.Fprintf(stdout, "up to date with %s\n", remote)
		}
	}

	// The git phase is done: bring in the payloads this PC lacks, then tell what
	// went wrong with storage, if anything, and fail the command (R5).
	endNotice = slowNotice(stderr, "fetching storage files")
	issues.add(storageFetch(ctx, root, o))
	endNotice()
	if tracker != nil {
		tracker.maybePrintNote(nil)
	}
	printConflictCopies(stdout, root, ct)
	if err := issues.finish(stderr); err != nil {
		return err
	}
	return nil
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func printConflictCopies(w io.Writer, root string, ct *conflictTracker) {
	conflicts := findConflictCopies(root)
	if len(conflicts) == 0 {
		if ct != nil {
			ct.last = nil
		}
		return
	}
	if ct != nil && sameStrings(conflicts, ct.last) {
		return
	}
	if ct != nil {
		ct.last = append([]string(nil), conflicts...)
	}
	word := "copies"
	if len(conflicts) == 1 {
		word = "copy"
	}
	fmt.Fprintf(w, "%d conflict %s to resolve: merge each into its note, then delete it:\n", len(conflicts), word)
	for _, c := range conflicts {
		fmt.Fprintf(w, "  %s\n", c)
	}
}

// syncPullAndCommit is the local half of an explicit sync: with no commit
// half-applied, pull; on ErrDirty commit the work tree and pull again; then
// commit what the pull left (carried journal lines). It reports whether it
// committed anything. The vault lock is held for each commit and, by vaultsync,
// for the pull's local mutation — never across a fetch or the push that follows.
func syncPullAndCommit(ctx context.Context, root string, o vaultsync.Options) (st vaultsync.State, committed bool, err error) {
	if err := syncPreflight(root); err != nil {
		return st, false, err
	}
	if err := syncRecover(ctx, o); err != nil {
		return st, false, err
	}

	st, err = syncPull(ctx, o, stage.FormatVersion)
	if errors.Is(err, vaultsync.ErrDirty) {
		if committed, err = commitWorkLocked(root, o); err != nil {
			return st, false, err
		}
		if st.Behind > 0 {
			// The remote had news the edit stood in the way of; now that the
			// edit is a commit, the pull is a fast-forward or a divergence.
			if st, err = syncPull(ctx, o, stage.FormatVersion); err != nil {
				return st, committed, err
			}
		} else {
			err = nil // the fetch showed nothing to take: committing was all it needed
		}
	}
	if err != nil {
		return st, false, err
	}
	c, err := commitWorkLocked(root, o)
	if err != nil {
		return st, committed, err
	}
	return st, committed || c, nil
}

// syncTake is `lw sync --take-remote`: the escape hatch for a divergence. The
// remote wins; this PC's commits, and any work not yet committed, are kept on
// a backup branch.
func syncTake(ctx context.Context, root string, o vaultsync.Options) error {
	backup, st, err := vaultsync.TakeRemote(ctx, o, stage.FormatVersion)
	if err != nil {
		recordSync(root, "", err)
		return err
	}
	recordSync(root, st.Remote, nil)
	fmt.Printf("took %s; this PC's commits are saved on branch %s (git -C %s log %s)\n", st.Remote, backup, root, backup)
	return printIndexRebuild(root)
}

// printIndexRebuild rebuilds the search index when the pull left it stale and
// says so. It is doctor --rebuild-index's own rebuild, run because the pull
// changed the pages the index is built from.
func printIndexRebuild(root string) error {
	return printIndexRebuildTo(os.Stdout, root)
}

func printIndexRebuildTo(w io.Writer, root string) error {
	rebuilt, err := rebuildIndexIfStale(root)
	if err != nil {
		return fmt.Errorf("rebuild the search index: %w", err)
	}
	if rebuilt {
		fmt.Fprintln(w, "rebuilt the search index")
	}
	return nil
}

// syncStatus is `lw sync status`: fetch and report, change nothing.
func syncStatus(vaultPath string) error {
	root, o, err := syncSetup(vaultPath, syncModeRead)
	if err != nil {
		return err
	}
	ctx, stop := syncContext()
	defer stop()
	st, err := vaultsync.Status(ctx, o)
	if err != nil {
		if errors.Is(err, vaultsync.ErrUnrelated) {
			return syncExplicitErr(err, st)
		}
		return err
	}
	rec := readSyncState(root)
	last := rec.LastOK
	if last == "" {
		last = "never"
	}
	fmt.Printf("remote   %s\nahead    %d\nbehind   %d\nformat   %d (this lw: %d)\nlast     %s\n",
		st.Remote, st.Ahead, st.Behind, st.RemoteFormat, stage.FormatVersion, last)
	if rec.Unpushed > 0 {
		// What the last sync step found waiting; the push that sends it clears
		// the line (and sync.json's last_error with it).
		fmt.Printf("unpushed %d\n", rec.Unpushed)
	}
	if rec.LastError != "" {
		fmt.Printf("error    %s\n", rec.LastError)
	}
	if line := storageStatusLine(root); line != "" {
		fmt.Println(line)
	}
	if st.Diverged() {
		fmt.Println("diverged — run lw sync for details")
	}
	if pid := runningWatchPid(root); pid != "" {
		fmt.Printf("watch    running (pid %s)\n", pid)
	}
	return nil
}

// syncInit is `lw sync init <remote>`: put the vault under lw sync and push it
// to an empty remote, then remember the remote and the vault in the config.
func syncInit(vaultPath, remote string) error {
	root, err := writableVaultRoot(vaultPath)
	if err != nil {
		return err
	}
	// Init commits EVERYTHING under the directory it is given. A mistyped
	// --vault must not turn a home directory into a repository.
	if err := requireSchema(root); err != nil {
		return err
	}
	if root, err = filepath.Abs(root); err != nil {
		return err
	}
	initLoggingAt(root)

	ctx, stop := syncContext()
	defer stop()
	release, err := syncGuard(root)
	if err != nil {
		return err
	}
	defer release()

	o := vaultsync.Options{Dir: root, Remotes: []string{remote}, Interactive: true, Stderr: os.Stderr}
	// Init is a push too: whatever the vault has stored before it is put under
	// sync goes up first, and a failure waits until Init has pushed (B5, B6).
	var issues storageIssues
	endNotice := slowNotice(os.Stderr, "uploading storage files")
	issues.add(storageUpload(ctx, root, o))
	endNotice()
	st, err := vaultsync.Init(ctx, o)
	if err != nil {
		recordSync(root, "", err)
		return err
	}
	recordSync(root, st.Remote, nil)
	// From here the vault syncs, so its journal appenders take the lock.
	if err := stage.EnsureJournalLock(filepath.Join(root, stateDirName)); err != nil {
		return err
	}
	fmt.Printf("pushed %d commit(s) to %s\n", st.Pushed, st.Remote)
	if err := adoptSyncConfig(os.Stdout, root, remote); err != nil {
		return err
	}
	return issues.finish(os.Stderr)
}

// syncClone is `lw sync clone <remote> <dir>`: copy a synced vault to this PC,
// build its index, and remember the vault and the remote in the config.
func syncClone(remote, dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	ctx, stop := syncContext()
	defer stop()
	o := vaultsync.Options{Dir: abs, Remotes: []string{remote}, Interactive: true, Stderr: os.Stderr}
	if err := vaultsync.Clone(ctx, o, stage.FormatVersion); err != nil {
		return err
	}

	// git keeps no empty directory and the index is per PC, so the clone has
	// neither; the index is built here, the rest is made by the first verb.
	v, err := vault.Open(abs)
	if err != nil {
		return fmt.Errorf("open the cloned vault %s: %w", abs, err)
	}
	if _, err := rebuildIndex(abs, v); err != nil {
		return fmt.Errorf("index the cloned vault: %w", err)
	}
	// The clone is complete whatever happens to the payloads (R5): they are
	// fetched after it, and a failure is told once the vault is set up.
	var issues storageIssues
	issues.add(storageReconcile(ctx, abs, o))
	endNotice := slowNotice(os.Stderr, "fetching storage files")
	issues.add(storageFetch(ctx, abs, o))
	endNotice()
	recordSync(abs, remote, nil)
	if err := stage.EnsureJournalLock(filepath.Join(abs, stateDirName)); err != nil {
		return err
	}
	fmt.Printf("cloned %s into %s\n", remote, abs)
	if err := adoptSyncConfig(os.Stdout, abs, remote); err != nil {
		return err
	}
	return issues.finish(os.Stderr)
}

// adoptSyncConfig writes the config keys sync init and sync clone imply — and
// only the ones the config lacks. A PC that already names a vault or remotes
// keeps its own words (the remote list is the user's ordered choice among
// names for one server, and sync init's single remote is not a replacement for
// it), and a config that already holds both is not even rewritten. One line per
// key it set.
func adoptSyncConfig(w io.Writer, root, remote string) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("the vault is synced but the config could not be read to remember it: %w", err)
	}
	var lines []string
	if cfg.Vault.Path == "" {
		cfg.Vault.Path = root
		lines = append(lines, fmt.Sprintf("config: [vault] path = %s", root))
	}
	if len(cfg.Sync.RemoteList()) == 0 {
		auto := (*bool)(nil)
		if cfg.Sync != nil {
			auto = cfg.Sync.Auto
		}
		cfg.Sync = &config.Sync{Remotes: []string{remote}, Auto: auto}
		lines = append(lines, fmt.Sprintf("config: [sync] remotes = [%q]", remote))
	}
	if len(lines) == 0 {
		return nil
	}
	if err := cfg.Save(); err != nil {
		return fmt.Errorf("the vault is synced but the config could not be saved: %w", err)
	}
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
	return nil
}

// requireSchema refuses a root that is not a vault, as lw note does: SCHEMA.md
// is the marker findVaultRoot itself walks up for.
func requireSchema(root string) error {
	if info, err := os.Stat(filepath.Join(root, "SCHEMA.md")); err != nil || info.IsDir() {
		return fmt.Errorf("%s is not a vault (no SCHEMA.md); pass --vault", root)
	}
	return nil
}
