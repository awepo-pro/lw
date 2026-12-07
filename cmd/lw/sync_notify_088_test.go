package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/awepo-pro/lw/internal/stage"
	"github.com/awepo-pro/lw/internal/vaultsync"
)

type a088Notice struct {
	title string
	body  string
}

func a088DivergedCycleErr() error {
	return syncExplicitErr(vaultsync.ErrDiverged, vaultsync.State{
		Remote: "origin",
		Ahead:  1,
		Behind: 2,
	})
}

// A2-1: cycle returns the diverged error -> exactly 1 notify, body starts "sync stopped: diverged from".
func TestNotifyDivergedAtOnce(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	var notices []a088Notice
	var logs []string
	divErr := a088DivergedCycleErr()

	w := &watchLoop{
		quiet:     3 * time.Second,
		maxWait:   30 * time.Second,
		interval:  15 * time.Second,
		vaultRoot: "/tmp/my-vault",
		now:       func() time.Time { return now },
		dirty: func() (vaultsync.DirtyState, error) {
			return vaultsync.DirtyState{Paths: []string{"wiki/a.md"}, Newest: now.Add(-5 * time.Second)}, nil
		},
		remote: func() (bool, error) { return false, nil },
		cycle:  func() error { return divErr },
		logf:   func(format string, a ...any) { logs = append(logs, fmt.Sprintf(format, a...)) },
		notify: func(title, body string) error {
			notices = append(notices, a088Notice{title: title, body: body})
			return nil
		},
	}

	w.step()
	if len(notices) != 1 {
		t.Fatalf("got %d notices, want 1: %+v", len(notices), notices)
	}
	if notices[0].title != "lw sync" {
		t.Errorf("title = %q, want %q", notices[0].title, "lw sync")
	}
	if !strings.HasPrefix(notices[0].body, "sync stopped: diverged from") {
		t.Errorf("body = %q, want prefix %q", notices[0].body, "sync stopped: diverged from")
	}
	if !strings.HasSuffix(notices[0].body, "\nrun: lw sync --vault /tmp/my-vault") {
		t.Errorf("body = %q, want suffix %q", notices[0].body, "\nrun: lw sync --vault /tmp/my-vault")
	}
	foundLog := false
	for _, l := range logs {
		if strings.HasPrefix(l, "sync: notified: sync stopped: diverged from") {
			foundLog = true
		}
	}
	if !foundLog {
		t.Errorf("expected watcher log line 'sync: notified: ...', got %v", logs)
	}

	// Subsequent failing steps in the same episode must not send a 2nd notice.
	now = now.Add(15 * time.Minute)
	w.step()
	if len(notices) != 1 {
		t.Fatalf("got %d notices after repeat failure, want 1", len(notices))
	}
}

// A2-2: network-ish error every step; 0 notifies at 9m59s, 1 at >=10m, still 1 at 30m.
func TestNotifyNetworkAfterTenMinutes(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	now := t0
	var notices []a088Notice

	w := &watchLoop{
		quiet:     3 * time.Second,
		maxWait:   30 * time.Second,
		interval:  15 * time.Second,
		vaultRoot: "/tmp/net-vault",
		now:       func() time.Time { return now },
		dirty: func() (vaultsync.DirtyState, error) {
			return vaultsync.DirtyState{}, nil
		},
		remote: func() (bool, error) { return false, errors.New("ssh: connection refused") },
		cycle:  func() error { return errors.New("ssh: connection refused") },
		logf:   func(format string, a ...any) {},
		notify: func(title, body string) error {
			notices = append(notices, a088Notice{title: title, body: body})
			return nil
		},
	}

	// First failure at t=0
	w.step()
	if len(notices) != 0 {
		t.Fatalf("at 0s: got %d notices, want 0", len(notices))
	}

	// Still failing at 9m59s -> 0 notices
	now = t0.Add(9*time.Minute + 59*time.Second)
	w.step()
	if len(notices) != 0 {
		t.Fatalf("at 9m59s: got %d notices, want 0", len(notices))
	}

	// At 10m15s (>=10m, past interval) -> 1 notice
	now = t0.Add(10*time.Minute + 15*time.Second)
	w.step()
	if len(notices) != 1 {
		t.Fatalf("at 10m15s: got %d notices, want 1", len(notices))
	}
	if !strings.HasPrefix(notices[0].body, "sync stopped: ssh: connection refused") {
		t.Errorf("body = %q", notices[0].body)
	}

	// Still failing at 30m -> still 1 notice
	now = t0.Add(30 * time.Minute)
	w.step()
	if len(notices) != 1 {
		t.Fatalf("at 30m: got %d notices, want 1", len(notices))
	}
}

// A2-3: after diverged notify, a successful cycle -> 2nd notify body "sync works again"; a second success -> no 3rd.
func TestNotifyRecovery(t *testing.T) {
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	var notices []a088Notice
	var logs []string
	cycleErr := a088DivergedCycleErr()

	w := &watchLoop{
		quiet:     3 * time.Second,
		maxWait:   30 * time.Second,
		interval:  15 * time.Second,
		vaultRoot: "/tmp/rec-vault",
		now:       func() time.Time { return now },
		dirty: func() (vaultsync.DirtyState, error) {
			return vaultsync.DirtyState{Paths: []string{"notes/a.md"}, Newest: now.Add(-5 * time.Second)}, nil
		},
		remote: func() (bool, error) { return false, nil },
		cycle:  func() error { return cycleErr },
		logf:   func(format string, a ...any) { logs = append(logs, fmt.Sprintf(format, a...)) },
		notify: func(title, body string) error {
			notices = append(notices, a088Notice{title: title, body: body})
			return nil
		},
	}

	// 1. Diverged failure -> 1st notice
	w.step()
	if len(notices) != 1 {
		t.Fatalf("after fail: got %d notices, want 1", len(notices))
	}

	// 2. Backoff passes, cycle succeeds -> 2nd notice "sync works again"
	now = now.Add(10 * time.Second)
	cycleErr = nil
	w.step()
	if len(notices) != 2 {
		t.Fatalf("after recovery: got %d notices, want 2: %+v", len(notices), notices)
	}
	if notices[1].title != "lw sync" || notices[1].body != "sync works again" {
		t.Errorf("recovery notice = %+v, want {lw sync, sync works again}", notices[1])
	}
	foundRecoveryLog := false
	for _, l := range logs {
		if l == "sync: notified: sync works again" {
			foundRecoveryLog = true
		}
	}
	if !foundRecoveryLog {
		t.Errorf("expected log 'sync: notified: sync works again', got %v", logs)
	}

	// 3. Second successful cycle -> no 3rd notice
	now = now.Add(30 * time.Second)
	w.step()
	if len(notices) != 2 {
		t.Fatalf("after 2nd success: got %d notices, want 2", len(notices))
	}
}

// A2-4: a 1-minute network failure then success -> 0 notifies.
func TestNoRecoveryNoticeWithoutStop(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	now := t0
	var notices []a088Notice
	cycleErr := errors.New("network unreachable")

	w := &watchLoop{
		quiet:     3 * time.Second,
		maxWait:   30 * time.Second,
		interval:  15 * time.Second,
		vaultRoot: "/tmp/short-vault",
		now:       func() time.Time { return now },
		dirty: func() (vaultsync.DirtyState, error) {
			return vaultsync.DirtyState{Paths: []string{"notes/a.md"}, Newest: now.Add(-5 * time.Second)}, nil
		},
		remote: func() (bool, error) { return false, nil },
		cycle:  func() error { return cycleErr },
		logf:   func(format string, a ...any) {},
		notify: func(title, body string) error {
			notices = append(notices, a088Notice{title: title, body: body})
			return nil
		},
	}

	w.step()
	now = t0.Add(1 * time.Minute)
	cycleErr = nil
	w.step()

	if len(notices) != 0 {
		t.Fatalf("got %d notices for brief failure+recovery, want 0: %+v", len(notices), notices)
	}
}

// A2-5: errSyncBusy for 20 min -> 0 notifies.
func TestBusyIsNotFailure(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	now := t0
	var notices []a088Notice

	w := &watchLoop{
		quiet:     3 * time.Second,
		maxWait:   30 * time.Second,
		interval:  15 * time.Second,
		vaultRoot: "/tmp/busy-vault",
		now:       func() time.Time { return now },
		dirty: func() (vaultsync.DirtyState, error) {
			return vaultsync.DirtyState{Paths: []string{"notes/a.md"}, Newest: now.Add(-5 * time.Second)}, nil
		},
		remote: func() (bool, error) { return false, nil },
		cycle:  func() error { return errSyncBusy },
		logf:   func(format string, a ...any) {},
		notify: func(title, body string) error {
			notices = append(notices, a088Notice{title: title, body: body})
			return nil
		},
	}

	for m := 0; m <= 20; m++ {
		now = t0.Add(time.Duration(m) * time.Minute)
		w.step()
	}
	if len(notices) != 0 {
		t.Fatalf("got %d notices for busy vault, want 0: %+v", len(notices), notices)
	}
}

// A2-6: syncExplicitErr text equals the old format string output; errors.Is diverged.
func TestDivergedErrorTextUnchanged(t *testing.T) {
	st := vaultsync.State{Remote: "vostro:/srv/vault.git", Ahead: 2, Behind: 3}
	err := syncExplicitErr(vaultsync.ErrDiverged, st)
	want := fmt.Sprintf("diverged from %s: this PC has %d commit(s) the remote lacks, the remote has %d this PC lacks; "+
		"nothing was changed \u2014 lw sync --take-remote keeps the remote and saves this PC's commits on a backup branch",
		st.Remote, st.Ahead, st.Behind)
	if err.Error() != want {
		t.Fatalf("Error() =\n%q\nwant:\n%q", err.Error(), want)
	}
	if !errors.Is(err, vaultsync.ErrDiverged) {
		t.Fatalf("errors.Is(err, vaultsync.ErrDiverged) = false, want true")
	}
}

// A2-7a: lw sync status shows error line directly after unpushed (or after last when no unpushed).
func TestStatusShowsLastError(t *testing.T) {
	stamp := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	formatCur := fmt.Sprintf("%d", stage.FormatVersion)

	t.Run("after last when no unpushed", func(t *testing.T) {
		pinSyncClock(t, stamp)
		a, _, remote := syncPair(t)
		putFile(t, a.root, ".llmwiki/sync.json", `{"last_ok":"2026-12-07T10:00:00Z","remote":"`+remote+`","last_error":"diverged from origin"}`+"\n")

		stdout, stderr, code := a.lw("sync", "status")
		want := "remote   " + remote + "\nahead    0\nbehind   0\nformat   1 (this lw: " + formatCur + ")\nlast     2026-12-07T10:00:00Z\nerror    diverged from origin\n"
		if code != 0 || stdout != want {
			t.Fatalf("exit %d\nstdout:\n%q\nwant:\n%q\nstderr:\n%q", code, stdout, want, stderr)
		}
	})

	t.Run("after unpushed when unpushed > 0", func(t *testing.T) {
		pinSyncClock(t, stamp)
		a, _, remote := syncPair(t)
		putFile(t, a.root, ".llmwiki/sync.json", `{"last_ok":"2026-12-07T10:00:00Z","remote":"`+remote+`","last_error":"push failed: timeout","unpushed":2}`+"\n")

		stdout, stderr, code := a.lw("sync", "status")
		want := "remote   " + remote + "\nahead    0\nbehind   0\nformat   1 (this lw: " + formatCur + ")\nlast     2026-12-07T10:00:00Z\nunpushed 2\nerror    push failed: timeout\n"
		if code != 0 || stdout != want {
			t.Fatalf("exit %d\nstdout:\n%q\nwant:\n%q\nstderr:\n%q", code, stdout, want, stderr)
		}
	})
}

// A2-7b: lw sync status with empty last_error is byte-identical to today (including watch line last).
func TestStatusNoErrorUnchanged(t *testing.T) {
	stamp := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	formatCur := fmt.Sprintf("%d", stage.FormatVersion)
	pinSyncClock(t, stamp)
	a, _, remote := syncPair(t)

	stdout, stderr, code := a.lw("sync", "status")
	want := "remote   " + remote + "\nahead    0\nbehind   0\nformat   1 (this lw: " + formatCur + ")\nlast     2026-12-07T10:00:00Z\n"
	if code != 0 || stdout != want {
		t.Fatalf("exit %d\nstdout:\n%q\nwant:\n%q\nstderr:\n%q", code, stdout, want, stderr)
	}
	if strings.Contains(stdout, "error") {
		t.Fatalf("unexpected error line in stdout:\n%s", stdout)
	}
}

// A2-8: --no-notify flag parses and watchLoop gets nil notify.
func TestSyncWatchNoNotifyFlag(t *testing.T) {
	cfgOff, err := a088ParseWatchFlags([]string{"--no-notify"}, "")
	if err != nil {
		t.Fatalf("a088ParseWatchFlags(--no-notify): %v", err)
	}
	if !cfgOff.noNotify {
		t.Fatal("cfgOff.noNotify = false, want true")
	}
	wOff := a088NewWatchLoop(cfgOff, "/tmp/v", vaultsync.Options{}, nil, nil)
	if wOff.notify != nil {
		t.Fatal("wOff.notify != nil with --no-notify, want nil")
	}

	cfgOn, err := a088ParseWatchFlags(nil, "")
	if err != nil {
		t.Fatalf("a088ParseWatchFlags(nil): %v", err)
	}
	if cfgOn.noNotify {
		t.Fatal("cfgOn.noNotify = true by default, want false")
	}
	wOn := a088NewWatchLoop(cfgOn, "/tmp/v", vaultsync.Options{}, nil, nil)
	if wOn.notify == nil {
		t.Fatal("wOn.notify == nil without --no-notify, want non-nil")
	}

	// Verify CLI accepts --no-notify (fails on held watch.lock with exit 1, not exit 2 flag error).
	syncHermetic(t)
	pc := newSyncPC(t, "a088-nonotify")
	pc.useFixture()
	remote := filepath.Join(syncTemp(t), "a088-remote")
	if _, _, code := pc.lw("sync", "init", remote, "--vault", pc.root); code != 0 {
		t.Fatal("init failed")
	}
	lockDir := filepath.Join(pc.root, ".llmwiki", "tmp")
	if err := os.MkdirAll(lockDir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(lockDir, "watch.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	defer syscall.Flock(int(f.Fd()), syscall.LOCK_UN)

	_, stderr, code := pc.lw("sync", "watch", "--no-notify", "--vault", pc.root)
	if code != 1 || !strings.Contains(stderr, "already running for this vault") {
		t.Fatalf("watch --no-notify exit %d, stderr %q; want exit 1 already running", code, stderr)
	}
}

// Additional checks: UTF-8 rune boundary truncation, notify error logged once per episode, remote-only recovery.
func TestA088NotifyEdgeCases(t *testing.T) {
	t.Run("truncate utf8 on rune boundary", func(t *testing.T) {
		// 199 ASCII bytes + 3-byte rune (e2 80 94 = em-dash) + more
		s := strings.Repeat("a", 199) + "\u2014" + "tail"
		got := a088TruncateUTF8(s, 200)
		if len(got) > 200 {
			t.Fatalf("len = %d > 200", len(got))
		}
		if !utf8.ValidString(got) {
			t.Fatalf("not valid utf8: %q", got)
		}
		if len(got) != 199 {
			t.Fatalf("len = %d, want 199", len(got))
		}
	})

	t.Run("notify error logged once per episode", func(t *testing.T) {
		now := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
		var logs []string
		cycleErr := a088DivergedCycleErr()

		w := &watchLoop{
			quiet:     3 * time.Second,
			maxWait:   30 * time.Second,
			interval:  15 * time.Second,
			vaultRoot: "/tmp/err-vault",
			now:       func() time.Time { return now },
			dirty: func() (vaultsync.DirtyState, error) {
				return vaultsync.DirtyState{Paths: []string{"notes/a.md"}, Newest: now.Add(-5 * time.Second)}, nil
			},
			remote: func() (bool, error) { return false, nil },
			cycle:  func() error { return cycleErr },
			logf:   func(format string, a ...any) { logs = append(logs, fmt.Sprintf(format, a...)) },
			notify: func(title, body string) error {
				return errors.New("notify-send not found")
			},
		}

		// Stop notification fails -> logged once.
		w.step()
		// Recovery notification also fails in same episode -> NOT logged a second time.
		now = now.Add(10 * time.Second)
		cycleErr = nil
		w.step()

		errLogs := 0
		for _, l := range logs {
			if strings.HasPrefix(l, "sync: desktop notification failed:") {
				errLogs++
			}
		}
		if errLogs != 1 {
			t.Fatalf("desktop notification failed logged %d times, want 1; logs=%v", errLogs, logs)
		}
	})

	t.Run("remote-only episode recovers on clean remote check", func(t *testing.T) {
		t0 := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
		now := t0
		var notices []a088Notice
		remoteErr := errors.New("dns lookup failed")

		w := &watchLoop{
			quiet:     3 * time.Second,
			maxWait:   30 * time.Second,
			interval:  15 * time.Second,
			vaultRoot: "/tmp/rem-vault",
			now:       func() time.Time { return now },
			dirty:     func() (vaultsync.DirtyState, error) { return vaultsync.DirtyState{}, nil },
			remote:    func() (bool, error) { return false, remoteErr },
			cycle:     func() error { return nil },
			logf:      func(format string, a ...any) {},
			notify: func(title, body string) error {
				notices = append(notices, a088Notice{title: title, body: body})
				return nil
			},
		}

		w.step()
		now = t0.Add(10 * time.Minute)
		w.step()
		if len(notices) != 1 {
			t.Fatalf("after 10m remote failure: got %d notices, want 1", len(notices))
		}
		now = t0.Add(11 * time.Minute)
		remoteErr = nil
		w.step()
		if len(notices) != 2 || notices[1].body != "sync works again" {
			t.Fatalf("after remote check succeeds: notices = %+v, want recovery", notices)
		}
	})
}
