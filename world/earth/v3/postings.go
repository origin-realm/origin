package v3

import (
	"fmt"
	"slices"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

func runoffPosting(p runoff.MarinePosting) wetstep.Posting {
	kind := wetstep.Runoff
	if p.ShelfDrain {
		kind = wetstep.ShelfDrain
	}
	return wetstep.Posting{
		ReceiptID: p.ReceiptID, SupportEvidenceID: p.SupportEvidenceID,
		SourceSurfaceID: p.FromSurfaceID, Node: p.To.NodeID, Kind: kind,
		LiquidKg: p.Parcel.Kg, LiquidSensibleJ: p.Parcel.SensibleJ,
		CounterpartHIntoNodeJ: p.Parcel.SensibleJ,
		LocalRunoffOnly:       p.LocalRunoffOnly,
	}
}

func icePosting(p water.IceCalvingPostingV3) wetstep.Posting {
	return wetstep.Posting{
		ReceiptID: p.ReceiptID, SupportEvidenceID: p.SupportEvidenceID,
		SourceSurfaceID: p.SupportID, Node: p.WetNodeID, Kind: wetstep.CalvedIceberg,
		IcebergKg: p.Parcel.Kg, IcebergSensibleJ: p.Parcel.ColdJ,
		CounterpartHIntoNodeJ: p.CounterpartHIntoNodeJ,
	}
}

// Exact acknowledgments are checked against the entire original posting,
// including material phase, cold/sensible energy, node and route evidence.
// An ID or an Accepted flag by itself is never sufficient to debit a source.
func checkedReceipts(posts []wetstep.Posting, received []wetstep.PostingReceipt) (map[string]wetstep.PostingReceipt, error) {
	if len(posts) != len(received) {
		return nil, fmt.Errorf("v3: wet returned an incomplete final posting set")
	}
	byID := make(map[string]wetstep.PostingReceipt, len(posts))
	for index, post := range posts {
		if post.ReceiptID == "" || received[index].Posting != post {
			return nil, fmt.Errorf("v3: wet acknowledgment changed posting %d or its order", index)
		}
		if _, duplicate := byID[post.ReceiptID]; duplicate {
			return nil, fmt.Errorf("v3: duplicate paid posting identity %q", post.ReceiptID)
		}
		byID[post.ReceiptID] = received[index]
	}
	return byID, nil
}

func resolveRunoff(cut string, offer *runoff.MarineOffer, received map[string]wetstep.PostingReceipt) (runoff.SpillResult, error) {
	posts := offer.Postings()
	acks := make([]runoff.MarineAck, len(posts))
	for index, post := range posts {
		ack, exists := received[post.ReceiptID]
		if !exists || ack.Posting != runoffPosting(post) {
			return runoff.SpillResult{}, fmt.Errorf("v3: missing or altered runoff acknowledgment %q", post.ReceiptID)
		}
		acks[index] = runoff.MarineAck{MarinePosting: post, Accepted: ack.Accepted, Reason: ack.Reason}
	}
	return offer.Resolve(cut, acks)
}

func resolveIce(cut string, quotes []water.IceSupportQuoteV3, received map[string]wetstep.PostingReceipt) ([]water.IceSupportResultV3, error) {
	out := make([]water.IceSupportResultV3, len(quotes))
	for index, quote := range quotes {
		var ack *water.IceCalvingAckV3
		if post, exists := quote.Posting(); exists {
			receipt, exists := received[post.ReceiptID]
			if !exists || receipt.Posting != icePosting(post) {
				return nil, fmt.Errorf("v3: missing or altered ice acknowledgment %q", post.ReceiptID)
			}
			ack = &water.IceCalvingAckV3{IceCalvingPostingV3: post, Accepted: receipt.Accepted, Reason: receipt.Reason}
		}
		var err error
		out[index], err = quote.Resolve(cut, ack)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func appendUnique(posts []wetstep.Posting, additions []wetstep.Posting) ([]wetstep.Posting, error) {
	seen := make(map[string]bool, len(posts)+len(additions))
	for _, post := range posts {
		if post.ReceiptID == "" || seen[post.ReceiptID] {
			return nil, fmt.Errorf("v3: missing or repeated posting identity")
		}
		seen[post.ReceiptID] = true
	}
	out := slices.Clone(posts)
	for _, post := range additions {
		if post.ReceiptID == "" || seen[post.ReceiptID] {
			return nil, fmt.Errorf("v3: posting identity %q was reused across day stages", post.ReceiptID)
		}
		seen[post.ReceiptID] = true
		out = append(out, post)
	}
	return out, nil
}
