package cloudfalloutaudit

import (
	"fmt"
	"slices"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
)

type WetLandingInput struct {
	Offer      cloudlanding.Offer
	Node       int
	Support    wetstep.Support
	CloudPosts []wetstep.Posting
}

// CheckWetBatch authenticates the actual opening E quote, reversible cloud
// preview and complete final transaction through INDEPENDENT wet checks. The
// final Step must use pristine state and identical prefix, not continue the
// preview's material state or rerun a receiver a second time.
func CheckWetBatch(checks WetChecks, cut string, pristine wetstep.State, initial []wetstep.Posting, openingQuote, preview wetstep.SourceQuote, sites []WetLandingInput, submitted []wetstep.Posting, phases []wetstep.PhaseWindow, final wetstep.Result) ([]MaterialProof, error) {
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
	proofs := make([]MaterialProof, 0, len(sites))
	var receipts *wetReceiptIndex
	for _, s := range sites {
		opening := openingQuote.Nodes[s.Node]
		if err := checkWetLandingRecipient(s.Offer, s.Node, s.Support, opening); err != nil {
			return nil, err
		}
		// Build the batch view only at the first site's original transcript check.
		// This preserves empty batches and the standalone error precedence.
		if receipts == nil {
			var err error
			receipts, err = indexWetReceipts(openingQuote.Postings, final.Postings)
			if err != nil {
				return nil, err
			}
		}
		p, err := receipts.checkLanding(s.Offer, s.Node, s.Support, opening, s.CloudPosts)
		if err != nil {
			return nil, err
		}
		proofs = append(proofs, p)
	}
	return proofs, nil
}
