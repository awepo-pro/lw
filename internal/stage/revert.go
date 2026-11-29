// revert.go implements Engine.Revert (backbone §5.8): diff two consecutive
// snapshots, invert every entry per the backbone's per-kind inversion
// table, and open the result as a new changeset for review — never applied
// directly (/docs/design.md §7). Owned by S2-T6.
package stage

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/awepo-pro/lw/internal/vault"
)

// revertHistoryPathPattern matches log.md and log-<year>.md — both
// excluded from the revert delta entirely (backbone §5.8, MASTER §9
// D-BV). They are append-only history, and Commit rewrites log.md at step
// 8, after the step-6 snapshot this diff is built from, so an inverse
// built from a snapshot's recorded log.md sha is stale against the working
// tree the instant it would be proposed — and, had it ever committed,
// would have deleted a permanent record.
var revertHistoryPathPattern = regexp.MustCompile(`^log(-\d{4})?\.md$`)

// Revert diffs snapshot(commitID) against snapshot(commitID-1), inverts
// every delta entry per backbone §5.8's per-kind inversion table, and
// opens the result as a new changeset for review.
//
// Contract (backbone §5.8): it never applies anything directly — a revert
// is a proposal like any other (/docs/design.md §7) — and it never takes the
// lock: like OpenChangeset and Append, it writes only under
// changesets/open/ and never touches the working tree (MASTER §9 D-BZ).
// Any path it cannot express as an op (an ingest_source addition, or a
// removed page a create_page's own validation rejects — MASTER §9 D-BY) is
// recorded, never dropped silently, in both the reverted journal event's
// Data field and the changeset's Intent (D-BZ).
func (e *Engine) Revert(commitID string) (*Changeset, error) {
	if err := e.checkCommitMovedRaw(commitID); err != nil {
		return nil, err
	}
	predID, err := predecessorCommitID(commitID)
	if err != nil {
		return nil, fmt.Errorf("stage: revert %s: %w", commitID, err)
	}
	prev, err := e.Snapshot(predID)
	if err != nil {
		return nil, fmt.Errorf("stage: revert %s: predecessor snapshot %s: %w", commitID, predID, err)
	}
	cur, err := e.Snapshot(commitID)
	if err != nil {
		return nil, fmt.Errorf("stage: revert %s: snapshot %s: %w", commitID, commitID, err)
	}

	added, removed, changed := classifyRevertDelta(prev, cur)
	renames, added, removed := pairRenameInversions(added, removed, cur, prev)

	ops, skipped, err := e.buildRevertOps(commitID, prev, cur, renames, added, removed, changed)
	if err != nil {
		return nil, fmt.Errorf("stage: revert %s: %w", commitID, err)
	}
	sort.Strings(skipped)

	intent := fmt.Sprintf("revert of %s", commitID)
	if len(skipped) > 0 {
		intent = fmt.Sprintf("revert of %s (skipped: %s)", commitID, strings.Join(skipped, ", "))
	}

	if _, err := e.OpenChangeset(intent, Author{Kind: "human"}); err != nil {
		return nil, fmt.Errorf("stage: revert %s: %w", commitID, err)
	}

	for _, op := range ops {
		if _, err := e.Append(op); err != nil {
			return nil, fmt.Errorf("stage: revert %s: append %s op for %s: %w", commitID, op.Kind, revertOpLabel(op), err)
		}
	}

	// D-8H: OpenChangeset returns a copy, and the Appends above staged into
	// the engine's cached changeset, so that copy still shows zero ops.
	// Read the changeset back — Current returns the cache's copy with every
	// appended op — before the reverted event is journalled, so the caller
	// sees the proposal that actually exists.
	final, err := e.Current()
	if err != nil {
		return nil, fmt.Errorf("stage: revert %s: read back: %w", commitID, err)
	}

	ev := Event{
		TS:        e.now().UTC(),
		Kind:      EvReverted,
		Changeset: final.ID,
		Commit:    commitID,
		Actor:     final.Author,
	}
	if len(skipped) > 0 {
		data, err := json.Marshal(revertedPayload{Skipped: skipped})
		if err != nil {
			return nil, fmt.Errorf("stage: revert %s: %w", commitID, err)
		}
		ev.Data = json.RawMessage(data)
	}
	if err := e.appendJournal(ev); err != nil {
		return nil, fmt.Errorf("stage: revert %s: %w", commitID, err)
	}

	return final, nil
}

// revertedPayload is the shape of a reverted event's Data field, written
// only when the revert skipped paths. A named type — it was an anonymous
// struct inside Revert — so TestFormatFingerprint can reflect over the real
// thing (042): the journal is synced, and this key is part of the on-disk
// format.
type revertedPayload struct {
	Skipped []string `json:"skipped"`
}

// classifyRevertDelta partitions cur against prev into the ADDED, REMOVED
// and CHANGED sets backbone §5.8's per-kind table classifies, excluding
// every path revertHistoryPathPattern matches before classification even
// starts (D-BV). Every returned slice is sorted — never range a map when
// order affects output (00-conventions.md §3).
//
// Paths under the vault-root storage/ are excluded on BOTH sides (066 D5): the
// walk no longer records them, but a snapshot written by v2.49.0 may, and a
// manifest that lists a stored file on one side only would otherwise read as an
// ADDED or REMOVED page — "skipped: storage/x.md" in a revert, or worse, a
// create_page op that tries to restore a payload into the vault's history.
func classifyRevertDelta(prev, cur Snapshot) (added, removed, changed []string) {
	for p, sha := range cur {
		if revertHistoryPathPattern.MatchString(p) || isStoragePath(p) {
			continue
		}
		if prevSHA, ok := prev[p]; ok {
			if prevSHA != sha {
				changed = append(changed, p)
			}
		} else {
			added = append(added, p)
		}
	}
	for p := range prev {
		if revertHistoryPathPattern.MatchString(p) || isStoragePath(p) {
			continue
		}
		if _, ok := cur[p]; !ok {
			removed = append(removed, p)
		}
	}
	sort.Strings(added)
	sort.Strings(removed)
	sort.Strings(changed)
	return added, removed, changed
}

// revertRename is one REMOVED+ADDED pair sharing a sha (backbone §5.8's
// first inversion-table row): from is the path currently live in the
// vault (the reverted commit's ADDED side), to is the path being restored
// (its REMOVED side).
type revertRename struct {
	from, to string
}

// pairRenameInversions pairs every ADDED path with a REMOVED path sharing
// the same canonical sha: a rename_page's content is untouched by the
// move, so its added and removed sides are byte-identical (backbone §5.8,
// MASTER §9 D-BW), which is what makes "share one sha" the correct, and
// only, rename test. Pairing runs positionally over each side's own sorted
// order so the result stays deterministic even in the pathological (and
// untested) case of more than one path sharing a sha within one commit.
// Unpaired remainders are returned separately, still sorted.
func pairRenameInversions(added, removed []string, cur, prev Snapshot) (pairs []revertRename, restAdded, restRemoved []string) {
	addedBySHA := map[string][]string{}
	for _, p := range added {
		addedBySHA[cur[p]] = append(addedBySHA[cur[p]], p)
	}
	removedBySHA := map[string][]string{}
	for _, p := range removed {
		removedBySHA[prev[p]] = append(removedBySHA[prev[p]], p)
	}

	pairedAdded := map[string]bool{}
	pairedRemoved := map[string]bool{}

	var shas []string
	for sha := range addedBySHA {
		if _, ok := removedBySHA[sha]; ok {
			shas = append(shas, sha)
		}
	}
	sort.Strings(shas)

	for _, sha := range shas {
		as, rs := addedBySHA[sha], removedBySHA[sha]
		n := len(as)
		if len(rs) < n {
			n = len(rs)
		}
		for i := 0; i < n; i++ {
			pairs = append(pairs, revertRename{from: as[i], to: rs[i]})
			pairedAdded[as[i]] = true
			pairedRemoved[rs[i]] = true
		}
	}

	for _, p := range added {
		if !pairedAdded[p] {
			restAdded = append(restAdded, p)
		}
	}
	for _, p := range removed {
		if !pairedRemoved[p] {
			restRemoved = append(restRemoved, p)
		}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].to < pairs[j].to })
	return pairs, restAdded, restRemoved
}

// buildRevertOps builds the concrete inverse Ops for every classified
// delta entry, per backbone §5.8's per-kind inversion table, and separates
// out every path it determines it cannot invert (MASTER §9 D-BY, D-BZ)
// rather than ever dropping one silently.
//
// A create_page, retract or patch_page candidate is dry-run checked with
// ValidateOp before it is queued; a rejection there is a "cannot invert"
// skip, not a hard error — generalizing the two cases backbone §5.8 names
// (an ingest_source addition under raw/, always skipped outright without
// even building a candidate; and a removed page validateCreatePage rejects
// for fewer than 2 outbound links or a path/type it refuses) to any other
// ValidateOp rejection of the same three kinds, rather than hard-coding
// just those two shapes. A rename_page inversion is not dry-run checked
// this way: backbone §5.8 gives Append the job of rebuilding its cascade
// (D-BI, cascadeLinkingPages/buildCascade in op.go), so this function
// trusts that, and any rename failure at the real Append call in Revert is
// a hard error.
//
// Content for a create_page or patch_page candidate is always the CAS blob
// at the predecessor's sha (D-AY) — never the working tree, per the
// backbone's explicit instruction; canonicalContent/e.Vault().Page are
// used only for the CHANGED side's *current* (old) content, which a
// patch_page's Hunks and Before both need to describe what is being
// replaced, not what replaces it.
func (e *Engine) buildRevertOps(commitID string, prev, cur Snapshot, renames []revertRename, added, removed, changed []string) (ops []Op, skipped []string, err error) {
	// REMOVED+ADDED sharing a sha -> one rename_page back (backbone §5.8's
	// first table row). Its own cascade — recomputed by Append itself, not
	// here — will repair index.md, curator-memory.md and every linking
	// page, so cascadeLinkingPages' set is subtracted from the CHANGED loop
	// below to avoid proposing the same rewrite twice under two different
	// ops in one changeset.
	covered := map[string]bool{}
	for _, r := range renames {
		for _, p := range cascadeLinkingPages(e.vault, []string{r.from}) {
			covered[p] = true
		}
		ops = append(ops, Op{Kind: OpRenamePage, From: r.from, To: r.to})
	}

	// CHANGED, path is a vault.Page -> patch_page, Before = the current
	// sha, Content = the CAS blob at the predecessor's sha. CHANGED, path
	// is not a vault.Page and a paired rename's own cascade already covers
	// it (index.md, curator-memory.md, or a linking page the rename
	// rewrote) -> dropped from the delta, since that cascade repairs it for
	// free. CHANGED, path is not a vault.Page, uncovered, but is
	// RECONSTRUCTABLE from CAS (isRevertableRootFile, not
	// isPatchableRootFile — D-CW, s4-tui.md C-110: "may a patch_page target
	// this path" and "can revert rebuild this path's previous content from
	// a stored blob" are different questions once index.md joins the
	// allow-list in OQ-9 phase 2 (S4-T7), because index.md's bytes are
	// computed by derive.go's index derivation rather than always being
	// someone's explicitly stored pre-image the way curator-memory.md's
	// always are) -> also patch_page, exactly like the vault.Page case
	// above but built from the raw bytes (canonicalContent's v.Page-miss
	// fallback), since a root file has no Serialize() to call. CHANGED,
	// path is not a vault.Page, uncovered, and NOT reconstructable — either
	// not allow-listed at all (a merge_pages or split_page whose
	// added/removed sides never share a sha, so no rename pairing ever
	// fires: C-58, before OQ-9 no op kind could address a vault-root file
	// at all), or allow-listed but not revertable (index.md, OQ-9 phase 2
	// — its content is derived, not stored as a discrete pre-image, so
	// e.store.Get below has nothing to read for a sha that predates the
	// first commit to ever write it) -> skipped, not dropped: repair-1's
	// original fix, still honest under phase 2. The un-fixed code silently
	// dropped this case too, which is exactly what MASTER §9 D-BY/D-BZ
	// forbid — a review surface that misdescribes what will land is the
	// one defect /docs/design.md §1 cannot ship. TestRevertMergeReportsUncoveredPaths
	// pins this and was proved to fail against the pre-fix code.
	for _, p := range changed {
		if covered[p] {
			continue
		}
		page, ok := e.vault.Page(p)
		var oldBody string
		if !ok {
			if !isRevertableRootFile(p) {
				skipped = append(skipped, p)
				if strings.HasPrefix(p, "raw/") {
					if r, ok := e.vault.RawSource(p); ok && r.Original != "" {
						skipped = append(skipped, r.Original)
					}
				}
				continue
			}
			raw, rok := canonicalContent(e.vault, p)
			if !rok {
				skipped = append(skipped, p)
				continue
			}
			oldBody = string(raw)
		} else {
			oldBody = string(page.Serialize())
		}

		content, gerr := e.store.Get(prev[p])
		if gerr != nil {
			return nil, nil, fmt.Errorf("read predecessor content for %s: %w", p, gerr)
		}
		hunks := ComputeHunks(oldBody, string(content))
		for i := range hunks {
			hunks[i].Path = p
		}
		op := Op{
			Kind:    OpPatchPage,
			Path:    p,
			Before:  cur[p],
			Content: content,
			Hunks:   hunks,
		}
		if verr := ValidateOp(op, e.vault, e.vault.Schema()); verr != nil {
			skipped = append(skipped, p)
			continue
		}
		ops = append(ops, op)
	}

	// REMOVED, unpaired -> create_page, Content = the CAS blob at the
	// predecessor's sha.
	for _, p := range removed {
		content, gerr := e.store.Get(prev[p])
		if gerr != nil {
			return nil, nil, fmt.Errorf("read predecessor content for %s: %w", p, gerr)
		}
		op := Op{
			Kind:       OpCreatePage,
			Path:       p,
			Rationale:  fmt.Sprintf("revert of commit %s", commitID),
			Provenance: provenanceForRevert(p, content),
			Content:    content,
		}
		if verr := ValidateOp(op, e.vault, e.vault.Schema()); verr != nil {
			skipped = append(skipped, p)
			continue
		}
		ops = append(ops, op)
	}

	// ADDED, unpaired: under wiki/ -> retract. Under raw/ -> not
	// invertible at all (a RawSource is not a vault.Page, so both retract
	// and patch_page reject it outright) — reported, never attempted
	// (MASTER §9 D-BY). A raw source carrying an original (033) reports
	// its attachment beside itself, read from the committed raw's
	// frontmatter — the attachment is not a snapshot entry (snapshots stay
	// .md-only), so without this it would vanish from the delta unreported,
	// the exact silent drop D-BY exists to prevent.
	for _, p := range added {
		if strings.HasPrefix(p, "raw/") {
			skipped = append(skipped, p)
			if r, ok := e.vault.RawSource(p); ok && r.Original != "" {
				skipped = append(skipped, r.Original)
			}
			skipped = append(skipped, e.committedIngestAssets(commitID, p)...)
			continue
		}
		op := Op{
			Kind:      OpRetract,
			Path:      p,
			Rationale: fmt.Sprintf("revert of commit %s", commitID),
		}
		if verr := ValidateOp(op, e.vault, e.vault.Schema()); verr != nil {
			skipped = append(skipped, p)
			continue
		}
		ops = append(ops, op)
	}

	return ops, skipped, nil
}

// checkCommitMovedRaw checks if commitID's committed changeset contains any
// move_raw ops. If so, Revert cannot invert it and returns a descriptive error
// instructing the user how to move it back.
func (e *Engine) checkCommitMovedRaw(commitID string) error {
	events, err := e.journal.Query(Filter{Kinds: []EventKind{EvCommitEnd, EvCommitBegin}})
	if err != nil {
		return fmt.Errorf("stage: revert %s: %w", commitID, err)
	}
	seenCS := make(map[string]bool)
	for _, ev := range events {
		if ev.Commit != commitID || ev.Changeset == "" || seenCS[ev.Changeset] {
			continue
		}
		seenCS[ev.Changeset] = true
		csBytes, err := os.ReadFile(filepath.Join(e.changesetCommittedDir(), ev.Changeset, "changeset.json"))
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("stage: revert %s: %w", commitID, err)
		}
		var cs Changeset
		if err := json.Unmarshal(csBytes, &cs); err != nil {
			return fmt.Errorf("stage: revert %s: %w", commitID, err)
		}
		var lines []string
		for _, op := range cs.Live() {
			if op.Kind == OpMoveRaw {
				fromDir := path.Dir(op.From)
				if !strings.HasSuffix(fromDir, "/") {
					fromDir += "/"
				}
				lines = append(lines, fmt.Sprintf("revert: commit %s moved %s -> %s; lw revert cannot undo a raw move: run lw raw mv %s %s and commit",
					commitID, op.From, op.To, op.To, fromDir))
			}
		}
		if len(lines) > 0 {
			return errors.New(strings.Join(lines, "\n"))
		}
	}
	return nil
}

var rawAssetLinkRE = regexp.MustCompile(`(?:\.\./\.\./raw/assets/|raw/assets/)([a-z0-9]+(?:-[a-z0-9]+)*\.[a-z0-9]+)`)

// committedIngestAssets returns any raw/assets/<name> paths added alongside
// rawPath in commitID (064 F-2): read from the committed changeset's
// OpIngestSource.Assets when available, with a fallback scan of rawPath's body
// links against e.vault.Exists.
func (e *Engine) committedIngestAssets(commitID, rawPath string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(ap string) {
		if ap != "" && !seen[ap] {
			seen[ap] = true
			out = append(out, ap)
		}
	}

	if events, err := e.Journal().Query(Filter{Kinds: []EventKind{EvCommitBegin, EvCommitEnd}}); err == nil {
		for _, ev := range events {
			if ev.Commit != commitID || ev.Changeset == "" {
				continue
			}
			csBytes, rerr := os.ReadFile(filepath.Join(e.changesetCommittedDir(), ev.Changeset, "changeset.json"))
			if rerr != nil {
				continue
			}
			var cs Changeset
			if json.Unmarshal(csBytes, &cs) != nil {
				continue
			}
			for _, op := range cs.Live() {
				if op.Kind == OpIngestSource && op.Path == rawPath {
					for _, a := range op.Assets {
						add(a.Path)
					}
				}
			}
		}
	}

	if r, ok := e.vault.RawSource(rawPath); ok {
		for _, m := range rawAssetLinkRE.FindAllStringSubmatch(r.Body, -1) {
			ap := "raw/assets/" + m[1]
			if e.vault.Exists(ap) {
				add(ap)
			}
		}
	}
	return out
}

// provenanceForRevert returns the Provenance a revert's create_page
// inversion carries: the restored page's own declared sources when it had
// any — the closest available record of what informed it — else the
// page's own path. Both are already well-formed vaultPath strings
// (backbone §5.5's schema requirement, MASTER §9 D-BH: a create_page's
// provenance entries must match the vault-path pattern), since a
// frontmatter sources: entry and a page's own path are both
// vault-relative "*.md" strings.
func provenanceForRevert(p string, content []byte) []string {
	page, err := vault.ParsePage(p, content)
	if err != nil || len(page.FM.Sources) == 0 {
		return []string{p}
	}
	return append([]string(nil), page.FM.Sources...)
}

// revertOpLabel names op for an error message: its Path, or its
// From->To pair for a rename, which carries neither.
func revertOpLabel(op Op) string {
	if op.Path != "" {
		return op.Path
	}
	return op.From + " -> " + op.To
}
