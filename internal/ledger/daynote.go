package ledger

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// DayNote is one YYYY-MM-DD.md read by ParseDayNote.
type DayNote struct {
	Date    string   // from the file name
	Entries []Entry  // KindDay, Date/Month set, Path/Line of the note; empty when Issues is not empty
	Issues  []Issue  // why lw cannot read it with certainty
	Images  []string // embed targets as written, in order, no duplicates
}

var (
	wikiEmbedRegex = regexp.MustCompile(`!\[\[([^\[\]\|]+)(?:\|[^\[\]]*)?\]\]`)
	mdEmbedRegex   = regexp.MustCompile(`!\[[^\]]*\]\(([^)]+)\)`)
)

type embedMatch struct {
	start  int
	end    int
	target string
}

func extractEmbeds(line string, images *[]string, seenImages map[string]bool) string {
	var matches []embedMatch

	wMatches := wikiEmbedRegex.FindAllStringSubmatchIndex(line, -1)
	for _, m := range wMatches {
		target := strings.TrimSpace(line[m[2]:m[3]])
		matches = append(matches, embedMatch{start: m[0], end: m[1], target: target})
	}

	mMatches := mdEmbedRegex.FindAllStringSubmatchIndex(line, -1)
	for _, m := range mMatches {
		target := strings.TrimSpace(line[m[2]:m[3]])
		matches = append(matches, embedMatch{start: m[0], end: m[1], target: target})
	}

	if len(matches) == 0 {
		return line
	}

	sort.Slice(matches, func(i, j int) bool {
		return matches[i].start < matches[j].start
	})

	var sb strings.Builder
	lastIdx := 0
	for _, m := range matches {
		if m.start < lastIdx {
			continue
		}
		sb.WriteString(line[lastIdx:m.start])
		lastIdx = m.end
		if !seenImages[m.target] {
			seenImages[m.target] = true
			*images = append(*images, m.target)
		}
	}
	sb.WriteString(line[lastIdx:])
	return sb.String()
}

// ParseDayNote reads the contents of a day note file.
func ParseDayNote(path, date string, data []byte) DayNote {
	raw := string(data)
	raw = strings.TrimPrefix(raw, "\ufeff")
	splitLines := strings.Split(raw, "\n")

	lines := make([]string, len(splitLines))
	for i, l := range splitLines {
		lines[i] = normalizeFullWidth(strings.TrimRight(l, " \t\r"))
	}

	// G0 frontmatter
	skipFrontmatterUntil := -1
	if len(lines) > 0 && lines[0] == "---" {
		for k := 1; k < len(lines); k++ {
			if lines[k] == "---" {
				skipFrontmatterUntil = k
				break
			}
		}
	}

	// G1 fence pre-pass (RV-1)
	var fenceLines []int
	for idx, l := range lines {
		lineNum := idx + 1
		if idx <= skipFrontmatterUntil {
			continue
		}
		trimmed := strings.TrimLeft(l, " \t")
		if strings.HasPrefix(trimmed, "```") {
			fenceLines = append(fenceLines, lineNum)
		}
	}

	closedFenceRanges := make(map[int]bool)
	unclosedFenceLine := -1
	numFences := len(fenceLines)
	if numFences%2 != 0 {
		unclosedFenceLine = fenceLines[numFences-1]
		numFences--
	}
	for i := 0; i < numFences; i += 2 {
		for ln := fenceLines[i]; ln <= fenceLines[i+1]; ln++ {
			closedFenceRanges[ln] = true
		}
	}

	var issues []Issue
	if unclosedFenceLine != -1 {
		issues = append(issues, Issue{
			Path: path,
			Line: unclosedFenceLine,
			Msg:  "unclosed code fence",
		})
	}

	var images []string
	seenImages := make(map[string]bool)
	var entries []Entry
	month := ""
	if len(date) >= 7 {
		month = date[:7]
	}

	for idx, line := range lines {
		lineNum := idx + 1

		if idx <= skipFrontmatterUntil {
			continue
		}

		// G1 fence
		if closedFenceRanges[lineNum] {
			continue
		}
		if lineNum == unclosedFenceLine {
			continue
		}

		trimmed := strings.TrimLeft(line, " \t")

		// G2 blank
		if trimmed == "" {
			continue
		}

		// G3 comment
		if strings.HasPrefix(trimmed, ">") ||
			strings.HasPrefix(trimmed, "//") ||
			strings.HasPrefix(trimmed, "<!--") ||
			trimmed == "#" ||
			strings.HasPrefix(trimmed, "# ") ||
			isHRule(line) {
			continue
		}

		// Embed extraction
		lineWithoutEmbeds := extractEmbeds(line, &images, seenImages)
		trimmed = strings.TrimSpace(lineWithoutEmbeds)
		if trimmed == "" {
			continue
		}

		// G4 bullet stripped
		content := trimmed
		if strings.HasPrefix(content, "- ") || strings.HasPrefix(content, "* ") {
			content = strings.TrimLeft(content[2:], " \t")
		}

		// Line that is exactly the note's date, alone
		if content == date {
			continue
		}

		// Line starts with YYYY-MM-DD
		if len(content) >= 10 && dayLineRegex.MatchString(content[:10]) && (len(content) == 10 || !unicode.IsDigit(rune(content[10]))) {
			lineDate := content[:10]
			if lineDate != date {
				issues = append(issues, Issue{
					Path: path,
					Line: lineNum,
					Msg:  fmt.Sprintf("date %s is not this note's date", lineDate),
				})
				continue
			}

			rest := content[10:]
			rest = strings.TrimSpace(rest)
			if strings.HasPrefix(rest, ",") || strings.HasPrefix(rest, ":") {
				rest = strings.TrimSpace(rest[1:])
			}
			if rest == "" {
				issues = append(issues, Issue{
					Path: path,
					Line: lineNum,
					Msg:  "no amount after the date",
				})
				continue
			}

			if !checkBalancedParens(rest) {
				issues = append(issues, Issue{
					Path: path,
					Line: lineNum,
					Msg:  "unbalanced parentheses",
				})
				continue
			}

			pieces := splitPlusOutsideParens(rest)
			for _, p := range pieces {
				commaPieces := splitCommaOutsideParens(p)
				repaired := repairCommaPieces(commaPieces)
				for _, cp := range repaired {
					item, issue := parseDayNotePiece(cp, lineNum, path)
					if issue != nil {
						issues = append(issues, *issue)
					} else {
						origCents := item.Cents
						origCur := item.CurrencyCode
						rateMicros := item.RateMicros
						cur := ""
						var savedOrigCents int64
						if origCur != "" {
							cur = origCur
							savedOrigCents = origCents
						}
						entries = append(entries, Entry{
							Date:         date,
							Month:        month,
							Cents:        origCents,
							Currency:     cur,
							Category:     item.Tag,
							Note:         item.Note,
							Kind:         KindDay,
							Path:         path,
							Line:         lineNum,
							OrigCents:    savedOrigCents,
							OrigCurrency: origCur,
							RateMicros:   rateMicros,
						})
					}
				}
			}
			continue
		}

		// Any other line is an ITEM LINE
		if !checkBalancedParens(content) {
			issues = append(issues, Issue{
				Path: path,
				Line: lineNum,
				Msg:  "unbalanced parentheses",
			})
			continue
		}

		pieces := splitPlusOutsideParens(content)
		for _, p := range pieces {
			commaPieces := splitCommaOutsideParens(p)
			repaired := repairCommaPieces(commaPieces)
			for _, cp := range repaired {
				item, issue := parseDayNotePiece(cp, lineNum, path)
				if issue != nil {
					issues = append(issues, *issue)
				} else {
					origCents := item.Cents
					origCur := item.CurrencyCode
					rateMicros := item.RateMicros
					cur := ""
					var savedOrigCents int64
					if origCur != "" {
						cur = origCur
						savedOrigCents = origCents
					}
					entries = append(entries, Entry{
						Date:         date,
						Month:        month,
						Cents:        origCents,
						Currency:     cur,
						Category:     item.Tag,
						Note:         item.Note,
						Kind:         KindDay,
						Path:         path,
						Line:         lineNum,
						OrigCents:    savedOrigCents,
						OrigCurrency: origCur,
						RateMicros:   rateMicros,
					})
				}
			}
		}
	}

	if len(issues) > 0 {
		return DayNote{
			Date:    date,
			Entries: nil,
			Issues:  issues,
			Images:  images,
		}
	}

	return DayNote{
		Date:    date,
		Entries: entries,
		Issues:  nil,
		Images:  images,
	}
}

func parseDayNotePiece(p string, lineNum int, path string) (intermediateDayItem, *Issue) {
	p = strings.TrimSpace(p)
	if p == "" {
		return intermediateDayItem{}, &Issue{
			Path: path,
			Line: lineNum,
			Msg:  "no amount in \"\"",
		}
	}

	amtIndices, _ := amountTokensOutsideParens(p)
	if len(amtIndices) >= 2 {
		return intermediateDayItem{}, &Issue{
			Path: path,
			Line: lineNum,
			Msg:  fmt.Sprintf("two numbers in %q (write 23 + 45, or put the note in parentheses)", p),
		}
	}
	if len(amtIndices) == 0 {
		return intermediateDayItem{}, &Issue{
			Path: path,
			Line: lineNum,
			Msg:  fmt.Sprintf("no amount in %q", p),
		}
	}

	// (a) G7 item (amount first)
	m := dayItemRegex.FindStringSubmatch(p)
	if m != nil {
		tail := m[3]
		if tail == "" || strings.HasPrefix(tail, " ") || strings.HasPrefix(tail, "\t") || strings.HasPrefix(tail, "(") || strings.Trim(tail, ",;:. \t") == "" {
			curCode, rateMicros, tag, note, issueMsg := parseItemCurrencyAndTail(m[1]+m[2], tail)
			if issueMsg != "" {
				return intermediateDayItem{}, &Issue{
					Path: path,
					Line: lineNum,
					Msg:  issueMsg,
				}
			}

			centsVal, err := parseLooseAmount(m[2])
			if err != nil {
				return intermediateDayItem{}, &Issue{
					Path: path,
					Line: lineNum,
					Msg:  fmt.Sprintf("bad amount %q (want e.g. 44, 49.5 (note), 45 (kfc) #food)", p),
				}
			}

			if m[1] == "-" {
				// money in -> positive cents
			} else {
				// spending -> negative cents
				centsVal = -centsVal
			}

			return intermediateDayItem{
				Cents:        centsVal,
				Tag:          tag,
				Note:         note,
				CurrencyCode: curCode,
				RateMicros:   rateMicros,
			}, nil
		}
	}

	// (b) NOTE FIRST
	rawTokens := strings.Fields(p)
	var nonTags []string
	var firstTag string
	for _, tok := range rawTokens {
		if strings.HasPrefix(tok, "#") && len(tok) > 1 && isValidTagWord(tok[1:]) {
			if firstTag == "" {
				firstTag = strings.ToLower(tok[1:])
			}
		} else {
			nonTags = append(nonTags, tok)
		}
	}

	amtIdx := -1
	for i, tok := range nonTags {
		cleanTok := strings.TrimRight(tok, ",;:. \t")
		tokM := dayItemRegex.FindStringSubmatch(cleanTok)
		if tokM != nil && tokM[3] == "" {
			amtIdx = i
			break
		}
	}

	if amtIdx == -1 {
		return intermediateDayItem{}, &Issue{
			Path: path,
			Line: lineNum,
			Msg:  fmt.Sprintf("no amount in %q", p),
		}
	}

	amtTok := nonTags[amtIdx]
	cleanAmtTok := strings.TrimRight(amtTok, ",;:. \t")
	tokM := dayItemRegex.FindStringSubmatch(cleanAmtTok)
	centsVal, err := parseLooseAmount(tokM[2])
	if err != nil {
		return intermediateDayItem{}, &Issue{
			Path: path,
			Line: lineNum,
			Msg:  fmt.Sprintf("bad amount %q (want e.g. 44, 49.5 (note), 45 (kfc) #food)", p),
		}
	}
	if tokM[1] == "-" {
		// money in -> positive cents
	} else {
		// spending -> negative cents
		centsVal = -centsVal
	}

	rawAmt := tokM[1] + tokM[2]
	var curCode string
	curTokIdx := -1
	if amtIdx+1 < len(nonTags) {
		nextTok := nonTags[amtIdx+1]
		cleanNext := strings.Trim(nextTok, ",;:. \t")
		lowerNext := strings.ToLower(cleanNext)
		if guardedCurrencies[lowerNext] {
			if !isAllUpperAlpha3(cleanNext) {
				return intermediateDayItem{}, &Issue{
					Path: path,
					Line: lineNum,
					Msg:  fmt.Sprintf("write the currency in capitals: \"%s %s\" (or put the word in parentheses)", rawAmt, strings.ToUpper(cleanNext)),
				}
			}
			curCode = cleanNext
			curTokIdx = amtIdx + 1
		} else if isAllUpperAlpha3(cleanNext) {
			curCode = cleanNext
			curTokIdx = amtIdx + 1
		}
	}

	var noteWords []string
	for i, tok := range nonTags {
		if i != amtIdx && i != curTokIdx {
			noteWords = append(noteWords, tok)
		}
	}
	note := strings.Join(noteWords, " ")
	note = strings.TrimSpace(note)
	note = strings.TrimRight(note, ",;:\t ")
	if strings.HasPrefix(note, "(") && strings.HasSuffix(note, ")") {
		note = strings.TrimSpace(note[1 : len(note)-1])
		note = strings.TrimRight(note, ",;:\t ")
	}

	return intermediateDayItem{
		Cents:        centsVal,
		Tag:          firstTag,
		Note:         note,
		CurrencyCode: curCode,
		RateMicros:   0,
	}, nil
}

// CentralLine renders the line collect appends: "2026-11-10, 44 (jollibee) + 12.50 (bus) [[2026-11-10]]".
func CentralLine(date string, entries []Entry) string {
	if len(entries) == 0 {
		return fmt.Sprintf("%s [[%s]]", date, date)
	}

	var items []string
	for _, e := range entries {
		var s strings.Builder
		cents := e.Cents
		if e.OrigCurrency != "" {
			cents = e.OrigCents
		}
		if cents > 0 {
			s.WriteString("-")
		} else {
			cents = -cents
		}
		formatted := FormatCents(cents)
		formatted = strings.TrimSuffix(formatted, ".00")
		s.WriteString(formatted)

		if e.OrigCurrency != "" {
			s.WriteString(" ")
			s.WriteString(e.OrigCurrency)
			if e.RateMicros > 0 {
				s.WriteString(" @")
				s.WriteString(FormatRateMicros(e.RateMicros))
			}
		}

		if e.Note != "" {
			s.WriteString(" (")
			s.WriteString(e.Note)
			s.WriteString(")")
		}
		if e.Category != "" {
			s.WriteString(" #")
			s.WriteString(e.Category)
		}
		items = append(items, s.String())
	}

	return fmt.Sprintf("%s, %s [[%s]]", date, strings.Join(items, " + "), date)
}
