package vaultsync

import (
	"path/filepath"
	"strings"
	"testing"
)

// A5-1: a .gitignore carrying a stamp N > IgnoreVersion is left byte-identical by CommitWork.
func TestIgnoreVersionStamp2Kept(t *testing.T) {
	hermetic(t)
	p := newPair(t)

	if IgnoreVersion != 1 {
		t.Fatalf("IgnoreVersion = %d, want 1", IgnoreVersion)
	}

	newer := Ignore + "# lw-ignore-version: 2\n/.obsidian/future-cache\n"
	put(t, p.a, ".gitignore", newer)
	git(t, p.a, "add", ".gitignore")
	git(t, p.a, "commit", "--quiet", "-m", "newer lw ignore")

	committed, err := CommitWork(opts(p.a, p.remote), "lw sync")
	if err != nil {
		t.Fatalf("CommitWork: %v", err)
	}
	if committed {
		t.Fatalf("CommitWork committed = true, want false (stamp 2 must not be rewritten)")
	}
	if got := readFile(t, filepath.Join(p.a, ".gitignore")); got != newer {
		t.Fatalf(".gitignore was modified:\ngot:\n%s\nwant:\n%s", got, newer)
	}
}

// A5-2: a .gitignore carrying stamp 1 with an extra line is rewritten to Ignore.
func TestIgnoreVersionStamp1Rewritten(t *testing.T) {
	hermetic(t)
	p := newPair(t)

	withStamp1 := "# lw-ignore-version: 1\n" + Ignore + "extra-line\n"
	put(t, p.a, ".gitignore", withStamp1)
	git(t, p.a, "add", ".gitignore")
	git(t, p.a, "commit", "--quiet", "-m", "stamp 1 with extra")

	committed, err := CommitWork(opts(p.a, p.remote), "lw sync")
	if err != nil {
		t.Fatalf("CommitWork: %v", err)
	}
	if !committed {
		t.Fatalf("CommitWork committed = false, want true")
	}
	if got := readFile(t, filepath.Join(p.a, ".gitignore")); got != Ignore {
		t.Fatalf(".gitignore = %q, want Ignore", got)
	}
}

// A5-3: an unstamped .gitignore whose bytes differ from Ignore is rewritten to Ignore.
func TestIgnoreVersionUnstampedRewritten(t *testing.T) {
	hermetic(t)
	p := newPair(t)

	put(t, p.a, ".gitignore", "/.llmwiki/index.gob\ncustom\n")
	git(t, p.a, "add", ".gitignore")
	git(t, p.a, "commit", "--quiet", "-m", "unstamped different")

	committed, err := CommitWork(opts(p.a, p.remote), "lw sync")
	if err != nil {
		t.Fatalf("CommitWork: %v", err)
	}
	if !committed {
		t.Fatalf("CommitWork committed = false, want true")
	}
	if got := readFile(t, filepath.Join(p.a, ".gitignore")); got != Ignore {
		t.Fatalf(".gitignore = %q, want Ignore", got)
	}
}

// A5-4: Ignore itself contains no stamp line (v2.68.0 bytes unchanged).
func TestIgnoreHasNoStamp(t *testing.T) {
	if strings.Contains(Ignore, "# lw-ignore-version:") {
		t.Fatalf("Ignore contains a version stamp line, want none:\n%s", Ignore)
	}
}
