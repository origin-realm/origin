package cloudlanding

import (
	"fmt"
	"slices"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

type WetSourceQuoter interface {
	QuoteSources(wetstep.State, []wetstep.Posting) (wetstep.SourceQuote, error)
}

// WetReservation is only a reversible planning result. It cannot be used
// as a cloud FalloutEndpointV3 or as a native receipt.
type WetReservation struct {
	SiteID     string
	ForRequest Phases
	Extra      Phases
}

type WetBatch struct {
	cut          string
	plans        []WetPlan
	index        map[string]int
	prior        map[string]wetstep.PostingReceipt
	expected     [][]wetstep.PostingReceipt
	reservations []WetReservation
}

// PreflightWet checks all C wet sites in ONE local recipient preview. Initial
// source postings must be the same already funded E/phase inputs that will
// precede these cloud deposits in the final Step. No state is published or
// kept from the preview. These provisional reservations only tell the host
// how much of the original local P it may attempt from vapor in this draft.
func PreflightWet(cut string, receiver WetSourceQuoter, before wetstep.State, initial []wetstep.Posting, plans []WetPlan) (WetBatch, error) {
	if cut == "" || receiver == nil {
		return WetBatch{}, fmt.Errorf("cloud landing: missing one-cut native wet receiver")
	}
	b := WetBatch{cut: cut, plans: slices.Clone(plans), index: make(map[string]int), prior: make(map[string]wetstep.PostingReceipt)}
	seen := make(map[int]bool, len(plans))
	postings := slices.Clone(initial)
	for i, p := range plans {
		if !p.offer.valid() || p.offer.OpeningCut != cut || seen[p.node] {
			return WetBatch{}, fmt.Errorf("cloud landing: duplicate wet node or unrelated opening plan")
		}
		seen[p.node] = true
		for _, post := range p.Postings() {
			if _, old := b.index[post.ReceiptID]; old {
				return WetBatch{}, fmt.Errorf("cloud landing: duplicate native wet posting identity")
			}
			b.index[post.ReceiptID] = i
			postings = append(postings, post)
		}
	}
	if len(b.index) == 0 {
		b.expected = make([][]wetstep.PostingReceipt, len(plans))
		return b, nil
	}
	preview, err := receiver.QuoteSources(before, postings)
	if err != nil {
		return WetBatch{}, err
	}
	if len(preview.Postings) != len(postings) {
		return WetBatch{}, fmt.Errorf("cloud landing: recipient preview omitted a prerequisite source receipt")
	}
	for i, post := range initial {
		r := preview.Postings[i]
		if r.Posting != post {
			return WetBatch{}, fmt.Errorf("cloud landing: recipient preview changed a prerequisite source posting")
		}
		b.prior[r.ReceiptID] = r
	}
	b.expected = b.cloudReceipts(preview.Postings)
	for i, p := range plans {
		accepted, err := p.ConfirmWet(cut, p.offer.ScheduleID, b.expected[i])
		if err != nil {
			return WetBatch{}, err
		}
		b.reservations = append(b.reservations, WetReservation{SiteID: p.offer.SiteID, ForRequest: accepted.ForRequest, Extra: accepted.Extra})
	}
	return b, nil
}

func (b WetBatch) Reservations() []WetReservation { return slices.Clone(b.reservations) }

func (b WetBatch) Postings() []wetstep.Posting {
	var result []wetstep.Posting
	for _, p := range b.plans {
		result = append(result, p.Postings()...)
	}
	return result
}

func (b WetBatch) cloudReceipts(all []wetstep.PostingReceipt) [][]wetstep.PostingReceipt {
	out := make([][]wetstep.PostingReceipt, len(b.plans))
	for _, ack := range all {
		if i, ok := b.index[ack.ReceiptID]; ok {
			out[i] = append(out[i], ack)
		}
	}
	return out
}

// Confirm matches the real native Step against the draft and checks the
// shared warm window with all other accepted ordinary snowfall. The host
// publishes this cut only on success, using these returned actual endpoints.
// A changed/rejected group relative to preflight requires the uncommitted
// candidate to be replanned; it must not leave a vapor request underpaid on
// an assumption that subsequently failed. No second wet transport is run.
func (b WetBatch) Confirm(cut string, final []wetstep.PostingReceipt) ([]WetResult, error) {
	if cut == "" || cut != b.cut {
		return nil, fmt.Errorf("cloud landing: final wet step is not the prepared atmosphere cut")
	}
	actual := b.cloudReceipts(final)
	ordinary := make(map[int][]wetstep.Posting)
	seenPrior := make(map[string]bool, len(b.prior))
	for _, r := range final {
		if old, ok := b.prior[r.ReceiptID]; ok {
			if seenPrior[r.ReceiptID] || old.Posting != r.Posting || old.Accepted != r.Accepted {
				return nil, fmt.Errorf("cloud landing: final wet step changed a prerequisite opening source receipt")
			}
			seenPrior[r.ReceiptID] = true
			continue // already included in the stock from which any old-cloud grant was quoted
		}
		_, ours := b.index[r.ReceiptID]
		if !ours && r.Accepted && r.Kind == wetstep.OpenSnowMelt {
			ordinary[r.Node] = append(ordinary[r.Node], r.Posting)
		}
	}
	if len(seenPrior) != len(b.prior) {
		return nil, fmt.Errorf("cloud landing: final wet step omitted a prerequisite opening source receipt")
	}
	result := make([]WetResult, len(b.plans))
	for i, p := range b.plans {
		if !slices.EqualFunc(b.expected[i], actual[i], func(a, z wetstep.PostingReceipt) bool {
			return a.Posting == z.Posting && a.Accepted == z.Accepted
		}) {
			return nil, fmt.Errorf("cloud landing: real wet receipts changed after planning the ordinary vapor remainder")
		}
		if err := p.CheckOrdinarySnow(ordinary[p.node]); err != nil {
			return nil, err
		}
		received, err := p.ConfirmWet(cut, p.offer.ScheduleID, actual[i])
		if err != nil {
			return nil, err
		}
		result[i] = received
	}
	return result, nil
}
