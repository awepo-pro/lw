package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/awepo-pro/lw/internal/ledger"
	"github.com/awepo-pro/lw/internal/testutil"
)

// C8: TestCollectPinsRateFromBook, TestCollectWaitsWithoutRate, TestCollectLineFlagCurrency
func TestCollectPinsRateFromBook(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "currency = MOP\nUSD = 8.05\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-28.md")
	noteContent := "373.15 USD (security+ voucher) #course\n"
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	stdout, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-29"})
	})
	if code != 0 {
		t.Fatalf("code = %d, stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "collected 1 day note(s), 0 waiting") {
		t.Errorf("stdout missing collected summary:\n%s", stdout)
	}

	data, err := os.ReadFile(bkPath)
	if err != nil {
		t.Fatalf("read bk: %v", err)
	}
	wantLine := "2026-11-28, 373.15 USD @8.05 (security+ voucher) #course [[2026-11-28]]"
	if !strings.Contains(string(data), wantLine) {
		t.Errorf("bookkeeping.md missing pinned line %q:\n%s", wantLine, string(data))
	}
}

func TestCollectWaitsWithoutRate(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "currency = MOP\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-28.md")
	noteContent := "373.15 USD (x)\n"
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	stdout, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-29"})
	})
	if code != 0 {
		t.Fatalf("code = %d, stderr=%q", code, stderr)
	}
	wantWait := "waiting 2026-11-28.md: no rate for USD (add \"USD = <rate>\" to bookkeeping.md)"
	if !strings.Contains(stdout, wantWait) {
		t.Errorf("stdout missing waiting line %q:\n%s", wantWait, stdout)
	}
}

func TestCollectLineFlagCurrency(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "currency = MOP\nUSD = 8.05\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-28.md")
	if err := os.WriteFile(notePath, []byte("raw note\n"), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	stdout, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--day", "2026-11-28", "--line", "373.15 USD (security+ voucher)"})
	})
	if code != 0 {
		t.Fatalf("code = %d, stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "collected 1 day note(s), 0 waiting") {
		t.Errorf("stdout missing collected summary:\n%s", stdout)
	}

	data, err := os.ReadFile(bkPath)
	if err != nil {
		t.Fatalf("read bk: %v", err)
	}
	wantLine := "2026-11-28, 373.15 USD @8.05 (security+ voucher) [[2026-11-28]]"
	if !strings.Contains(string(data), wantLine) {
		t.Errorf("bookkeeping.md missing pinned line %q:\n%s", wantLine, string(data))
	}
}

// C10: TestCurrencyHeaderRateChangeKeepsHistory
func TestCurrencyHeaderRateChangeKeepsHistory(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "currency = MOP\nUSD = 8.05\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-28.md")
	noteContent := "10 USD (coffee)\n"
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	_, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-29"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}

	// Sum 1
	stdout1, stderr1, code1 := captureRun(t, func() int {
		return run([]string{"ledger", "sum", "2026-11", "--vault", root})
	})
	if code1 != 0 {
		t.Fatalf("sum1 code = %d, stderr=%q", code1, stderr1)
	}

	// Change header rate to 9
	bkData, err := os.ReadFile(bkPath)
	if err != nil {
		t.Fatalf("read bk: %v", err)
	}
	newBk := strings.Replace(string(bkData), "USD = 8.05", "USD = 9", 1)
	if err := os.WriteFile(bkPath, []byte(newBk), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	// Sum 2
	stdout2, stderr2, code2 := captureRun(t, func() int {
		return run([]string{"ledger", "sum", "2026-11", "--vault", root})
	})
	if code2 != 0 {
		t.Fatalf("sum2 code = %d, stderr=%q", code2, stderr2)
	}

	if stdout1 != stdout2 {
		t.Errorf("sum changed after header rate update:\nsum1: %s\nsum2: %s", stdout1, stdout2)
	}
}

// D1: TestCollectInsertsLateDayInOrder
func TestCollectInsertsLateDayInOrder(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "2026-11-07, 10 [[2026-11-07]]\n2026-11-08, 20 [[2026-11-08]]\n2026-11-13, 30 [[2026-11-13]]\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-06.md")
	noteContent := "5 (snack)\n"
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	_, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-20"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}

	data, err := os.ReadFile(bkPath)
	if err != nil {
		t.Fatalf("read bk: %v", err)
	}
	wantBk := "2026-11-06, 5 (snack) [[2026-11-06]]\n2026-11-07, 10 [[2026-11-07]]\n2026-11-08, 20 [[2026-11-08]]\n2026-11-13, 30 [[2026-11-13]]\n"
	if string(data) != wantBk {
		t.Errorf("bk content mismatch:\ngot:\n%s\nwant:\n%s", string(data), wantBk)
	}
}

// D2: TestCollectKeepsHandLinesInPlace
func TestCollectKeepsHandLinesInPlace(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "currency = MOP\n\n# comment\n2026-11-05, 10\nNov - \u5bb6\u7528 4000\n\nfree text line\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-04.md")
	noteContent := "5 (snack)\n"
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	_, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-20"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}

	data, err := os.ReadFile(bkPath)
	if err != nil {
		t.Fatalf("read bk: %v", err)
	}
	wantBk := "currency = MOP\n\n# comment\n2026-11-04, 5 (snack) [[2026-11-04]]\n2026-11-05, 10\nNov - \u5bb6\u7528 4000\n\nfree text line\n"
	if string(data) != wantBk {
		t.Errorf("bk content mismatch:\ngot:\n%s\nwant:\n%s", string(data), wantBk)
	}
}

// D3: TestCollectSameDayAfterExisting
func TestCollectSameDayAfterExisting(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "2026-11-10, 5\n2026-11-12, 20 [[2026-11-12]]\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-10.md")
	noteContent := "44 (kfc)\n"
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	_, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-20"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}

	data, err := os.ReadFile(bkPath)
	if err != nil {
		t.Fatalf("read bk: %v", err)
	}
	wantBk := "2026-11-10, 5\n2026-11-10, 44 (kfc) [[2026-11-10]]\n2026-11-12, 20 [[2026-11-12]]\n"
	if string(data) != wantBk {
		t.Errorf("bk content mismatch:\ngot:\n%s\nwant:\n%s", string(data), wantBk)
	}
}

// D4: TestCollectAppendsWhenLatest
func TestCollectAppendsWhenLatest(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "2026-11-05, 10 [[2026-11-05]]\n2026-11-06, 20 [[2026-11-06]]\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-10.md")
	noteContent := "30 (groceries)\n"
	if err := os.WriteFile(notePath, []byte(noteContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	_, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-20"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}

	data, err := os.ReadFile(bkPath)
	if err != nil {
		t.Fatalf("read bk: %v", err)
	}
	wantBk := "2026-11-05, 10 [[2026-11-05]]\n2026-11-06, 20 [[2026-11-06]]\n2026-11-10, 30 (groceries) [[2026-11-10]]\n"
	if string(data) != wantBk {
		t.Errorf("bk content mismatch:\ngot:\n%s\nwant:\n%s", string(data), wantBk)
	}
}

// A1: TestAmendSupersetReplaces
func TestAmendSupersetReplaces(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "2026-11-16, 28 + 15 (drinks) [[2026-11-16]]\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	archDir := filepath.Join(root, "ledger", "2026", "11")
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatalf("mkdir arch: %v", err)
	}
	archFile := filepath.Join(archDir, "2026-11-16.md")
	if err := os.WriteFile(archFile, []byte("28\n15(drinks)\n"), 0o644); err != nil {
		t.Fatalf("write arch: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-16.md")
	rootContent := "28\n15 (drinks)\n20\n"
	if err := os.WriteFile(notePath, []byte(rootContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	stdout, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-20"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}
	wantAmended := "amended 2026-11-16: 28 + 15 (drinks) + 20 -> ledger/2026/11/2026-11-16.md"
	if !strings.Contains(stdout, wantAmended) {
		t.Errorf("stdout missing amended line %q:\n%s", wantAmended, stdout)
	}
	wantSummary := "collected 1 day note(s) (1 amended), 0 waiting"
	if !strings.Contains(stdout, wantSummary) {
		t.Errorf("stdout missing summary %q:\n%s", wantSummary, stdout)
	}

	bkData, err := os.ReadFile(bkPath)
	if err != nil {
		t.Fatalf("read bk: %v", err)
	}
	wantBk := "2026-11-16, 28 + 15 (drinks) + 20 [[2026-11-16]]\n"
	if string(bkData) != wantBk {
		t.Errorf("bk mismatch: got %q, want %q", string(bkData), wantBk)
	}

	archData, err := os.ReadFile(archFile)
	if err != nil {
		t.Fatalf("read arch: %v", err)
	}
	if string(archData) != rootContent {
		t.Errorf("arch mismatch: got %q, want %q", string(archData), rootContent)
	}

	if _, err := os.Stat(notePath); !os.IsNotExist(err) {
		t.Errorf("root note was not removed")
	}

	// Check exit code of lw ledger check
	_, _, checkCode := captureRun(t, func() int {
		return run([]string{"ledger", "check", "--vault", root})
	})
	if checkCode != 0 {
		t.Errorf("ledger check returned code %d, want 0", checkCode)
	}
}

// A2: TestAmendTagChangeStillSuperset
func TestAmendTagChangeStillSuperset(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "2026-11-15, 26 #daily + 140 (jacket) [[2026-11-15]]\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	archDir := filepath.Join(root, "ledger", "2026", "11")
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatalf("mkdir arch: %v", err)
	}
	archFile := filepath.Join(archDir, "2026-11-15.md")
	if err := os.WriteFile(archFile, []byte("26 #daily \n140 (jacket) \n"), 0o644); err != nil {
		t.Fatalf("write arch: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-15.md")
	rootContent := "26  \n140 (jacket) #social \n15 (drink)\n15 (tmr breakfast)\n"
	if err := os.WriteFile(notePath, []byte(rootContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	_, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-20"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}

	bkData, err := os.ReadFile(bkPath)
	if err != nil {
		t.Fatalf("read bk: %v", err)
	}
	wantBk := "2026-11-15, 26 + 140 (jacket) #social + 15 (drink) + 15 (tmr breakfast) [[2026-11-15]]\n"
	if string(bkData) != wantBk {
		t.Errorf("bk mismatch:\ngot:  %q\nwant: %q", string(bkData), wantBk)
	}
}

// A3: TestAmendFreshNoteAppends
func TestAmendFreshNoteAppends(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "2026-11-14, 51 [[2026-11-14]]\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	archDir := filepath.Join(root, "ledger", "2026", "11")
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatalf("mkdir arch: %v", err)
	}
	archFile := filepath.Join(archDir, "2026-11-14.md")
	archContent := "51\n"
	if err := os.WriteFile(archFile, []byte(archContent), 0o644); err != nil {
		t.Fatalf("write arch: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-14.md")
	rootContent := "42.5 (pharmacy )\n58 (x)\n36 (egg)\n"
	if err := os.WriteFile(notePath, []byte(rootContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	_, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-20"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}

	bkData, err := os.ReadFile(bkPath)
	if err != nil {
		t.Fatalf("read bk: %v", err)
	}
	wantBk := "2026-11-14, 51 + 42.50 (pharmacy) + 58 (x) + 36 (egg) [[2026-11-14]]\n"
	if string(bkData) != wantBk {
		t.Errorf("bk mismatch:\ngot:  %q\nwant: %q", string(bkData), wantBk)
	}

	archData, err := os.ReadFile(archFile)
	if err != nil {
		t.Fatalf("read arch: %v", err)
	}
	wantArch := archContent + rootContent
	if string(archData) != wantArch {
		t.Errorf("arch mismatch:\ngot:  %q\nwant: %q", string(archData), wantArch)
	}
}

// A4: TestAmendRefusesHandEditedLine
func TestAmendRefusesHandEditedLine(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "2026-11-16, 28 + 15 (drinks) #food [[2026-11-16]]\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	archDir := filepath.Join(root, "ledger", "2026", "11")
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatalf("mkdir arch: %v", err)
	}
	archFile := filepath.Join(archDir, "2026-11-16.md")
	if err := os.WriteFile(archFile, []byte("28\n15(drinks)\n"), 0o644); err != nil {
		t.Fatalf("write arch: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-16.md")
	rootContent := "28\n15 (drinks)\n20\n"
	if err := os.WriteFile(notePath, []byte(rootContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	stdout, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-20"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}
	wantWait := "waiting 2026-11-16.md: the 2026-11-16 line in bookkeeping.md was edited by hand; change it there, or delete it and collect again"
	if !strings.Contains(stdout, wantWait) {
		t.Errorf("stdout missing waiting line %q:\n%s", wantWait, stdout)
	}

	// Files must be byte-identical after
	bkAfter, _ := os.ReadFile(bkPath)
	if string(bkAfter) != bkContent {
		t.Errorf("bk modified: %q != %q", string(bkAfter), bkContent)
	}
	if _, err := os.Stat(notePath); err != nil {
		t.Errorf("notePath missing after refused amend: %v", err)
	}
}

// A5: TestAmendRefusesTwoLines
func TestAmendRefusesTwoLines(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "2026-11-16, 28 [[2026-11-16]]\n2026-11-16, 15 [[2026-11-16]]\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	archDir := filepath.Join(root, "ledger", "2026", "11")
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatalf("mkdir arch: %v", err)
	}
	archFile := filepath.Join(archDir, "2026-11-16.md")
	if err := os.WriteFile(archFile, []byte("28\n"), 0o644); err != nil {
		t.Fatalf("write arch: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-16.md")
	rootContent := "28\n20\n"
	if err := os.WriteFile(notePath, []byte(rootContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	stdout, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-20"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}
	wantWait := "waiting 2026-11-16.md: bookkeeping.md has 2 lines for 2026-11-16; fix them by hand"
	if !strings.Contains(stdout, wantWait) {
		t.Errorf("stdout missing waiting line %q:\n%s", wantWait, stdout)
	}

	bkAfter, _ := os.ReadFile(bkPath)
	if string(bkAfter) != bkContent {
		t.Errorf("bk modified: %q != %q", string(bkAfter), bkContent)
	}
}

// A6: TestAmendDryRunWritesNothing
func TestAmendDryRunWritesNothing(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "2026-11-16, 28 + 15 (drinks) [[2026-11-16]]\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	archDir := filepath.Join(root, "ledger", "2026", "11")
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatalf("mkdir arch: %v", err)
	}
	archFile := filepath.Join(archDir, "2026-11-16.md")
	archContent := "28\n15(drinks)\n"
	if err := os.WriteFile(archFile, []byte(archContent), 0o644); err != nil {
		t.Fatalf("write arch: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-16.md")
	rootContent := "28\n15 (drinks)\n20\n"
	if err := os.WriteFile(notePath, []byte(rootContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	stdout, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--dry-run", "--vault", root, "--today", "2026-11-20"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}
	wantAmended := "would amend 2026-11-16: 28 + 15 (drinks) + 20 -> ledger/2026/11/2026-11-16.md"
	if !strings.Contains(stdout, wantAmended) {
		t.Errorf("stdout missing would amend line %q:\n%s", wantAmended, stdout)
	}
	wantSummary := "would collect 1 day note(s) (1 amended), 0 waiting"
	if !strings.Contains(stdout, wantSummary) {
		t.Errorf("stdout missing summary %q:\n%s", wantSummary, stdout)
	}

	// Check files are untouched
	bkAfter, _ := os.ReadFile(bkPath)
	if string(bkAfter) != bkContent {
		t.Errorf("bk modified: %q != %q", string(bkAfter), bkContent)
	}
	archAfter, _ := os.ReadFile(archFile)
	if string(archAfter) != archContent {
		t.Errorf("arch modified: %q != %q", string(archAfter), archContent)
	}
	noteAfter, _ := os.ReadFile(notePath)
	if string(noteAfter) != rootContent {
		t.Errorf("note modified: %q != %q", string(noteAfter), rootContent)
	}
}

// A7: TestAmendKeepsPinnedRate
func TestAmendKeepsPinnedRate(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "currency = MOP\nUSD = 9\n\n2026-11-16, 373.15 USD @8.05 (security+ voucher) [[2026-11-16]]\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	archDir := filepath.Join(root, "ledger", "2026", "11")
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatalf("mkdir arch: %v", err)
	}
	archFile := filepath.Join(archDir, "2026-11-16.md")
	if err := os.WriteFile(archFile, []byte("373.15 USD (security+ voucher)\n"), 0o644); err != nil {
		t.Fatalf("write arch: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-16.md")
	rootContent := "373.15 USD (security+ voucher)\n10 USD\n"
	if err := os.WriteFile(notePath, []byte(rootContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	_, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--today", "2026-11-20"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}

	bkData, err := os.ReadFile(bkPath)
	if err != nil {
		t.Fatalf("read bk: %v", err)
	}
	wantLine := "2026-11-16, 373.15 USD @8.05 (security+ voucher) + 10 USD @9 [[2026-11-16]]\n"
	if !strings.Contains(string(bkData), wantLine) {
		t.Errorf("bk missing wantLine %q:\n%s", wantLine, string(bkData))
	}
}

// A8: TestAmendLineFlagReplaces
func TestAmendLineFlagReplaces(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LW_VAULT", "")

	root := testutil.CopyFixture(t, "minimal")
	bkPath := filepath.Join(root, ledger.LooseFile)
	bkContent := "2026-11-16, 28 + 15 (drinks) [[2026-11-16]]\n"
	if err := os.WriteFile(bkPath, []byte(bkContent), 0o644); err != nil {
		t.Fatalf("write bk: %v", err)
	}

	archDir := filepath.Join(root, "ledger", "2026", "11")
	if err := os.MkdirAll(archDir, 0o755); err != nil {
		t.Fatalf("mkdir arch: %v", err)
	}
	archFile := filepath.Join(archDir, "2026-11-16.md")
	if err := os.WriteFile(archFile, []byte("28\n15(drinks)\n"), 0o644); err != nil {
		t.Fatalf("write arch: %v", err)
	}

	notePath := filepath.Join(root, "2026-11-16.md")
	rootContent := "something completely different\n"
	if err := os.WriteFile(notePath, []byte(rootContent), 0o644); err != nil {
		t.Fatalf("write note: %v", err)
	}

	stdout, stderr, code := captureRun(t, func() int {
		return run([]string{"ledger", "collect", "--vault", root, "--day", "2026-11-16", "--line", "44 (kfc)"})
	})
	if code != 0 {
		t.Fatalf("collect code = %d, stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, "amended 2026-11-16: 44 (kfc)") {
		t.Errorf("stdout missing amended line:\n%s", stdout)
	}

	bkData, err := os.ReadFile(bkPath)
	if err != nil {
		t.Fatalf("read bk: %v", err)
	}
	wantBk := "2026-11-16, 44 (kfc) [[2026-11-16]]\n"
	if string(bkData) != wantBk {
		t.Errorf("bk mismatch: got %q, want %q", string(bkData), wantBk)
	}

	archData, err := os.ReadFile(archFile)
	if err != nil {
		t.Fatalf("read arch: %v", err)
	}
	if string(archData) != rootContent {
		t.Errorf("arch mismatch: got %q, want %q", string(archData), rootContent)
	}
}
