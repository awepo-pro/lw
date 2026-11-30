package ledger

import (
	"strings"
	"testing"
)

// C1: TestCurrencyConvertsWithFileRate
func TestCurrencyConvertsWithFileRate(t *testing.T) {
	content := `currency = MOP
USD = 8.05

2026-11-28, 373.15 USD (security+ voucher) #course
2026-11-29, 0.01 USD @0.5
`
	entries, issues, _, _ := ParseLoose("bookkeeping.md", []byte(content))
	if len(issues) > 0 {
		t.Fatalf("unexpected issues: %+v", issues)
	}
	if len(entries) != 2 {
		t.Fatalf("want 2 entries, got %d", len(entries))
	}

	e1 := entries[0]
	if e1.Cents != -300386 {
		t.Errorf("e1 Cents = %d, want -300386", e1.Cents)
	}
	if e1.Currency != "MOP" {
		t.Errorf("e1 Currency = %q, want MOP", e1.Currency)
	}
	if e1.OrigCents != -37315 {
		t.Errorf("e1 OrigCents = %d, want -37315", e1.OrigCents)
	}
	if e1.OrigCurrency != "USD" {
		t.Errorf("e1 OrigCurrency = %q, want USD", e1.OrigCurrency)
	}
	if e1.RateMicros != 8050000 {
		t.Errorf("e1 RateMicros = %d, want 8050000", e1.RateMicros)
	}
	if e1.Category != "course" {
		t.Errorf("e1 Category = %q, want course", e1.Category)
	}
	if e1.Note != "security+ voucher" {
		t.Errorf("e1 Note = %q, want 'security+ voucher'", e1.Note)
	}

	e2 := entries[1]
	if e2.Cents != -1 {
		t.Errorf("e2 Cents = %d, want -1", e2.Cents)
	}
	if e2.OrigCents != -1 {
		t.Errorf("e2 OrigCents = %d, want -1", e2.OrigCents)
	}
	if e2.OrigCurrency != "USD" {
		t.Errorf("e2 OrigCurrency = %q, want USD", e2.OrigCurrency)
	}
	if e2.RateMicros != 500000 {
		t.Errorf("e2 RateMicros = %d, want 500000", e2.RateMicros)
	}
}

// C2: TestCurrencyItemRateOverridesFile
func TestCurrencyItemRateOverridesFile(t *testing.T) {
	content := `currency = MOP
USD = 8.05

2026-11-28, 10 USD @8.1
`
	entries, issues, _, _ := ParseLoose("bookkeeping.md", []byte(content))
	if len(issues) > 0 {
		t.Fatalf("unexpected issues: %+v", issues)
	}
	if len(entries) != 1 {
		t.Fatalf("want 1 entry, got %d", len(entries))
	}
	e := entries[0]
	if e.Cents != -8100 {
		t.Errorf("e Cents = %d, want -8100", e.Cents)
	}
	if e.OrigCents != -1000 {
		t.Errorf("e OrigCents = %d, want -1000", e.OrigCents)
	}
	if e.OrigCurrency != "USD" {
		t.Errorf("e OrigCurrency = %q, want USD", e.OrigCurrency)
	}
	if e.RateMicros != 8100000 {
		t.Errorf("e RateMicros = %d, want 8100000", e.RateMicros)
	}
}

// C3: TestCurrencyMissingRateIsIssue and TestCurrencyNeedsFileCurrency
func TestCurrencyMissingRateIsIssue(t *testing.T) {
	content := `currency = MOP

2026-11-28, 10 USD
`
	entries, issues, _, _ := ParseLoose("bookkeeping.md", []byte(content))
	if len(entries) != 0 {
		t.Errorf("want 0 entries, got %d", len(entries))
	}
	wantMsg := `no rate for USD (add "USD = <rate>" to bookkeeping.md, or write <amount> USD @<rate>)`
	found := false
	for _, iss := range issues {
		if strings.Contains(iss.Msg, wantMsg) {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("missing expected issue %q in %+v", wantMsg, issues)
	}
}

func TestCurrencyNeedsFileCurrency(t *testing.T) {
	content := `USD = 8.05

2026-11-28, 10 USD
`
	entries, issues, _, _ := ParseLoose("bookkeeping.md", []byte(content))
	if len(entries) != 0 {
		t.Errorf("want 0 entries, got %d", len(entries))
	}
	wantMsg := `a currency code needs "currency = XXX" at the top of bookkeeping.md`
	found := false
	for _, iss := range issues {
		if strings.Contains(iss.Msg, wantMsg) {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("missing expected issue %q in %+v", wantMsg, issues)
	}
}

// C4: TestCurrencyLastDirectiveWins and TestCurrencyBadRate
func TestCurrencyLastDirectiveWins(t *testing.T) {
	content := `currency = MOP
USD = 8.05
usd = 9

2026-11-28, 10 USD
`
	entries, issues, _, _ := ParseLoose("bookkeeping.md", []byte(content))
	if len(issues) > 0 {
		t.Fatalf("unexpected issues: %+v", issues)
	}
	if len(entries) != 1 {
		t.Fatalf("want 1 entry, got %d", len(entries))
	}
	e := entries[0]
	if e.Cents != -9000 {
		t.Errorf("e Cents = %d, want -9000", e.Cents)
	}
	if e.RateMicros != 9000000 {
		t.Errorf("e RateMicros = %d, want 9000000", e.RateMicros)
	}
}

func TestCurrencyBadRate(t *testing.T) {
	content := `currency = MOP
USD = bad

2026-11-28, 10 USD @0
2026-11-29, 10 USD @xyz
`
	_, issues, _, _ := ParseLoose("bookkeeping.md", []byte(content))
	wantBadUSD := `bad rate "bad"`
	foundBadUSD := false
	for _, iss := range issues {
		if strings.Contains(iss.Msg, wantBadUSD) {
			foundBadUSD = true
			break
		}
	}
	if !foundBadUSD {
		t.Errorf("missing issue %q in %+v", wantBadUSD, issues)
	}

	wantBad0 := `bad rate "0"`
	foundBad0 := false
	for _, iss := range issues {
		if strings.Contains(iss.Msg, wantBad0) {
			foundBad0 = true
			break
		}
	}
	if !foundBad0 {
		t.Errorf("missing issue %q in %+v", wantBad0, issues)
	}

	wantBadXYZ := `bad rate "xyz"`
	foundBadXYZ := false
	for _, iss := range issues {
		if strings.Contains(iss.Msg, wantBadXYZ) {
			foundBadXYZ = true
			break
		}
	}
	if !foundBadXYZ {
		t.Errorf("missing issue %q in %+v", wantBadXYZ, issues)
	}
}

// C5: TestCurrencySameAsFileNoConversion
func TestCurrencySameAsFileNoConversion(t *testing.T) {
	content := `currency = MOP

2026-11-28, 44 MOP
`
	entries, issues, _, _ := ParseLoose("bookkeeping.md", []byte(content))
	if len(issues) > 0 {
		t.Fatalf("unexpected issues: %+v", issues)
	}
	if len(entries) != 1 {
		t.Fatalf("want 1 entry, got %d", len(entries))
	}
	e := entries[0]
	if e.Cents != -4400 {
		t.Errorf("e Cents = %d, want -4400", e.Cents)
	}
	if e.Currency != "MOP" {
		t.Errorf("e Currency = %q, want MOP", e.Currency)
	}
	if e.OrigCents != 0 {
		t.Errorf("e OrigCents = %d, want 0", e.OrigCents)
	}
	if e.OrigCurrency != "" {
		t.Errorf("e OrigCurrency = %q, want ''", e.OrigCurrency)
	}
	if e.RateMicros != 0 {
		t.Errorf("e RateMicros = %d, want 0", e.RateMicros)
	}
}

// C6: TestCurrencyLowercaseGuard
func TestCurrencyLowercaseGuard(t *testing.T) {
	content := `currency = MOP
USD = 8.05

2026-11-28, 10 usd
2026-11-29, 10 (usd (hack the box))
2026-11-30, 45 kfc
`
	entries, issues, _, _ := ParseLoose("bookkeeping.md", []byte(content))
	wantMsg := `write the currency in capitals: "10 USD" (or put the word in parentheses)`
	found := false
	for _, iss := range issues {
		if strings.Contains(iss.Msg, wantMsg) {
			found = true
			break
		}
	}
	if !found {
		t.Errorf("missing issue %q in %+v", wantMsg, issues)
	}

	// 10 (usd (hack the box)) and 45 kfc should be valid entries
	var noteEntries []Entry
	for _, e := range entries {
		if e.Date == "2026-11-29" || e.Date == "2026-11-30" {
			noteEntries = append(noteEntries, e)
		}
	}
	if len(noteEntries) != 2 {
		t.Fatalf("want 2 note entries, got %d", len(noteEntries))
	}
	if noteEntries[0].Note != "usd (hack the box)" || noteEntries[0].Cents != -1000 {
		t.Errorf("entry 0: note=%q, cents=%d", noteEntries[0].Note, noteEntries[0].Cents)
	}
	if noteEntries[1].Note != "kfc" || noteEntries[1].Cents != -4500 {
		t.Errorf("entry 1: note=%q, cents=%d", noteEntries[1].Note, noteEntries[1].Cents)
	}

	// Also check ParseDayNote
	dn1 := ParseDayNote("2026-11-28.md", "2026-11-28", []byte("10 usd\n"))
	if len(dn1.Issues) == 0 || !strings.Contains(dn1.Issues[0].Msg, wantMsg) {
		t.Errorf("ParseDayNote 10 usd: want issue %q, got %+v", wantMsg, dn1.Issues)
	}

	dn2 := ParseDayNote("2026-11-28.md", "2026-11-28", []byte("voucher 373.15 usd\n"))
	wantMsg2 := `write the currency in capitals: "373.15 USD" (or put the word in parentheses)`
	if len(dn2.Issues) == 0 || !strings.Contains(dn2.Issues[0].Msg, wantMsg2) {
		t.Errorf("ParseDayNote note-first usd: want issue %q, got %+v", wantMsg2, dn2.Issues)
	}

	dn3 := ParseDayNote("2026-11-28.md", "2026-11-28", []byte("voucher 373.15 USD\n"))
	if len(dn3.Issues) > 0 {
		t.Fatalf("ParseDayNote voucher 373.15 USD unexpected issues: %+v", dn3.Issues)
	}
	if len(dn3.Entries) != 1 {
		t.Fatalf("ParseDayNote want 1 entry, got %d", len(dn3.Entries))
	}
	e := dn3.Entries[0]
	if e.Cents != -37315 || e.Currency != "USD" || e.OrigCents != -37315 || e.OrigCurrency != "USD" || e.Note != "voucher" {
		t.Errorf("ParseDayNote entry mismatch: %+v", e)
	}
}

// C7: TestCentralLinePinsRate and TestCentralLineNoCurrencyUnchanged
func TestCentralLinePinsRate(t *testing.T) {
	entries := []Entry{
		{
			Cents:        -300386,
			Currency:     "MOP",
			OrigCents:    -37315,
			OrigCurrency: "USD",
			RateMicros:   8050000,
			Note:         "security+ voucher",
			Category:     "course",
		},
	}
	got := CentralLine("2026-11-28", entries)
	want := "2026-11-28, 373.15 USD @8.05 (security+ voucher) #course [[2026-11-28]]"
	if got != want {
		t.Errorf("CentralLine:\ngot:  %q\nwant: %q", got, want)
	}
}

func TestCentralLineNoCurrencyUnchanged(t *testing.T) {
	entries := []Entry{
		{
			Cents:    -4400,
			Currency: "MOP",
			Note:     "kfc",
			Category: "food",
		},
	}
	got := CentralLine("2026-11-28", entries)
	want := "2026-11-28, 44 (kfc) #food [[2026-11-28]]"
	if got != want {
		t.Errorf("CentralLine:\ngot:  %q\nwant: %q", got, want)
	}
}

// C9: TestReportShowsConverted
func TestReportShowsConverted(t *testing.T) {
	b := Book{
		Currency: "MOP",
		Entries: []Entry{
			{
				Date:         "2026-11-28",
				Month:        "2026-11",
				Cents:        -300386,
				Currency:     "MOP",
				OrigCents:    -37315,
				OrigCurrency: "USD",
				RateMicros:   8050000,
				Kind:         KindDay,
			},
			{
				Date:         "2026-11-29",
				Month:        "2026-11",
				Cents:        -8100,
				Currency:     "MOP",
				OrigCents:    -1000,
				OrigCurrency: "USD",
				RateMicros:   8100000,
				Kind:         KindDay,
			},
		},
	}
	rep := Report(b, "2026-11", "2026-11-30")
	wantLine := "  incl. USD 383.15 converted (2 item(s))"
	if !strings.Contains(rep, wantLine) {
		t.Errorf("Report missing converted line %q:\n%s", wantLine, rep)
	}
}
