package stage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOpenOrJoinAppend verifies the atomic OpenOrJoinAppend method (BUG B1).
func TestOpenOrJoinAppend(t *testing.T) {
	tests := []struct {
		name string
		run  func(t *testing.T, e *Engine, dir string)
	}{
		{
			name: "one_open_refused_op",
			run: func(t *testing.T, e *Engine, dir string) {
				cs, err := e.OpenChangeset("initial intent", testAuthor)
				if err != nil {
					t.Fatalf("OpenChangeset: %v", err)
				}
				csPath := filepath.Join(dir, ".llmwiki/changesets/open", cs.ID, "changeset.json")
				csBytesBefore, err := os.ReadFile(csPath)
				if err != nil {
					t.Fatalf("read changeset.json: %v", err)
				}
				jBefore, err := e.journal.Query(Filter{})
				if err != nil {
					t.Fatalf("journal query: %v", err)
				}

				csRet, joined, opID, err := e.OpenOrJoinAppend(
					"second intent",
					Author{Kind: "human", Session: "bob"},
					Op{
						Kind:      OpMoveRaw,
						From:      "raw/notes/nope.md",
						To:        "raw/articles/nope.md",
						Rationale: "move non-existent",
					},
				)
				if err == nil {
					t.Fatal("OpenOrJoinAppend with refused op succeeded, want error")
				}
				if csRet != nil {
					t.Errorf("csRet = %+v, want nil", csRet)
				}
				if opID != "" {
					t.Errorf("opID = %q, want empty", opID)
				}
				if joined {
					t.Errorf("joined = %v, want false on error", joined)
				}

				// changeset.json must be byte-identical.
				csBytesAfter, err := os.ReadFile(csPath)
				if err != nil {
					t.Fatalf("read changeset.json after: %v", err)
				}
				if !bytes.Equal(csBytesBefore, csBytesAfter) {
					t.Errorf("changeset.json modified after refused op:\nbefore:\n%s\nafter:\n%s", string(csBytesBefore), string(csBytesAfter))
				}

				// Journal must have no new event.
				jAfter, err := e.journal.Query(Filter{})
				if err != nil {
					t.Fatalf("journal query after: %v", err)
				}
				if len(jAfter) != len(jBefore) {
					t.Errorf("journal count = %d, want unchanged %d", len(jAfter), len(jBefore))
				}

				// Current().Intent unchanged.
				cur, err := e.Current()
				if err != nil {
					t.Fatalf("Current(): %v", err)
				}
				if cur.Intent != "initial intent" {
					t.Errorf("Current() Intent = %q, want %q", cur.Intent, "initial intent")
				}
			},
		},
		{
			name: "one_open_valid_op",
			run: func(t *testing.T, e *Engine, dir string) {
				cs, err := e.OpenChangeset("initial intent", testAuthor)
				if err != nil {
					t.Fatalf("OpenChangeset: %v", err)
				}

				csRet, joined, opID, err := e.OpenOrJoinAppend(
					"second intent",
					Author{Kind: "human", Session: "bob"},
					Op{
						Kind:       OpCreatePage,
						Path:       "wiki/concepts/test-join.md",
						Rationale:  "add test join",
						Provenance: []string{"raw/papers/leviathan-2023.md"},
						Content:    newConceptPageContent("Test Join"),
					},
				)
				if err != nil {
					t.Fatalf("OpenOrJoinAppend: %v", err)
				}
				if !joined {
					t.Fatal("joined = false, want true")
				}
				if csRet == nil {
					t.Fatal("csRet is nil")
				}
				if csRet.ID != cs.ID {
					t.Errorf("csRet.ID = %s, want %s", csRet.ID, cs.ID)
				}
				if csRet.Intent != "initial intent + second intent" {
					t.Errorf("csRet.Intent = %q, want %q", csRet.Intent, "initial intent + second intent")
				}

				// Current() reflects joined intent.
				cur, err := e.Current()
				if err != nil {
					t.Fatalf("Current(): %v", err)
				}
				if cur.Intent != "initial intent + second intent" {
					t.Errorf("Intent = %q, want %q", cur.Intent, "initial intent + second intent")
				}

				// Exactly one changeset_joined event.
				joinedEvents, err := e.journal.Query(Filter{Kinds: []EventKind{EvChangesetJoined}})
				if err != nil {
					t.Fatalf("journal query joined: %v", err)
				}
				if len(joinedEvents) != 1 {
					t.Fatalf("changeset_joined events = %d, want 1", len(joinedEvents))
				}
				if joinedEvents[0].Actor.Session != "bob" {
					t.Errorf("Actor.Session = %q, want %q", joinedEvents[0].Actor.Session, "bob")
				}
				if joinedEvents[0].Message != "second intent" {
					t.Errorf("Message = %q, want %q", joinedEvents[0].Message, "second intent")
				}

				// Exactly one op_proposed event.
				propEvents, err := e.journal.Query(Filter{Kinds: []EventKind{EvOpProposed}})
				if err != nil {
					t.Fatalf("journal query proposed: %v", err)
				}
				if len(propEvents) != 1 {
					t.Fatalf("op_proposed events = %d, want 1", len(propEvents))
				}
				if propEvents[0].Op != opID {
					t.Errorf("Op = %q, want %q", propEvents[0].Op, opID)
				}

				// Op present in changeset.
				if _, ok := cur.Op(opID); !ok {
					t.Errorf("op %s not present in Current()", opID)
				}
			},
		},
		{
			name: "none_open_refused_op",
			run: func(t *testing.T, e *Engine, dir string) {
				csRet, joined, opID, err := e.OpenOrJoinAppend(
					"solo intent",
					testAuthor,
					Op{
						Kind:      OpMoveRaw,
						From:      "raw/notes/nope.md",
						To:        "raw/articles/nope.md",
						Rationale: "move non-existent",
					},
				)
				if err == nil {
					t.Fatal("OpenOrJoinAppend with refused op succeeded, want error")
				}
				if csRet != nil {
					t.Errorf("csRet = %+v, want nil", csRet)
				}
				if joined {
					t.Errorf("joined = %v, want false", joined)
				}
				if opID != "" {
					t.Errorf("opID = %q, want empty", opID)
				}

				// No open changeset afterwards.
				entries, err := os.ReadDir(e.changesetOpenDir())
				if err != nil {
					t.Fatalf("ReadDir open: %v", err)
				}
				if len(entries) != 0 {
					t.Errorf("open directory has %d entries, want 0", len(entries))
				}
				if _, err := e.Current(); !errors.Is(err, ErrNoChangeset) {
					t.Errorf("Current() = %v, want ErrNoChangeset", err)
				}
			},
		},
		{
			name: "none_open_valid_op",
			run: func(t *testing.T, e *Engine, dir string) {
				validOp := Op{
					Kind:       OpCreatePage,
					Path:       "wiki/concepts/test-solo.md",
					Rationale:  "create solo",
					Provenance: []string{"raw/papers/leviathan-2023.md"},
					Content:    newConceptPageContent("Test Solo"),
				}

				csRet, joined, opID, err := e.OpenOrJoinAppend("solo intent", testAuthor, validOp)
				if err != nil {
					t.Fatalf("OpenOrJoinAppend: %v", err)
				}
				if joined {
					t.Errorf("joined = %v, want false", joined)
				}
				if csRet == nil {
					t.Fatal("csRet is nil")
				}
				if opID == "" {
					t.Fatal("opID is empty")
				}

				// Compare with OpenOrJoin + Append on an identical fresh engine.
				e2, _ := newTestEngine(t)
				cs2, j2, err := e2.OpenOrJoin("solo intent", testAuthor)
				if err != nil {
					t.Fatalf("e2 OpenOrJoin: %v", err)
				}
				if j2 {
					t.Errorf("e2 joined = %v, want false", j2)
				}
				opID2, err := e2.Append(validOp)
				if err != nil {
					t.Fatalf("e2 Append: %v", err)
				}
				cur2, err := e2.Current()
				if err != nil {
					t.Fatalf("e2 Current(): %v", err)
				}

				if csRet.Intent != cs2.Intent || csRet.Intent != cur2.Intent {
					t.Errorf("Intent = %q, want %q", csRet.Intent, cur2.Intent)
				}
				if csRet.Author != cs2.Author || csRet.Author != cur2.Author {
					t.Errorf("Author = %+v, want %+v", csRet.Author, cur2.Author)
				}
				if len(csRet.Ops) != len(cur2.Ops) {
					t.Fatalf("len(Ops) = %d, want %d", len(csRet.Ops), len(cur2.Ops))
				}
				if csRet.Ops[0].Kind != cur2.Ops[0].Kind || csRet.Ops[0].Path != cur2.Ops[0].Path {
					t.Errorf("op mismatch: %+v vs %+v", csRet.Ops[0], cur2.Ops[0])
				}
				if opID != opID2 {
					t.Errorf("opID = %s, want %s", opID, opID2)
				}
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			e, dir := newTestEngine(t)
			tc.run(t, e, dir)
		})
	}
}

// TestB2_RevertMoveRawRefusal verifies that Revert on a commit containing a
// move_raw op refuses with a descriptive error naming the commit, move, and
// the command to undo it, without opening any changeset (BUG B2).
func TestB2_RevertMoveRawRefusal(t *testing.T) {
	e, _ := newTestEngine(t)

	// 1. Stage and commit a move_raw op.
	if _, err := e.OpenChangeset("move raw source", testAuthor); err != nil {
		t.Fatalf("OpenChangeset: %v", err)
	}
	if _, err := e.Append(Op{
		Kind:      OpMoveRaw,
		From:      "raw/articles/kv-cache-explained.md",
		To:        "raw/papers/kv-cache-explained.md",
		Rationale: "file under papers",
	}); err != nil {
		t.Fatalf("Append move_raw: %v", err)
	}

	commitID, err := e.Commit("commit raw move")
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}

	// 2. Revert of the move_raw commit must fail with the exact specified message.
	revertCS, err := e.Revert(commitID)
	if err == nil {
		t.Fatal("Revert on move_raw commit succeeded, want error")
	}
	if revertCS != nil {
		t.Errorf("revertCS = %+v, want nil", revertCS)
	}

	wantErr := "revert: commit " + commitID + " moved raw/articles/kv-cache-explained.md -> raw/papers/kv-cache-explained.md; lw revert cannot undo a raw move: run lw raw mv raw/papers/kv-cache-explained.md raw/articles/ and commit"
	if err.Error() != wantErr {
		t.Errorf("error = %q\nwant = %q", err.Error(), wantErr)
	}

	// 3. No open changeset must exist and nothing written under changesets/open/.
	entries, err := os.ReadDir(e.changesetOpenDir())
	if err != nil {
		t.Fatalf("ReadDir open: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("open directory has %d entries, want 0", len(entries))
	}
	if _, err := e.Current(); !errors.Is(err, ErrNoChangeset) {
		t.Errorf("Current() = %v, want ErrNoChangeset", err)
	}

	// 4. Revert of a normal commit after a move commit still works.
	if _, err := e.OpenChangeset("normal commit after move", testAuthor); err != nil {
		t.Fatalf("OpenChangeset after move: %v", err)
	}
	if _, err := e.Append(Op{
		Kind:       OpCreatePage,
		Path:       "wiki/concepts/after-move.md",
		Rationale:  "create after move",
		Provenance: []string{"raw/papers/leviathan-2023.md"},
		Content:    newConceptPageContent("After Move"),
	}); err != nil {
		t.Fatalf("Append normal: %v", err)
	}
	commitID2, err := e.Commit("commit normal after move")
	if err != nil {
		t.Fatalf("Commit normal: %v", err)
	}

	revertCS2, err := e.Revert(commitID2)
	if err != nil {
		t.Fatalf("Revert normal commit %s after move: %v", commitID2, err)
	}
	if revertCS2 == nil {
		t.Fatal("revertCS2 is nil, want open revert changeset")
	}
	if !strings.HasPrefix(revertCS2.Intent, "revert of "+commitID2) {
		t.Errorf("revertCS2.Intent = %q, want prefix %q", revertCS2.Intent, "revert of "+commitID2)
	}

	// 5. Multiple move_raw ops in one commit -> error has one line per op.
	eMulti, _ := newTestEngine(t)
	if _, err := eMulti.OpenChangeset("move two sources", testAuthor); err != nil {
		t.Fatalf("OpenChangeset multi: %v", err)
	}
	if _, err := eMulti.Append(Op{
		Kind:      OpMoveRaw,
		From:      "raw/articles/kv-cache-explained.md",
		To:        "raw/papers/kv-cache-explained.md",
		Rationale: "file kv-cache under papers",
	}); err != nil {
		t.Fatalf("Append move 1: %v", err)
	}
	if _, err := eMulti.Append(Op{
		Kind:      OpMoveRaw,
		From:      "raw/papers/leviathan-2023.md",
		To:        "raw/articles/leviathan-2023.md",
		Rationale: "file leviathan under articles",
	}); err != nil {
		t.Fatalf("Append move 2: %v", err)
	}
	commitMulti, err := eMulti.Commit("commit two raw moves")
	if err != nil {
		t.Fatalf("Commit multi: %v", err)
	}

	revertMulti, err := eMulti.Revert(commitMulti)
	if err == nil {
		t.Fatal("Revert on multi move commit succeeded, want error")
	}
	if revertMulti != nil {
		t.Errorf("revertMulti = %+v, want nil", revertMulti)
	}

	wantMultiErr := "revert: commit " + commitMulti + " moved raw/articles/kv-cache-explained.md -> raw/papers/kv-cache-explained.md; lw revert cannot undo a raw move: run lw raw mv raw/papers/kv-cache-explained.md raw/articles/ and commit\n" +
		"revert: commit " + commitMulti + " moved raw/papers/leviathan-2023.md -> raw/articles/leviathan-2023.md; lw revert cannot undo a raw move: run lw raw mv raw/articles/leviathan-2023.md raw/papers/ and commit"
	if err.Error() != wantMultiErr {
		t.Errorf("multi move error =\n%q\nwant =\n%q", err.Error(), wantMultiErr)
	}

	// 6. Unreadable committed record returns wrapped error without opening a changeset.
	eUnreadable, _ := newTestEngine(t)
	if _, err := eUnreadable.OpenChangeset("commit before corrupt", testAuthor); err != nil {
		t.Fatalf("OpenChangeset corrupt: %v", err)
	}
	if _, err := eUnreadable.Append(Op{
		Kind:       OpCreatePage,
		Path:       "wiki/concepts/corrupt-record.md",
		Rationale:  "create page",
		Provenance: []string{"raw/papers/leviathan-2023.md"},
		Content:    newConceptPageContent("Corrupt Record"),
	}); err != nil {
		t.Fatalf("Append corrupt: %v", err)
	}
	commitCorrupt, err := eUnreadable.Commit("commit for corrupt test")
	if err != nil {
		t.Fatalf("Commit corrupt: %v", err)
	}
	events, err := eUnreadable.journal.Query(Filter{Kinds: []EventKind{EvCommitEnd}})
	if err != nil || len(events) == 0 {
		t.Fatalf("find commit event: %v", err)
	}
	csID := events[len(events)-1].Changeset
	csJSONPath := filepath.Join(eUnreadable.changesetCommittedDir(), csID, "changeset.json")
	if err := os.WriteFile(csJSONPath, []byte("invalid-json{not closed"), 0o644); err != nil {
		t.Fatalf("write invalid json: %v", err)
	}

	revertCorrupt, err := eUnreadable.Revert(commitCorrupt)
	if err == nil {
		t.Fatal("Revert on unreadable record succeeded, want error")
	}
	if revertCorrupt != nil {
		t.Errorf("revertCorrupt = %+v, want nil", revertCorrupt)
	}
	wantPrefix := "stage: revert " + commitCorrupt + ": "
	if !strings.HasPrefix(err.Error(), wantPrefix) {
		t.Errorf("error = %q, want prefix %q", err.Error(), wantPrefix)
	}
	entriesOpen, err := os.ReadDir(eUnreadable.changesetOpenDir())
	if err != nil {
		t.Fatalf("ReadDir open unreadable: %v", err)
	}
	if len(entriesOpen) != 0 {
		t.Errorf("open directory has %d entries, want 0", len(entriesOpen))
	}

	// 7. Commit with no committed changeset record stays allowed.
	if err := os.Remove(csJSONPath); err != nil {
		t.Fatalf("remove changeset.json: %v", err)
	}
	if err := eUnreadable.checkCommitMovedRaw(commitCorrupt); err != nil {
		t.Errorf("checkCommitMovedRaw on missing record = %v, want nil (allowed)", err)
	}
}
