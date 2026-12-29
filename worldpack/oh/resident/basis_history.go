package resident

import (
	"context"
	"errors"
	"sort"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

var errBasisHistoryVolume = errors.New("Basis history requires an independently selected, verified ordinary material volume")
var errBasisHistoryEvidence = errors.New("Could not verify the evidence needed to check basis history in this volume; no basis history returned")
var errBasisHistoryTicket = errors.New("No verified basis history for that exact passed submission in this volume")

// BasisHistory contains only the formal lineage verified in this snapshot.
// It neither selects a basis nor makes a claim about later snapshots.
type BasisHistory struct {
	Digest             string                 `json:"digest"`
	ThroughStep        int                    `json:"throughStep"`
	Queried            BasisHistoryTicket     `json:"queried"`
	Original           BasisHistoryTicket     `json:"original"`
	Adoptions          []BasisHistoryAdoption `json:"adoptions"`
	VerifiedBranchEnds []BasisHistoryTicket   `json:"verifiedBranchEnds"`
}

type BasisHistoryTicket struct {
	Task                 string   `json:"task"`
	Submission           oh.Ref   `json:"submission"`
	ReviewRef            oh.Ref   `json:"reviewRef"`
	ReviewStep           int      `json:"reviewStep"`
	SameLedgerReplayArgs []string `json:"sameLedgerReplayArgs"`
}

type BasisHistoryAdoption struct {
	Prior       BasisHistoryTicket  `json:"prior"`
	Successor   BasisHistoryTicket  `json:"successor"`
	Disposition AmendmentIntent     `json:"disposition"`
	ReviewBasis *BasisHistoryTicket `json:"reviewBasis,omitempty"`
}

// BasisHistory projects this exact passed ticket's verified amendment family,
// including competing branches. No downstream claim or submission is needed.
// The caller must already be authorized to read the entire original volume
// and supply a verified snapshot from the same archive.
func (a Archive) BasisHistory(ctx context.Context, s oh.Snapshot, task string, submission oh.Ref) (BasisHistory, error) {
	if err := ctx.Err(); err != nil {
		return BasisHistory{}, err
	}
	if _, continued := s.Continuation(); continued || a.objects == nil ||
		s.Digest == "" || s.HistoricalRefusal() != "" || !OrdinaryMaterialWork(s) {
		return BasisHistory{}, errBasisHistoryVolume
	}
	step := len(s.Log)
	row, ok := s.RowAt(step, task)
	if !ok || row.Status != oh.Passed || !rules.ValidRef(submission) || row.Ticket != submission || !OnlyMaterial(row.Question) {
		return BasisHistory{}, errBasisHistoryTicket
	}
	p, err := a.amendmentProjection(ctx, s)
	if err != nil {
		return BasisHistory{}, err
	}
	if err := p.basisHistoryEvidenceError(); err != nil {
		return BasisHistory{}, err
	}
	v := p.versions[task]
	queried, ok := p.approved(v, step)
	if err := p.basisHistoryEvidenceError(); err != nil {
		return BasisHistory{}, err
	}
	if !ok {
		return BasisHistory{}, errBasisHistoryTicket
	}
	root := v.root()
	if root.marker != nil {
		// A marker that passed its own review but was not adopted cannot
		// become the original of a formal lineage by being queried directly.
		return BasisHistory{}, errBasisHistoryTicket
	}
	original, ok := p.approved(root, step)
	if err := p.basisHistoryEvidenceError(); err != nil {
		return BasisHistory{}, err
	}
	if !ok {
		return BasisHistory{}, errBasisHistoryTicket
	}
	return p.basisHistory(root, queried, original)
}

func (p *amendmentProjection) basisHistoryEvidenceError() error {
	if err := p.ctx.Err(); err != nil {
		return err
	}
	if p.missingEvidence {
		return errBasisHistoryEvidence
	}
	return nil
}

func (p *amendmentProjection) basisHistory(root *amendmentVersion, queried, original AmendmentRef) (BasisHistory, error) {
	result := BasisHistory{
		Digest: p.snapshot.Digest, ThroughStep: len(p.snapshot.Log),
		Queried: basisHistoryTicket(queried), Original: basisHistoryTicket(original),
		Adoptions: []BasisHistoryAdoption{},
	}
	// A breadth-first walk collects only this family's edges. Present them in
	// approval order so a later adoption never precedes the edge it builds on.
	versions := append([]*amendmentVersion(nil), root.successors...)
	for i := 0; i < len(versions); i++ {
		if err := p.ctx.Err(); err != nil {
			return BasisHistory{}, err
		}
		v := versions[i]
		edge, ok := p.basisHistoryAdoption(v)
		if !ok {
			return BasisHistory{}, errBasisHistoryEvidence
		}
		result.Adoptions = append(result.Adoptions, edge)
		versions = append(versions, v.successors...)
	}
	sort.Slice(result.Adoptions, func(i, j int) bool {
		return result.Adoptions[i].Successor.ReviewStep < result.Adoptions[j].Successor.ReviewStep
	})
	for _, end := range root.heads(result.ThroughStep) {
		ref := end.adopted
		if end == root {
			ref = original
		}
		result.VerifiedBranchEnds = append(result.VerifiedBranchEnds, basisHistoryTicket(ref))
	}
	if err := p.ctx.Err(); err != nil {
		return BasisHistory{}, err
	}
	return result, nil
}

func (p *amendmentProjection) basisHistoryAdoption(v *amendmentVersion) (BasisHistoryAdoption, bool) {
	before := v.question.Step - 1
	_, prior, ok := p.pinned(v.marker.Target, before)
	if !ok {
		return BasisHistoryAdoption{}, false
	}
	edge := BasisHistoryAdoption{
		Prior: basisHistoryTicket(prior), Successor: basisHistoryTicket(v.adopted), Disposition: AmendmentChange,
	}
	if v.kept {
		edge.Disposition = AmendmentKeep
	}
	if v.marker.Basis != nil {
		_, basis, ok := p.pinned(*v.marker.Basis, before)
		if !ok {
			return BasisHistoryAdoption{}, false
		}
		ticket := basisHistoryTicket(basis)
		edge.ReviewBasis = &ticket
	}
	return edge, true
}

func basisHistoryTicket(ref AmendmentRef) BasisHistoryTicket {
	return BasisHistoryTicket{
		Task: ref.Task, Submission: ref.SubmissionRef, ReviewRef: ref.VerificationRef, ReviewStep: ref.VerificationStep,
		SameLedgerReplayArgs: []string{"replay", "--submission", string(ref.SubmissionRef)},
	}
}
