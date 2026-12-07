package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// A1-6: isNewestWinsPath table.
func TestIsNewestWinsPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{".gitignore", true},
		{".obsidian/app.json", true},
		{".obsidian/plugins/x/data.json", true},
		{"notes/a.md", false},
		{"wiki/a.md", false},
		{".obsidianx/a", false},
		{"a/.gitignore", false},
	}
	for _, tc := range cases {
		if got := isNewestWinsPath(tc.path); got != tc.want {
			t.Errorf("isNewestWinsPath(%q) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

// A1-7: lw sync prints the frozen line for a graph.json clash (exit 0), both remote-newer and local-newer.
func TestA088NewestWinsCmd(t *testing.T) {
	t.Run("remote newer", func(t *testing.T) {
		a, b, _ := syncPair(t)
		t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

		t.Setenv("GIT_AUTHOR_DATE", t0.Format(time.RFC3339))
		t.Setenv("GIT_COMMITTER_DATE", t0.Format(time.RFC3339))
		a.write(".obsidian/graph.json", `{"v":0}`+"\n")
		if _, _, code := a.lw("sync"); code != 0 {
			t.Fatal("A initial sync failed")
		}
		if _, _, code := b.lw("sync"); code != 0 {
			t.Fatal("B initial sync failed")
		}

		// B commits earlier locally; A commits later and pushes.
		tLocal := t0.Add(1 * time.Minute).Format(time.RFC3339)
		t.Setenv("GIT_AUTHOR_DATE", tLocal)
		t.Setenv("GIT_COMMITTER_DATE", tLocal)
		b.write(".obsidian/graph.json", `{"v":"b-older"}`+"\n")
		b.git("add", "-A")
		b.git("commit", "--quiet", "-m", "lw sync")

		tRemote := t0.Add(5 * time.Minute).Format(time.RFC3339)
		t.Setenv("GIT_AUTHOR_DATE", tRemote)
		t.Setenv("GIT_COMMITTER_DATE", tRemote)
		a.write(".obsidian/graph.json", `{"v":"a-newer"}`+"\n")
		if _, _, code := a.lw("sync"); code != 0 {
			t.Fatal("A sync failed")
		}

		stdout, stderr, code := b.lw("sync")
		if code != 0 {
			t.Fatalf("B sync exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		if got := b.read(".obsidian/graph.json"); got != `{"v":"a-newer"}`+"\n" {
			t.Fatalf("B graph.json = %q, want remote", got)
		}
		wantPrefix := "settings changed here and on the remote: .obsidian/graph.json: kept the newer (remote), the other is in refs/lw/kept/"
		if !strings.Contains(stdout, wantPrefix) {
			t.Fatalf("stdout does not contain %q\ngot:\n%s", wantPrefix, stdout)
		}
	})

	t.Run("local newer", func(t *testing.T) {
		a, b, _ := syncPair(t)
		t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

		t.Setenv("GIT_AUTHOR_DATE", t0.Format(time.RFC3339))
		t.Setenv("GIT_COMMITTER_DATE", t0.Format(time.RFC3339))
		a.write(".obsidian/graph.json", `{"v":0}`+"\n")
		if _, _, code := a.lw("sync"); code != 0 {
			t.Fatal("A initial sync failed")
		}
		if _, _, code := b.lw("sync"); code != 0 {
			t.Fatal("B initial sync failed")
		}

		// A commits earlier and pushes; B commits later locally.
		tRemote := t0.Add(1 * time.Minute).Format(time.RFC3339)
		t.Setenv("GIT_AUTHOR_DATE", tRemote)
		t.Setenv("GIT_COMMITTER_DATE", tRemote)
		a.write(".obsidian/graph.json", `{"v":"a-older"}`+"\n")
		if _, _, code := a.lw("sync"); code != 0 {
			t.Fatal("A sync failed")
		}
		remoteSHA := a.git("rev-parse", "HEAD")

		tLocal := t0.Add(5 * time.Minute).Format(time.RFC3339)
		t.Setenv("GIT_AUTHOR_DATE", tLocal)
		t.Setenv("GIT_COMMITTER_DATE", tLocal)
		b.write(".obsidian/graph.json", `{"v":"b-newer"}`+"\n")
		b.git("add", "-A")
		b.git("commit", "--quiet", "-m", "lw sync")

		stdout, stderr, code := b.lw("sync")
		if code != 0 {
			t.Fatalf("B sync exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		if got := b.read(".obsidian/graph.json"); got != `{"v":"b-newer"}`+"\n" {
			t.Fatalf("B graph.json = %q, want local", got)
		}
		wantLine := fmt.Sprintf("settings changed here and on the remote: .obsidian/graph.json: kept the newer (this PC), the other is in commit %s\n", remoteSHA[:7])
		if !strings.Contains(stdout, wantLine) {
			t.Fatalf("stdout does not contain %q\ngot:\n%s", wantLine, stdout)
		}
	})
}
