package cloudfalloutaudit

import (
	"fmt"
	"slices"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

// CheckWetBatch authenticates the actual opening E quote, reversible cloud
// preview and complete final transaction through INDEPENDENT wet checks. The
// final Step must use pristine state and identical prefix, not continue the
// preview's material state or rerun a receiver a second time.
func checkStableWetBatch(checks WetChecks, cut string, pristine wetstep.State, initial []wetstep.Posting, openingQuote, preview wetstep.SourceQuote, sites []WetLandingInput, submitted []wetstep.Posting, phases []wetstep.PhaseWindow, final wetstep.Result) ([]MaterialProof, error) {
	if checks.Opening == nil || checks.Final == nil || cut == "" {
		return nil, fmt.Errorf("C fallout audit blocker: complete independent opening/final wet checks or actual cut missing")
	}
	if err := checks.Opening(pristine, initial, openingQuote); err != nil {
		return nil, err
	}
	prefix := slices.Clone(initial)
	seenNode := map[int]bool{}
	for _, s := range sites {
		if s.Offer.OpeningCut != cut || s.Node < 0 || s.Node >= len(openingQuote.Nodes) || seenNode[s.Node] {
			return nil, fmt.Errorf("C fallout audit: duplicate wet owner or stale cloud seam")
		}
		seenNode[s.Node] = true
		prefix = append(prefix, s.CloudPosts...)
	}
	if len(submitted) < len(prefix) || !slices.Equal(submitted[:len(prefix)], prefix) {
		return nil, fmt.Errorf("C fallout audit: final Step changed/omitted the original E+cloud prefix")
	}
	if err := checks.Opening(pristine, prefix, preview); err != nil {
		return nil, err
	}
	if len(preview.Postings) != len(prefix) || len(final.Postings) != len(submitted) {
		return nil, fmt.Errorf("C fallout audit: original preview or complete final posting set missing")
	}
	for i, p := range prefix {
		if preview.Postings[i].Posting != p || final.Postings[i] != preview.Postings[i] {
			return nil, fmt.Errorf("C fallout audit: provisional receiver changed at the single final Step; reject whole uncommitted cut")
		}
	}
	for i, p := range submitted {
		if final.Postings[i].Posting != p {
			return nil, fmt.Errorf("C fallout audit: final native receipt did not preserve the actual submitted typed posting")
		}
	}
	if err := checks.Final(pristine, submitted, phases, final); err != nil {
		return nil, err
	}
	// Global sequence/identity/state were checked above. Local proof receives
	// only the true node's subsequence, preserving exact ORIGINAL order and
	// eliminating a full-world receipt map reconstruction for every site.
	priorByNode := make([][]wetstep.PostingReceipt, len(openingQuote.Nodes))
	finalByNode := make([][]wetstep.PostingReceipt, len(openingQuote.Nodes))
	for _, r := range openingQuote.Postings {
		if r.Node >= 0 && r.Node < len(priorByNode) {
			priorByNode[r.Node] = append(priorByNode[r.Node], r)
		}
	}
	for _, r := range final.Postings {
		if r.Node >= 0 && r.Node < len(finalByNode) {
			finalByNode[r.Node] = append(finalByNode[r.Node], r)
		}
	}
	proofs := make([]MaterialProof, 0, len(sites))
	for _, s := range sites {
		p, err := CheckWetLanding(s.Offer, s.Node, s.Support, openingQuote.Nodes[s.Node], s.CloudPosts, priorByNode[s.Node], finalByNode[s.Node])
		if err != nil {
			return nil, fmt.Errorf("C stable audit: local wet source cell=%d site=%d node=%d: %w", s.Offer.Cell, s.Offer.SurfaceID, s.Node, err)
		}
		proofs = append(proofs, p)
	}
	return proofs, nil
}
