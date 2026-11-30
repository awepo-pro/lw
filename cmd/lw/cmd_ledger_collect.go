package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/awepo-pro/lw/internal/ledger"
	"github.com/awepo-pro/lw/internal/vault"
)

var dayNoteFileNameRegex = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}\.md$`)

var collectStepHook func(step string) error

type candidateNote struct {
	path string
	name string
	date string
}

var (
	dayLineRegex    = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}`)
	sourceLinkRegex = regexp.MustCompile(`\s+\[\[([^\[\]]+)\]\]$`)
	rateTokenRegex  = regexp.MustCompile(`\s+@[0-9]+(?:\.[0-9]+)?`)
)

func insertDayLineInOrder(bkData []byte, dateStr string, centralLine string) []byte {
	if len(bkData) == 0 {
		return []byte(centralLine + "\n")
	}

	content := string(bkData)
	hasTrailingNL := strings.HasSuffix(content, "\n")
	rawLines := strings.Split(content, "\n")
	if hasTrailingNL && len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}

	lastLeIdx := -1
	firstDatedIdx := -1
	for i, line := range rawLines {
		if len(line) >= 10 && dayLineRegex.MatchString(line[:10]) && isValidDate(line[:10]) {
			if len(line) == 10 || !unicode.IsDigit(rune(line[10])) {
				if firstDatedIdx == -1 {
					firstDatedIdx = i
				}
				if line[:10] <= dateStr {
					lastLeIdx = i
				}
			}
		}
	}

	var newLines []string
	if lastLeIdx != -1 {
		// Insert immediately after lastLeIdx
		newLines = append(newLines, rawLines[:lastLeIdx+1]...)
		newLines = append(newLines, centralLine)
		newLines = append(newLines, rawLines[lastLeIdx+1:]...)
	} else if firstDatedIdx != -1 {
		// Insert immediately before firstDatedIdx
		newLines = append(newLines, rawLines[:firstDatedIdx]...)
		newLines = append(newLines, centralLine)
		newLines = append(newLines, rawLines[firstDatedIdx:]...)
	} else {
		// Append at the end
		newLines = append(newLines, rawLines...)
		newLines = append(newLines, centralLine)
	}

	return []byte(strings.Join(newLines, "\n") + "\n")
}

func isValidDate(s string) bool {
	_, err := time.Parse("2006-01-02", s)
	return err == nil
}

func findCandidates(root string) ([]candidateNote, error) {
	var candidates []candidateNote

	// 1. Vault root
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if e.Type().IsRegular() && dayNoteFileNameRegex.MatchString(e.Name()) {
			dateStr := strings.TrimSuffix(e.Name(), ".md")
			if isValidDate(dateStr) {
				candidates = append(candidates, candidateNote{
					path: filepath.Join(root, e.Name()),
					name: e.Name(),
					date: dateStr,
				})
			}
		}
	}

	// 2. Direct children of ledger/
	ledgerDir := filepath.Join(root, vault.LedgerDir)
	lEntries, err := os.ReadDir(ledgerDir)
	if err == nil {
		for _, e := range lEntries {
			if e.Type().IsRegular() && dayNoteFileNameRegex.MatchString(e.Name()) {
				dateStr := strings.TrimSuffix(e.Name(), ".md")
				if isValidDate(dateStr) {
					candidates = append(candidates, candidateNote{
						path: filepath.Join(ledgerDir, e.Name()),
						name: e.Name(),
						date: dateStr,
					})
				}
			}
		}
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].date != candidates[j].date {
			return candidates[i].date < candidates[j].date
		}
		return candidates[i].path < candidates[j].path
	})

	return candidates, nil
}

func collectDayNotes(w io.Writer, root string, today string, includeToday bool, dryRun bool) error {
	candidates, err := findCandidates(root)
	if err != nil {
		return err
	}

	var collectedCount, amendedCount, waitingCount, totalReceipts int

	for _, cand := range candidates {
		if cand.date > today {
			fmt.Fprintf(w, "skipped %s: future date\n", cand.name)
			continue
		}
		if cand.date == today && !includeToday {
			fmt.Fprintf(w, "skipped %s: today (use --include-today)\n", cand.name)
			continue
		}

		data, err := os.ReadFile(cand.path)
		if err != nil {
			return err
		}
		relPath, _ := filepath.Rel(root, cand.path)
		parsed := ledger.ParseDayNote(relPath, cand.date, data)

		// 1. Empty after G0-G3 and with no image
		if len(parsed.Entries) == 0 && len(parsed.Issues) == 0 && len(parsed.Images) == 0 {
			fmt.Fprintf(w, "skipped %s: empty\n", cand.name)
			continue
		}

		// 2. Not readable
		if len(parsed.Issues) > 0 {
			for _, iss := range parsed.Issues {
				if iss.Line > 0 {
					fmt.Fprintf(w, "waiting %s: line %d: %s\n", cand.name, iss.Line, iss.Msg)
				} else {
					fmt.Fprintf(w, "waiting %s: %s\n", cand.name, iss.Msg)
				}
			}
			waitingCount++
			continue
		}
		if len(parsed.Entries) == 0 && len(parsed.Images) > 0 {
			fmt.Fprintf(w, "waiting %s: only a receipt image\n", cand.name)
			waitingCount++
			continue
		}

		// 3. Readable
		c, a, wt, r, err := processReadableCandidate(w, root, cand, parsed.Entries, parsed.Images, dryRun, false)
		if err != nil {
			return err
		}
		collectedCount += c
		amendedCount += a
		waitingCount += wt
		totalReceipts += r
	}

	collectWord := "collected"
	if dryRun {
		collectWord = "would collect"
	}
	if amendedCount == 0 {
		fmt.Fprintf(w, "%s %d day note(s), %d waiting\n", collectWord, collectedCount, waitingCount)
	} else {
		fmt.Fprintf(w, "%s %d day note(s) (%d amended), %d waiting\n", collectWord, collectedCount, amendedCount, waitingCount)
	}
	if totalReceipts > 0 && !dryRun {
		fmt.Fprintln(w, "run lw ledger import to store the receipts so lw sync carries them")
	}

	return nil
}

func cmdLedgerCollect(args []string) error {
	fl := flag.NewFlagSet("ledger collect", flag.ContinueOnError)
	fl.SetOutput(os.Stderr)
	vaultPath := fl.String("vault", "", "vault root (default: nearest ancestor directory containing SCHEMA.md)")
	dryRun := fl.Bool("dry-run", false, "report what would be collected without modifying files")
	includeToday := fl.Bool("include-today", false, "collect today's note as well")
	todayFlag := fl.String("today", "", "today's date (YYYY-MM-DD)")
	dayFlag := fl.String("day", "", "collect only candidate for specified day")
	lineFlag := fl.String("line", "", "override line items for specified day")

	positional, err := parseStorageFlags(fl, args)
	if err != nil {
		return &exitError{code: 2}
	}
	if len(positional) > 0 {
		fmt.Fprintf(os.Stderr, "lw ledger collect: unexpected argument %q\n", positional[0])
		ledgerUsage(os.Stderr)
		return &exitError{code: 2}
	}

	today := time.Now().Format("2006-01-02")
	if *todayFlag != "" {
		if !isValidDate(*todayFlag) {
			fmt.Fprintf(os.Stderr, "lw ledger collect: invalid today %q (want YYYY-MM-DD)\n", *todayFlag)
			ledgerUsage(os.Stderr)
			return &exitError{code: 2}
		}
		today = *todayFlag
	}

	root, err := storageVaultRoot(*vaultPath)
	if err != nil {
		return err
	}
	attachLoggingAt(root)

	candidates, err := findCandidates(root)
	if err != nil {
		return err
	}

	// Mode 2: --day D --line L
	if *dayFlag != "" || *lineFlag != "" {
		if *dayFlag == "" || *lineFlag == "" {
			fmt.Fprintln(os.Stderr, "lw ledger collect: --day and --line must be used together")
			ledgerUsage(os.Stderr)
			return &exitError{code: 2}
		}
		if strings.ContainsAny(*lineFlag, "\n\r") || strings.Contains(*lineFlag, "[[") {
			fmt.Fprintln(os.Stderr, "lw ledger collect: --line must not contain newlines or [[ links")
			return &exitError{code: 2}
		}
		if !isValidDate(*dayFlag) {
			fmt.Fprintf(os.Stderr, "lw ledger collect: invalid day %q (want YYYY-MM-DD)\n", *dayFlag)
			return &exitError{code: 2}
		}

		var targetCand *candidateNote
		for i := range candidates {
			if candidates[i].date == *dayFlag {
				targetCand = &candidates[i]
				break
			}
		}
		if targetCand == nil {
			fmt.Fprintf(os.Stderr, "lw ledger collect: candidate not found for day %s\n", *dayFlag)
			return &exitError{code: 2}
		}

		// L is parsed as the items of a G7 day line (amount-first items only)
		lineSynth := fmt.Sprintf("%s, %s", *dayFlag, *lineFlag)
		bkPath := filepath.Join(root, ledger.LooseFile)
		bkData, _ := os.ReadFile(bkPath)
		dirs := ledger.ParseDirectives(bkData)

		var synthBuf strings.Builder
		if dirs.Currency != "" {
			synthBuf.WriteString("currency = ")
			synthBuf.WriteString(dirs.Currency)
			synthBuf.WriteString("\n")
		}
		for c, r := range dirs.Rates {
			synthBuf.WriteString(fmt.Sprintf("%s = %s\n", c, ledger.FormatRateMicros(r)))
		}
		synthBuf.WriteString(lineSynth)
		synthBuf.WriteString("\n")

		entries, issues, _, _ := ledger.ParseLoose(ledger.LooseFile, []byte(synthBuf.String()))
		if len(issues) > 0 || len(entries) == 0 {
			if len(issues) > 0 {
				fmt.Fprintf(os.Stderr, "lw ledger collect: %s\n", issues[0].Msg)
			} else {
				fmt.Fprintln(os.Stderr, "lw ledger collect: invalid line items")
			}
			return &exitError{code: 2}
		}

		// Read candidate note for its images
		candData, err := os.ReadFile(targetCand.path)
		if err != nil {
			return err
		}
		relPath, _ := filepath.Rel(root, targetCand.path)
		parsedNote := ledger.ParseDayNote(relPath, targetCand.date, candData)

		collected, amended, waiting, receipts, err := processReadableCandidate(os.Stdout, root, *targetCand, entries, parsedNote.Images, *dryRun, true)
		if err != nil {
			return err
		}

		collectWord := "collected"
		if *dryRun {
			collectWord = "would collect"
		}
		if amended > 0 {
			fmt.Printf("%s %d day note(s) (%d amended), %d waiting\n", collectWord, collected, amended, waiting)
		} else {
			fmt.Printf("%s %d day note(s), %d waiting\n", collectWord, collected, waiting)
		}
		if receipts > 0 && !*dryRun {
			fmt.Println("run lw ledger import to store the receipts so lw sync carries them")
		}
		return nil
	}

	// Mode 1: batch collect
	return collectDayNotes(os.Stdout, root, today, *includeToday, *dryRun)
}

func findSymlinkElement(root string, relPath string) (string, bool) {
	relPath = filepath.ToSlash(relPath)
	parts := strings.Split(relPath, "/")
	cur := ""
	for i, part := range parts {
		if cur == "" {
			cur = part
		} else {
			cur = cur + "/" + part
		}
		full := filepath.Join(root, filepath.FromSlash(cur))
		fi, err := os.Lstat(full)
		if err == nil && (fi.Mode()&os.ModeSymlink != 0) {
			elem := cur
			if i < len(parts)-1 {
				elem += "/"
			} else {
				if targetFi, err := os.Stat(full); err == nil && targetFi.IsDir() {
					elem += "/"
				}
			}
			return elem, true
		}
	}
	return "", false
}

func writeBookkeepingFile(root string, bkPath string, newBk []byte) error {
	bkPerm := os.FileMode(0o644)
	if st, err := os.Stat(bkPath); err == nil {
		bkPerm = st.Mode().Perm()
	}

	tmpDir := filepath.Join(root, ".llmwiki", "tmp")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(tmpDir, "bk-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmpFile.Name()
	if err := tmpFile.Chmod(bkPerm); err != nil {
		tmpFile.Close()
		os.Remove(tmpName)
		return err
	}
	if _, err := tmpFile.Write(newBk); err != nil {
		tmpFile.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmpFile.Sync(); err != nil {
		tmpFile.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmpFile.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, bkPath); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

func moveCandidateImages(w io.Writer, root string, cand candidateNote, images []string, dryRun bool) (int, error) {
	receiptsMoved := 0
	cleanRoot := filepath.Clean(root)

	for _, target := range images {
		baseName := filepath.Base(target)
		candsToTry := []string{
			filepath.Join(filepath.Dir(cand.path), target),
			filepath.Join(root, baseName),
			filepath.Join(root, vault.LedgerDir, baseName),
		}

		var resolvedSrc string
		for _, tryPath := range candsToTry {
			cleanTry := filepath.Clean(tryPath)
			if cleanTry != cleanRoot && !strings.HasPrefix(cleanTry, cleanRoot+string(filepath.Separator)) {
				continue
			}
			lfi, err := os.Lstat(cleanTry)
			if err != nil || lfi.Mode()&os.ModeSymlink != 0 || !lfi.Mode().IsRegular() {
				continue
			}
			relToRoot, err := filepath.Rel(root, cleanTry)
			if err != nil || strings.HasPrefix(filepath.ToSlash(relToRoot), "ledger/receipts/") {
				continue
			}
			resolvedSrc = cleanTry
			break
		}

		destRel := fmt.Sprintf("ledger/receipts/%s/%s/%s", cand.date[:4], cand.date[5:7], baseName)
		destPath := filepath.Join(root, destRel)

		if resolvedSrc == "" {
			if _, serr := os.Stat(destPath); serr == nil {
				receiptsMoved++
				continue
			}
			fmt.Fprintf(w, "no file for image %s\n", target)
			continue
		}

		srcBytes, err := os.ReadFile(resolvedSrc)
		if err != nil {
			return 0, err
		}

		destBytes, destErr := os.ReadFile(destPath)
		if destErr == nil {
			if string(srcBytes) == string(destBytes) {
				if !dryRun {
					os.Remove(resolvedSrc)
				}
				receiptsMoved++
			} else {
				relSrc, _ := filepath.Rel(root, resolvedSrc)
				fmt.Fprintf(w, "kept %s: a different %s is already in ledger/receipts/%s/%s/\n",
					filepath.ToSlash(relSrc), baseName, cand.date[:4], cand.date[5:7])
			}
		} else {
			if !dryRun {
				if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
					return 0, err
				}
				if err := os.Rename(resolvedSrc, destPath); err != nil {
					if err := os.WriteFile(destPath, srcBytes, 0o644); err != nil {
						return 0, err
					}
					os.Remove(resolvedSrc)
				}
			}
			receiptsMoved++
		}
	}
	return receiptsMoved, nil
}

func processReadableCandidate(w io.Writer, root string, cand candidateNote, entries []ledger.Entry, images []string, dryRun bool, isLineOverride bool) (collected int, amended int, waiting int, receipts int, err error) {
	// 3a0. Check for symlinks in archive path and receipt paths under vault
	archRel := fmt.Sprintf("ledger/%s/%s/%s.md", cand.date[:4], cand.date[5:7], cand.date)
	if symlinkElem, found := findSymlinkElement(root, archRel); found {
		fmt.Fprintf(w, "waiting %s: %s holds a symlink\n", cand.name, symlinkElem)
		return 0, 0, 1, 0, nil
	}

	cleanRoot := filepath.Clean(root)
	for _, target := range images {
		baseName := filepath.Base(target)
		candsToTry := []string{
			filepath.Join(filepath.Dir(cand.path), target),
			filepath.Join(root, baseName),
			filepath.Join(root, vault.LedgerDir, baseName),
		}
		var resolvedSrc string
		for _, tryPath := range candsToTry {
			cleanTry := filepath.Clean(tryPath)
			if cleanTry != cleanRoot && !strings.HasPrefix(cleanTry, cleanRoot+string(filepath.Separator)) {
				continue
			}
			lfi, err := os.Lstat(cleanTry)
			if err != nil || lfi.Mode()&os.ModeSymlink != 0 || !lfi.Mode().IsRegular() {
				continue
			}
			relToRoot, err := filepath.Rel(root, cleanTry)
			if err != nil || strings.HasPrefix(filepath.ToSlash(relToRoot), "ledger/receipts/") {
				continue
			}
			resolvedSrc = cleanTry
			break
		}
		if resolvedSrc != "" {
			destRel := fmt.Sprintf("ledger/receipts/%s/%s/%s", cand.date[:4], cand.date[5:7], baseName)
			if symlinkElem, found := findSymlinkElement(root, destRel); found {
				fmt.Fprintf(w, "waiting %s: %s holds a symlink\n", cand.name, symlinkElem)
				return 0, 0, 1, 0, nil
			}
		}
	}

	candData, err := os.ReadFile(cand.path)
	if err != nil {
		return 0, 0, 0, 0, err
	}

	// 3a. Archive path check
	archPath := filepath.Join(root, archRel)

	archData, archErr := os.ReadFile(archPath)
	archExists := (archErr == nil)
	if archExists && string(archData) != string(candData) {
		// AMEND WORKFLOW (086 A)
		// 1. Find bookkeeping.md day lines whose Source is D. Not exactly one -> waiting
		bkPath := filepath.Join(root, ledger.LooseFile)
		bkData, _ := os.ReadFile(bkPath)
		rawLines := strings.Split(string(bkData), "\n")
		hasTrailingNL := strings.HasSuffix(string(bkData), "\n")
		if hasTrailingNL && len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" {
			rawLines = rawLines[:len(rawLines)-1]
		}

		var matchingLineIndices []int
		for i, l := range rawLines {
			trimmed := strings.TrimRight(l, " \t\r")
			if len(trimmed) >= 10 && dayLineRegex.MatchString(trimmed[:10]) {
				m := sourceLinkRegex.FindStringSubmatch(trimmed)
				if m != nil && m[1] == cand.date {
					matchingLineIndices = append(matchingLineIndices, i)
				}
			}
		}

		if len(matchingLineIndices) != 1 {
			fmt.Fprintf(w, "waiting %s.md: bookkeeping.md has %d lines for %s; fix them by hand\n", cand.date, len(matchingLineIndices), cand.date)
			return 0, 0, 1, 0, nil
		}

		// 2. Hand-edit guard
		oldParsed := ledger.ParseDayNote(archRel, cand.date, archData)
		if len(oldParsed.Issues) > 0 {
			fmt.Fprintf(w, "waiting %s.md: archive: %s\n", cand.date, oldParsed.Issues[0].Msg)
			return 0, 0, 1, 0, nil
		}

		oldEntries := oldParsed.Entries
		X := ledger.CentralLine(cand.date, oldEntries)
		XClean := strings.TrimSpace(rateTokenRegex.ReplaceAllString(X, ""))
		oldLineIdx := matchingLineIndices[0]
		L := strings.TrimRight(rawLines[oldLineIdx], " \t\r")
		LClean := strings.TrimSpace(rateTokenRegex.ReplaceAllString(L, ""))
		if LClean != XClean {
			fmt.Fprintf(w, "waiting %s.md: the %s line in bookkeeping.md was edited by hand; change it there, or delete it and collect again\n", cand.date, cand.date)
			return 0, 0, 1, 0, nil
		}

		// 3. Merge
		getAmtCur := func(e ledger.Entry) (int64, string) {
			amt := e.OrigCents
			if amt == 0 {
				amt = e.Cents
			}
			cur := e.OrigCurrency
			if cur == "" {
				cur = e.Currency
			}
			return amt, cur
		}

		var merged []ledger.Entry
		var mergedNoteBytes []byte
		var fromO []bool

		if isLineOverride {
			merged = make([]ledger.Entry, len(entries))
			copy(merged, entries)
			mergedNoteBytes = candData
		} else {
			isSuperset := false
			if len(entries) >= len(oldEntries) {
				isSuperset = true
				for i := 0; i < len(oldEntries); i++ {
					a1, c1 := getAmtCur(entries[i])
					a2, c2 := getAmtCur(oldEntries[i])
					if a1 != a2 || c1 != c2 {
						isSuperset = false
						break
					}
				}
			}

			if isSuperset {
				merged = make([]ledger.Entry, len(entries))
				copy(merged, entries)
				mergedNoteBytes = candData
				fromO = make([]bool, len(merged))
				for i := 0; i < len(oldEntries); i++ {
					fromO[i] = true
				}
			} else {
				merged = append(merged, oldEntries...)
				merged = append(merged, entries...)
				mergedNoteBytes = append([]byte{}, archData...)
				if !strings.HasSuffix(string(mergedNoteBytes), "\n") {
					mergedNoteBytes = append(mergedNoteBytes, '\n')
				}
				mergedNoteBytes = append(mergedNoteBytes, candData...)
				fromO = make([]bool, len(merged))
				for i := 0; i < len(oldEntries); i++ {
					fromO[i] = true
				}
			}
		}

		// 4. Rates
		dirs := ledger.ParseDirectives(bkData)
		pinnedRates := ledger.ExtractLineRates(L, dirs.Currency)

		pinnedIdx := 0
		for i := range merged {
			cur := merged[i].OrigCurrency
			if cur == "" {
				cur = merged[i].Currency
			}
			if cur != "" && cur != dirs.Currency {
				if fromO != nil && i < len(fromO) && fromO[i] && pinnedIdx < len(pinnedRates) && pinnedRates[pinnedIdx] > 0 {
					merged[i].OrigCurrency = cur
					merged[i].RateMicros = pinnedRates[pinnedIdx]
					pinnedIdx++
				} else {
					if fromO != nil && i < len(fromO) && fromO[i] {
						pinnedIdx++
					}
					rate := merged[i].RateMicros
					if rate == 0 {
						if r, ok := dirs.Rates[cur]; ok {
							rate = r
						} else {
							fmt.Fprintf(w, "waiting %s: no rate for %s (add \"%s = <rate>\" to bookkeeping.md)\n", cand.name, cur, cur)
							return 0, 0, 1, 0, nil
						}
					}
					merged[i].OrigCurrency = cur
					merged[i].RateMicros = rate
				}
				if merged[i].OrigCents == 0 {
					merged[i].OrigCents = merged[i].Cents
				}
			} else if cur == dirs.Currency {
				merged[i].Currency = dirs.Currency
				merged[i].OrigCurrency = ""
				merged[i].OrigCents = 0
				merged[i].RateMicros = 0
			}
		}

		centralLine := ledger.CentralLine(cand.date, merged)

		// 5. Write
		if !dryRun {
			rawLines[oldLineIdx] = centralLine
			newBk := []byte(strings.Join(rawLines, "\n") + "\n")
			if err := writeBookkeepingFile(root, bkPath, newBk); err != nil {
				return 0, 0, 0, 0, err
			}
			if err := os.WriteFile(archPath, mergedNoteBytes, 0o644); err != nil {
				return 0, 0, 0, 0, err
			}
			receiptsMoved, err := moveCandidateImages(w, root, cand, images, false)
			if err != nil {
				return 0, 0, 0, 0, err
			}
			if err := os.Remove(cand.path); err != nil && !os.IsNotExist(err) {
				return 0, 0, 0, 0, err
			}

			itemsStr := centralLine
			itemsStr = strings.TrimPrefix(itemsStr, cand.date+", ")
			linkIdx := strings.LastIndex(itemsStr, " [[")
			if linkIdx != -1 {
				itemsStr = itemsStr[:linkIdx]
			}
			receiptText := ""
			if receiptsMoved > 0 {
				receiptText = fmt.Sprintf(" (%d receipt(s))", receiptsMoved)
			}
			fmt.Fprintf(w, "amended %s: %s -> ledger/%s/%s/%s.md%s\n",
				cand.date, itemsStr, cand.date[:4], cand.date[5:7], cand.date, receiptText)
			return 1, 1, 0, receiptsMoved, nil
		}

		receiptsMoved, err := moveCandidateImages(w, root, cand, images, true)
		if err != nil {
			return 0, 0, 0, 0, err
		}
		itemsStr := centralLine
		itemsStr = strings.TrimPrefix(itemsStr, cand.date+", ")
		linkIdx := strings.LastIndex(itemsStr, " [[")
		if linkIdx != -1 {
			itemsStr = itemsStr[:linkIdx]
		}
		receiptText := ""
		if receiptsMoved > 0 {
			receiptText = fmt.Sprintf(" (%d receipt(s))", receiptsMoved)
		}
		fmt.Fprintf(w, "would amend %s: %s -> ledger/%s/%s/%s.md%s\n",
			cand.date, itemsStr, cand.date[:4], cand.date[5:7], cand.date, receiptText)
		return 1, 1, 0, receiptsMoved, nil
	}

	if collectStepHook != nil {
		if err := collectStepHook("archive-check"); err != nil {
			return 0, 0, 0, 0, err
		}
	}

	// 3b. Foreign currency rate resolution & bookkeeping.md append check
	bkPath := filepath.Join(root, ledger.LooseFile)
	var bkData []byte
	var bkHasSource bool

	if existingBk, err := os.ReadFile(bkPath); err == nil {
		bkData = existingBk
		bkEntries, _, _, _ := ledger.ParseLoose(ledger.LooseFile, existingBk)
		for _, e := range bkEntries {
			if e.Kind == ledger.KindDay && e.Source == cand.date {
				bkHasSource = true
				break
			}
		}
	}

	dirs := ledger.ParseDirectives(bkData)
	for i := range entries {
		cur := entries[i].OrigCurrency
		if cur == "" {
			cur = entries[i].Currency
		}
		if cur != "" {
			if cur == dirs.Currency {
				entries[i].Currency = dirs.Currency
				entries[i].OrigCurrency = ""
				entries[i].OrigCents = 0
				entries[i].RateMicros = 0
			} else {
				if dirs.Currency == "" {
					fmt.Fprintf(w, "waiting %s: a currency code needs \"currency = XXX\" at the top of bookkeeping.md\n", cand.name)
					return 0, 0, 1, 0, nil
				}
				rate := entries[i].RateMicros
				if rate == 0 {
					if r, ok := dirs.Rates[cur]; ok {
						rate = r
					} else {
						fmt.Fprintf(w, "waiting %s: no rate for %s (add \"%s = <rate>\" to bookkeeping.md)\n", cand.name, cur, cur)
						return 0, 0, 1, 0, nil
					}
				}
				entries[i].Currency = dirs.Currency
				entries[i].OrigCurrency = cur
				entries[i].RateMicros = rate
				if entries[i].OrigCents == 0 {
					entries[i].OrigCents = entries[i].Cents
				}
			}
		}
	}

	centralLine := ledger.CentralLine(cand.date, entries)

	if !bkHasSource {
		newBk := insertDayLineInOrder(bkData, cand.date, centralLine)

		if !dryRun {
			if err := writeBookkeepingFile(root, bkPath, newBk); err != nil {
				return 0, 0, 0, 0, err
			}
		}
	}
	if collectStepHook != nil {
		if err := collectStepHook("append-line"); err != nil {
			return 0, 0, 0, 0, err
		}
	}

	// 3c. Move receipt images (R3: moves receipt images BEFORE it moves the note)
	receiptsMoved, err := moveCandidateImages(w, root, cand, images, dryRun)
	if err != nil {
		return 0, 0, 0, 0, err
	}
	if collectStepHook != nil {
		if err := collectStepHook("move-images"); err != nil {
			return 0, 0, 0, 0, err
		}
	}

	// 3d. Move note to archive path
	if !dryRun {
		if archExists {
			// Identical copy already in archive: remove source
			if err := os.Remove(cand.path); err != nil && !os.IsNotExist(err) {
				return 0, 0, 0, 0, err
			}
		} else {
			if err := os.MkdirAll(filepath.Dir(archPath), 0o755); err != nil {
				return 0, 0, 0, 0, err
			}
			if err := os.Rename(cand.path, archPath); err != nil {
				// If rename fails, copy and remove
				if err := os.WriteFile(archPath, candData, 0o644); err != nil {
					return 0, 0, 0, 0, err
				}
				os.Remove(cand.path)
			}
		}
	}
	if collectStepHook != nil {
		if err := collectStepHook("move-note"); err != nil {
			return 0, 0, 0, 0, err
		}
	}

	// 3e. Print collected line
	prefix := "collected"
	if dryRun {
		prefix = "would collect"
	}
	// Strip leading "<date>, " and trailing " [[<date>]]" from centralLine
	itemsStr := centralLine
	itemsStr = strings.TrimPrefix(itemsStr, cand.date+", ")
	linkIdx := strings.LastIndex(itemsStr, " [[")
	if linkIdx != -1 {
		itemsStr = itemsStr[:linkIdx]
	}

	receiptText := ""
	if receiptsMoved > 0 {
		receiptText = fmt.Sprintf(" (%d receipt(s))", receiptsMoved)
	}

	fmt.Fprintf(w, "%s %s: %s -> ledger/%s/%s/%s.md%s\n",
		prefix, cand.date, itemsStr, cand.date[:4], cand.date[5:7], cand.date, receiptText)

	return 1, 0, 0, receiptsMoved, nil
}
