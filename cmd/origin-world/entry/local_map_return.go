package entry

import (
	"context"
	"path/filepath"

	"github.com/origin-realm/origin/cmd/origin-world/internal/localmap"
)

type LocalMapReturnRequest struct {
	Map, Root, History, Digest, Move, Take string
	At                                     int
	WholeMap                               bool
}

// ReadLocalMapReturn is a local-only question over a complete map and book.
// Do not pass lower-level errors through: paths and replay can contain private
// material. The caller receives only the verdict and its remaining-step scope.
func ReadLocalMapReturn(ctx context.Context, r LocalMapReturnRequest) (localmap.ReturnResult, error) {
	if r.Take == "" {
		return readLocalMapReturn(ctx, r, (*localmap.Map).ReturnAfterMove)
	}
	return readLocalMapReturn(ctx, r, func(m *localmap.Map, raw []byte, to string) (localmap.ReturnResult, bool) {
		return m.ReturnAfterTakeAndMove(raw, r.Take, to)
	})
}

func readLocalMapReturn(ctx context.Context, r LocalMapReturnRequest, calculate func(*localmap.Map, []byte, string) (localmap.ReturnResult, bool)) (localmap.ReturnResult, error) {
	var unjudged localmap.ReturnResult
	if !r.WholeMap {
		return unjudged, bad("Not judged: Full-map and full-ledger read permission is required, and you must explicitly select --whole-map to approve this query.")
	}
	if !filepath.IsAbs(r.Map) || !filepath.IsAbs(r.Root) || !valid(r.History) ||
		r.At < 0 || !nativeRootPattern.MatchString(r.Digest) || r.Move == "" {
		return unjudged, bad("Not judged: Explicitly select an absolute map path, an absolute ledger path, a history name, the observed --at and --digest, and one --move.")
	}
	if err := ctx.Err(); err != nil {
		return unjudged, err
	}

	m, err := localmap.Load(r.Map)
	if err != nil {
		return unjudged, bad("Not judged: The selected local map is unreadable or invalid.")
	}
	w, law, _ := m.Program()
	if r.At > w.Steps {
		return unjudged, bad("Not judged: The observed step is beyond the local map's step count.")
	}
	session := scopedSession(w, nil, law.ReplayFactory())
	dir := filepath.Join(r.Root, m.ID(), r.History)
	// CaptureLineage with no parent names also admits clean step zero.
	// It holds the native read lock during capture and cannot read a sibling
	// from an untrusted marker or create an absent history or lock.
	cuts, err := session.CaptureLineage(dir)
	if err != nil {
		return unjudged, bad("Not judged: Cannot verify the current head of the selected full local ledger.")
	}
	h := cuts[0].History()
	if len(h.States)-1 != r.At || h.Digest != r.Digest {
		return unjudged, bad("Not judged: The observed step and digest no longer match the current head of the selected full ledger.")
	}
	result, ok := calculate(m, h.States[r.At], r.Move)
	if !ok {
		if r.Take != "" {
			return unjudged, bad("Not judged: The selected take and move cannot be applied in sequence from the current head.")
		}
		return unjudged, bad("Not judged: The selected move is not a step that can still be applied from the current head.")
	}
	if err := ctx.Err(); err != nil {
		return unjudged, err
	}

	sameMap, err := localmap.Load(r.Map)
	if err != nil || sameMap.ID() != m.ID() {
		return unjudged, bad("Not judged: Cannot confirm that the map remained unchanged during the query.")
	}
	// Confirm the ledger last, after the map read can no longer race an
	// unnoticed native advance. Success is anchored to this verified cut,
	// not a promise that the head will stay there once read ownership ends.
	current, err := session.CaptureLineage(dir)
	if err != nil || !cuts[0].SameSourceCut(current[0]) {
		return unjudged, bad("Not judged: Cannot confirm that the ledger head remained unchanged during the query.")
	}
	if err := ctx.Err(); err != nil {
		return unjudged, err
	}
	return result, nil
}
