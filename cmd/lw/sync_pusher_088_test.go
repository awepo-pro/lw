package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// b088WaitWaiting polls until p enters pusherWaiting so tests can deterministically
// observe a retry wait before calling Trigger or Flush.
func b088WaitWaiting(t *testing.T, p *syncPusher) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		p.mu.Lock()
		st := p.state
		p.mu.Unlock()
		if st == pusherWaiting {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("pusher never entered pusherWaiting")
}

// b088WaitChan waits for one value on ch or fails the test after 5s.
func b088WaitChan[T any](t *testing.T, ch <-chan T, label string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
		var zero T
		return zero
	}
}

// b088CaptureLogs temporarily routes slog.Default() into a thread-safe buffer
// and returns a reader for its current contents.
func b088CaptureLogs(t *testing.T) func() string {
	t.Helper()
	var mu sync.Mutex
	var buf bytes.Buffer
	h := slog.NewTextHandler(&b088SyncWriter{mu: &mu, buf: &buf}, nil)
	prev := slog.Default()
	slog.SetDefault(slog.New(h))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return func() string {
		mu.Lock()
		defer mu.Unlock()
		return buf.String()
	}
}

type b088SyncWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w *b088SyncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

// TestRetryAfterFailure (B1): run fails, fails, succeeds -> 3 runs,
// gaps >= retry[0], retry[1].
func TestRetryAfterFailure(t *testing.T) {
	readLogs := b088CaptureLogs(t)
	retry := []time.Duration{40 * time.Millisecond, 80 * time.Millisecond, 160 * time.Millisecond}

	var mu sync.Mutex
	var starts []time.Time
	done3 := make(chan struct{}, 1)

	var calls atomic.Int32
	p := newRetryingSyncPusher(func(ctx context.Context) syncPushResult {
		n := calls.Add(1)
		mu.Lock()
		starts = append(starts, time.Now())
		mu.Unlock()
		switch n {
		case 1:
			return syncPushResult{Err: errors.New("net down 1")}
		case 2:
			return syncPushResult{Err: errors.New("net down 2")}
		default:
			select {
			case done3 <- struct{}{}:
			default:
			}
			return syncPushResult{Remote: "r", Pushed: 1}
		}
	}, 5*time.Millisecond, retry, func(syncPushResult) bool { return true })

	p.Trigger()
	b088WaitChan(t, done3, "3rd push attempt")

	// Give fire() time to settle into pusherIdle and verify no 4th attempt starts.
	time.Sleep(100 * time.Millisecond)
	out := p.Flush(5*time.Second, nil)

	if got := calls.Load(); got != 3 {
		t.Fatalf("calls = %d, want 3", got)
	}
	if out.Err != nil || out.Pushed != 1 || out.Remote != "r" {
		t.Fatalf("flush = %+v, want Remote=r Pushed=1 Err=nil", out)
	}

	mu.Lock()
	gotStarts := append([]time.Time(nil), starts...)
	mu.Unlock()
	if len(gotStarts) != 3 {
		t.Fatalf("recorded %d start times, want 3", len(gotStarts))
	}
	gap1 := gotStarts[1].Sub(gotStarts[0])
	gap2 := gotStarts[2].Sub(gotStarts[1])
	if gap1 < retry[0] {
		t.Errorf("gap1 = %v, want >= %v", gap1, retry[0])
	}
	if gap2 < retry[1] {
		t.Errorf("gap2 = %v, want >= %v", gap2, retry[1])
	}

	logs := readLogs()
	if !strings.Contains(logs, `msg="hub: push failed, retrying"`) {
		t.Errorf("logs missing retry record:\n%s", logs)
	}
	if !strings.Contains(logs, "attempt=1") || !strings.Contains(logs, "attempt=2") {
		t.Errorf("logs missing attempt=1 and attempt=2:\n%s", logs)
	}
}

// TestRetryCapsAtLast (B2): 6 failures -> later gaps = last duration.
func TestRetryCapsAtLast(t *testing.T) {
	readLogs := b088CaptureLogs(t)
	retry := []time.Duration{15 * time.Millisecond, 30 * time.Millisecond, 60 * time.Millisecond}

	var mu sync.Mutex
	var starts []time.Time
	done7 := make(chan struct{}, 1)

	var calls atomic.Int32
	p := newRetryingSyncPusher(func(ctx context.Context) syncPushResult {
		n := calls.Add(1)
		mu.Lock()
		starts = append(starts, time.Now())
		mu.Unlock()
		if n <= 6 {
			return syncPushResult{Err: fmt.Errorf("fail %d", n)}
		}
		select {
		case done7 <- struct{}{}:
		default:
		}
		return syncPushResult{Remote: "r", Pushed: 1}
	}, 5*time.Millisecond, retry, func(syncPushResult) bool { return true })

	p.Trigger()
	b088WaitChan(t, done7, "7th push attempt after 6 failures")
	out := p.Flush(5*time.Second, nil)

	if got := calls.Load(); got != 7 {
		t.Fatalf("calls = %d, want 7 (6 failures + 1 success)", got)
	}
	if out.Err != nil || out.Pushed != 1 {
		t.Fatalf("flush = %+v, want success after 6 failures", out)
	}

	mu.Lock()
	gotStarts := append([]time.Time(nil), starts...)
	mu.Unlock()
	if len(gotStarts) != 7 {
		t.Fatalf("recorded %d starts, want 7", len(gotStarts))
	}

	last := retry[len(retry)-1]
	if gap0 := gotStarts[1].Sub(gotStarts[0]); gap0 < retry[0] {
		t.Errorf("gap0 = %v, want >= %v", gap0, retry[0])
	}
	if gap1 := gotStarts[2].Sub(gotStarts[1]); gap1 < retry[1] {
		t.Errorf("gap1 = %v, want >= %v", gap1, retry[1])
	}
	for i := 2; i < 6; i++ {
		gap := gotStarts[i+1].Sub(gotStarts[i])
		if gap < last {
			t.Errorf("gap[%d] = %v, want >= %v (capped at last)", i, gap, last)
		}
		if gap > 5*last {
			t.Errorf("gap[%d] = %v, unexpectedly much larger than last %v", i, gap, last)
		}
	}

	logs := readLogs()
	for _, attempt := range []int{3, 4, 5, 6} {
		want := fmt.Sprintf("in=%s attempt=%d", last, attempt)
		if !strings.Contains(logs, want) {
			t.Errorf("logs missing %q:\n%s", want, logs)
		}
	}
}

// TestRetryNotWhenUnretryable (B3): retryable false -> 1 run only.
func TestRetryNotWhenUnretryable(t *testing.T) {
	boom := errors.New("diverged")
	done1 := make(chan struct{}, 1)
	var calls atomic.Int32

	p := newRetryingSyncPusher(func(ctx context.Context) syncPushResult {
		calls.Add(1)
		select {
		case done1 <- struct{}{}:
		default:
		}
		return syncPushResult{Err: boom}
	}, 5*time.Millisecond, []time.Duration{20 * time.Millisecond, 40 * time.Millisecond}, func(syncPushResult) bool {
		return false
	})

	p.Trigger()
	b088WaitChan(t, done1, "1st push attempt")

	time.Sleep(100 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls after retry window = %d, want 1", got)
	}

	out := p.Flush(5*time.Second, nil)
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls after flush = %d, want 1", got)
	}
	if !errors.Is(out.Err, boom) {
		t.Fatalf("flush err = %v, want %v", out.Err, boom)
	}
}

// TestRetryFlushDuringWait (B4): Flush while waiting -> exactly one more run,
// Flush returns its result.
func TestRetryFlushDuringWait(t *testing.T) {
	done1 := make(chan struct{}, 1)
	var calls atomic.Int32

	p := newRetryingSyncPusher(func(ctx context.Context) syncPushResult {
		if calls.Add(1) == 1 {
			select {
			case done1 <- struct{}{}:
			default:
			}
			return syncPushResult{Err: errors.New("temporary failure")}
		}
		return syncPushResult{Remote: "r", Pushed: 3}
	}, 5*time.Millisecond, []time.Duration{time.Hour}, func(syncPushResult) bool {
		return true
	})

	p.Trigger()
	b088WaitChan(t, done1, "1st push attempt")
	b088WaitWaiting(t, p)

	start := time.Now()
	out := p.Flush(5*time.Second, nil)
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("Flush took %v; waited out the retry timer", d)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2 (initial failure + one final flush push)", got)
	}
	if out.Err != nil || out.Pushed != 3 || out.Remote != "r" {
		t.Fatalf("flush = %+v, want Remote=r Pushed=3 Err=nil", out)
	}
}

// TestTriggerDuringRetryWait (B5): Trigger -> next run after debounce, not the retry gap.
func TestTriggerDuringRetryWait(t *testing.T) {
	debounce := 30 * time.Millisecond
	done1 := make(chan struct{}, 1)
	call2At := make(chan time.Time, 1)
	var calls atomic.Int32

	p := newRetryingSyncPusher(func(ctx context.Context) syncPushResult {
		if calls.Add(1) == 1 {
			select {
			case done1 <- struct{}{}:
			default:
			}
			return syncPushResult{Err: errors.New("temporary failure")}
		}
		select {
		case call2At <- time.Now():
		default:
		}
		return syncPushResult{Remote: "r", Pushed: 1}
	}, debounce, []time.Duration{time.Hour}, func(syncPushResult) bool {
		return true
	})

	p.Trigger()
	b088WaitChan(t, done1, "1st push attempt")
	b088WaitWaiting(t, p)

	trigAt := time.Now()
	p.Trigger()
	secondStart := b088WaitChan(t, call2At, "2nd push after Trigger during retry wait")

	elapsed := secondStart.Sub(trigAt)
	if elapsed < debounce {
		t.Errorf("2nd push started after %v, want >= debounce %v", elapsed, debounce)
	}
	if elapsed > 2*time.Second {
		t.Errorf("2nd push started after %v, should not wait out 1h retry gap", elapsed)
	}

	out := p.Flush(5*time.Second, nil)
	if got := calls.Load(); got != 2 {
		t.Fatalf("calls = %d, want 2", got)
	}
	if out.Err != nil || out.Pushed != 1 {
		t.Fatalf("flush = %+v, want Remote=r Pushed=1 Err=nil", out)
	}
}

// TestPlainPusherNeverRetries (B6): newSyncPusher, failing run -> 1 run.
func TestPlainPusherNeverRetries(t *testing.T) {
	boom := errors.New("remote refused")
	done1 := make(chan struct{}, 1)
	var calls atomic.Int32

	p := newSyncPusher(func(ctx context.Context) syncPushResult {
		calls.Add(1)
		select {
		case done1 <- struct{}{}:
		default:
		}
		return syncPushResult{Err: boom}
	}, 5*time.Millisecond)

	p.Trigger()
	b088WaitChan(t, done1, "1st push attempt")

	time.Sleep(100 * time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls = %d, want 1", got)
	}

	out := p.Flush(5*time.Second, nil)
	if got := calls.Load(); got != 1 {
		t.Fatalf("calls after flush = %d, want 1", got)
	}
	if !errors.Is(out.Err, boom) {
		t.Fatalf("flush err = %v, want %v", out.Err, boom)
	}
}

// TestHubPushWaitsForLock (B7): lock held 2s by another holder -> runPush succeeds,
// not errSyncBusy.
func TestHubPushWaitsForLock(t *testing.T) {
	a, _, remote := syncPair(t)
	a.setConfig(fmt.Sprintf("[sync]\nremotes = [%q]\n[hub]\nport = 8780\nusers = [\"phone-user\"]\n", remote))
	a.act()

	devicesPath := filepath.Join(a.cfg, "hub-devices.json")
	_, pusher, err := newTestHubServer(a.root, a.configPath(), devicesPath)
	if err != nil {
		t.Fatalf("newTestHubServer: %v", err)
	}

	a.write("notes/lock-wait-push.md", "pushed after lock release\n")

	rel, err := lockVault(a.root)
	if err != nil {
		t.Fatalf("lockVault: %v", err)
	}
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(2 * time.Second)
		rel()
	}()
	t.Cleanup(func() { <-released })

	start := time.Now()
	pusher.Trigger()
	res := pusher.Flush(20*time.Second, nil)
	elapsed := time.Since(start)

	if res.Err != nil {
		t.Fatalf("hub runPush returned error %v (is errSyncBusy: %v), want nil", res.Err, errors.Is(res.Err, errSyncBusy))
	}
	if elapsed < 1900*time.Millisecond {
		t.Errorf("Flush finished in %v while lock was held 2s", elapsed)
	}
	if res.Pushed < 1 {
		t.Errorf("res.Pushed = %d, want >= 1", res.Pushed)
	}
	if got := remoteFile(t, remote, "notes/lock-wait-push.md"); got != "pushed after lock release" {
		t.Errorf("remote file = %q, want %q", got, "pushed after lock release")
	}
}
