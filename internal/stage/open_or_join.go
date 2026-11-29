// open_or_join.go implements workflow 019 T1: Engine.OpenOrJoin, the
// open-or-join entry point `lw ingest`, `lw lint --fix` and the stage.open
// agent tool share. Where OpenChangeset refuses when changesets/open/ is
// non-empty (the strict verb, still pinned by TestOneOpenChangeset — `lw
// revert` and `stage import` keep it), OpenOrJoin JOINS the open changeset:
// the TUI ask turn has worked that way since 009 (internal/ui/ask
// resolveTurnChangeset), and 019 makes joining the rule for every staging
// verb, so parallel work streams into one reviewable changeset instead of
// bricking on "stage: a changeset is already open".
//
// A verb that joined must never destroy the other work in the changeset:
// its failure paths drop only ITS OWN ops (DropOps, 019's scoped rollback;
// the drop graph itself is drop_cascade.go from 030), never Reject.
package stage

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// maxIntentRunes bounds a changeset's Intent after a join appends to it, so
// `lw status` and `lw log` keep rendering a readable one-liner no matter
// how many verbs joined.
const maxIntentRunes = 200

// OpenOrJoin opens a changeset like OpenChangeset when none is open
// (joined == false). When one is open it returns that changeset with
// joined == true, appends " + <intent>" to its Intent (the whole Intent
// bounded to 200 runes; overflow ends in "…"), persists, and journals
// changeset_joined. The author of a joined changeset is unchanged.
//
// Contract (019): the join is the writerOpen pattern (A-803) — writeMu for
// the whole body, a private copy mutated, the cache published only by the
// persist — so a failed join publishes nothing. A journal failure after
// that persist keeps the joined intent in cache and disk alike and still
// reports, the same shape Append's op_proposed failure takes. The Author
// argument names the JOINER: it is the changeset_joined event's actor, and
// the changeset's own Author is left exactly as the original opener set it.
func (e *Engine) OpenOrJoin(intent string, a Author) (cs *Changeset, joined bool, err error) {
	if err := e.lockWriter(); err != nil {
		return nil, false, err
	}
	defer e.writeMu.Unlock()

	openDir := e.changesetOpenDir()
	entries, err := os.ReadDir(openDir)
	if err != nil {
		return nil, false, fmt.Errorf("stage: open changeset: %w", err)
	}
	if len(entries) == 0 {
		c, err := e.openChangesetWriteLocked(intent, a)
		return c, false, err
	}

	c, err := e.writerOpen()
	if err != nil {
		return nil, false, fmt.Errorf("stage: join changeset: %w", err)
	}
	c.Intent = joinIntents(c.Intent, intent)
	if err := e.persistAndPublish(c); err != nil {
		return nil, false, fmt.Errorf("stage: join changeset: %w", err)
	}
	if err := e.appendJournal(Event{
		TS:        e.now().UTC(),
		Kind:      EvChangesetJoined,
		Changeset: c.ID,
		Actor:     a,
		Message:   intent,
	}); err != nil {
		return nil, false, fmt.Errorf("stage: join changeset: %w", err)
	}
	return c.clone(), true, nil
}

// OpenOrJoinAppend opens a new changeset or joins an existing one, and appends
// op atomically under a single write lock.
//
// When no changeset is open: behaves as OpenOrJoin followed by Append(op). If
// the op is refused or anything fails before or during persist, the changeset
// opened by this call is rejected with reason "<intent> failed: <err>" so
// nothing remains open.
//
// When a changeset is open: validates and appends op against a private copy
// whose Intent is joinIntents(old, intent); persists once (intent and op
// together) and journals changeset_joined followed by op_proposed. If the op
// is refused or anything fails before persist, nothing changes: changeset.json
// is byte-identical, no journal event is written, and the cache is unchanged.
//
// Returns the published changeset clone, whether it was joined, and the new
// op ID.
func (e *Engine) OpenOrJoinAppend(intent string, a Author, op Op) (cs *Changeset, joined bool, opID string, err error) {
	if err := e.lockWriter(); err != nil {
		return nil, false, "", err
	}
	var (
		rejectedID   string
		rejectReason string
	)
	defer func() {
		if rejectedID != "" {
			e.fireTerminal(TerminalEvent{
				Kind:      terminalReject,
				Changeset: rejectedID,
				Message:   rejectReason,
			})
		}
	}()
	defer e.writeMu.Unlock()

	openDir := e.changesetOpenDir()
	entries, err := os.ReadDir(openDir)
	if err != nil {
		return nil, false, "", fmt.Errorf("stage: open changeset: %w", err)
	}

	if len(entries) == 0 {
		c, err := e.openChangesetWriteLocked(intent, a)
		if err != nil {
			return nil, false, "", err
		}

		stagedOp, err := e.prepareAndStageOp(c, op)
		if err != nil {
			rejectReason = fmt.Sprintf("%s failed: %v", intent, err)
			if rejID, rejErr := e.rejectWriteLocked(rejectReason); rejErr == nil {
				rejectedID = rejID
			}
			return nil, false, "", err
		}

		if err := e.persistAndPublish(c); err != nil {
			rejectReason = fmt.Sprintf("%s failed: %v", intent, err)
			if rejID, rejErr := e.rejectWriteLocked(rejectReason); rejErr == nil {
				rejectedID = rejID
			}
			return nil, false, "", fmt.Errorf("stage: append: %w", err)
		}

		if err := e.appendJournal(Event{
			TS:        e.now().UTC(),
			Kind:      EvOpProposed,
			Changeset: c.ID,
			Op:        stagedOp.ID,
			Actor:     c.Author,
			Paths:     opTouches(stagedOp),
		}); err != nil {
			return nil, false, "", fmt.Errorf("stage: append: %w", err)
		}

		return c.clone(), false, stagedOp.ID, nil
	}

	c, err := e.writerOpen()
	if err != nil {
		return nil, false, "", fmt.Errorf("stage: join changeset: %w", err)
	}
	c.Intent = joinIntents(c.Intent, intent)

	stagedOp, err := e.prepareAndStageOp(c, op)
	if err != nil {
		return nil, false, "", err
	}

	if err := e.persistAndPublish(c); err != nil {
		return nil, false, "", fmt.Errorf("stage: join changeset: %w", err)
	}

	if err := e.appendJournal(Event{
		TS:        e.now().UTC(),
		Kind:      EvChangesetJoined,
		Changeset: c.ID,
		Actor:     a,
		Message:   intent,
	}); err != nil {
		return nil, false, "", fmt.Errorf("stage: join changeset: %w", err)
	}

	if err := e.appendJournal(Event{
		TS:        e.now().UTC(),
		Kind:      EvOpProposed,
		Changeset: c.ID,
		Op:        stagedOp.ID,
		Actor:     c.Author,
		Paths:     opTouches(stagedOp),
	}); err != nil {
		return nil, false, "", fmt.Errorf("stage: append: %w", err)
	}

	return c.clone(), true, stagedOp.ID, nil
}

// joinIntents appends the joining verb's intent to the open changeset's
// existing one as " + <intent>", the whole result bounded to
// maxIntentRunes runes with a trailing "…" marking the cut — the same
// elision convention the ask pane's intent uses, so `lw log` never shows a
// truncated middle without an indicator.
func joinIntents(existing, join string) string {
	return boundIntent(existing + " + " + join)
}

// boundIntent cuts intent to at most maxIntentRunes runes, the last of them
// "…" when anything was cut — the one bound a join (joinIntents) and a partial
// mark (MarkPartial) share.
func boundIntent(intent string) string {
	r := []rune(intent)
	if len(r) <= maxIntentRunes {
		return intent
	}
	if maxIntentRunes <= 1 {
		return "…"
	}
	return string(r[:maxIntentRunes-1]) + "…"
}

// MarkPartial puts "[<note>] " in front of the open changeset's Intent and
// persists it. It is how a turn that failed AFTER staging says so (061): the
// agent turn died on a provider error with ops already in the changeset,
// `lw ingest` keeps them instead of rolling back, and the mark is what Review,
// `lw status` and `lw log` then show with the intent.
//
// The mark is a PREFIX, and the 200-rune bound (boundIntent) applies to the
// original intent only (061 FIX1, A-061-1). Appended, the mark was the first
// thing a long intent lost — a multi-source or URL ingest is past 130 runes —
// and a later join cuts an intent from its end too; in front, no bound can
// reach it and every surface that shows an intent's start shows it. The whole
// intent may therefore exceed 200 runes by the mark's length.
//
// A mark already in front (an earlier failed turn into the same changeset) is
// REPLACED, not stacked under the new one (061 FIX2 R6): the reviewer needs to
// know the changeset is incomplete, and the latest failure says why.
//
// Contract (061): no journal event — the mark is a rewrite of one field, not a
// new kind of history, so there is no new event kind and no vault-format
// change; a failed persist publishes nothing (the writerOpen pattern OpenOrJoin
// uses). No open changeset is an error, never a changeset conjured from
// nothing.
func (e *Engine) MarkPartial(note string) error {
	if err := e.lockWriter(); err != nil {
		return err
	}
	defer e.writeMu.Unlock()

	c, err := e.writerOpen()
	if err != nil {
		if errors.Is(err, ErrNoChangeset) {
			return errors.New("stage: mark partial: no open changeset")
		}
		return fmt.Errorf("stage: mark partial: %w", err)
	}
	mark := "[" + note + "]"
	base, _ := WithoutPartialMark(c.Intent)
	if base == "" {
		c.Intent = mark
	} else {
		c.Intent = mark + " " + boundIntent(base)
	}
	if err := e.persistAndPublish(c); err != nil {
		return fmt.Errorf("stage: mark partial: %w", err)
	}
	return nil
}

// partialMarkPrefix opens the mark MarkPartial puts in front of an intent: the
// note it is given always starts "partial: " (cmd/lw's partialNote). Matching
// exactly that, not just "[partial", keeps "[partially done] …" and "[partial] …"
// — an intent a person wrote — from being read as a mark and stripped (061 FIX3
// F7).
const partialMarkPrefix = "[partial: "

// WithoutPartialMark splits a partial mark off the front of an intent: rest is
// the intent without it ("[partial: provider 502 after 2 op(s)] ingest a.md"
// gives "ingest a.md"; a mark and nothing else gives ""), marked says there was
// one. An intent that does not START with a closed "[partial: …]" is returned
// whole and unmarked. It is the one definition of "what MarkPartial wrote" that
// MarkPartial itself, the Review commit message, the Changeset panel and the
// shell header share (061 FIX2 R6).
func WithoutPartialMark(intent string) (rest string, marked bool) {
	if !strings.HasPrefix(intent, partialMarkPrefix) {
		return intent, false
	}
	end := strings.Index(intent, "]")
	if end < 0 {
		return intent, false
	}
	return strings.TrimPrefix(intent[end+1:], " "), true
}
