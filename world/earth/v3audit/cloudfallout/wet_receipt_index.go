package cloudfalloutaudit

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

type wetReceiptPosition struct {
	row         int
	fromOpening bool
}

// wetReceiptIndex is a read-only view within a single independent audit call.
// It indexes the original final receipt slice, not a caller's precomputed
// verdict. Construction ends before any site reads it; it never leaves the cut.
type wetReceiptIndex struct {
	final      []wetstep.PostingReceipt
	byID       map[string]wetReceiptPosition
	meltByNode map[int][]int
}

func indexWetReceipts(prior, final []wetstep.PostingReceipt) (*wetReceiptIndex, error) {
	index := &wetReceiptIndex{
		final:      final,
		byID:       make(map[string]wetReceiptPosition, len(final)),
		meltByNode: make(map[int][]int),
	}
	for i, r := range final {
		if r.ReceiptID == "" {
			return nil, fmt.Errorf("C fallout audit: final wet receipt identity missing")
		}
		if _, ok := index.byID[r.ReceiptID]; ok {
			return nil, fmt.Errorf("C fallout audit: duplicate complete final wet receipt")
		}
		index.byID[r.ReceiptID] = wetReceiptPosition{row: i}
		if r.Accepted && r.Kind == wetstep.OpenSnowMelt {
			index.meltByNode[r.Node] = append(index.meltByNode[r.Node], i)
		}
	}
	for _, r := range prior {
		pos, ok := index.byID[r.ReceiptID]
		if !ok || pos.fromOpening || final[pos.row] != r {
			return nil, fmt.Errorf("C fallout audit: final wet transaction changed its actual paid opening prefix")
		}
		pos.fromOpening = true
		index.byID[r.ReceiptID] = pos
	}
	return index, nil
}

func (index *wetReceiptIndex) receipt(id string) (wetstep.PostingReceipt, bool) {
	pos, ok := index.byID[id]
	if !ok {
		return wetstep.PostingReceipt{}, false
	}
	return index.final[pos.row], true
}

func (index *wetReceiptIndex) ordinarySnowHeat(node int, cloud map[string]bool) (*big.Int, error) {
	ordinary := new(big.Int)
	// Rows are retained in original final order, with no map iteration.
	for _, i := range index.meltByNode[node] {
		r := index.final[i]
		if index.byID[r.ReceiptID].fromOpening || cloud[r.ReceiptID] {
			continue
		}
		heat := words(r.MeltHeatIntoNodeJ)
		if heat.Sign() < 0 {
			return nil, fmt.Errorf("C fallout audit: negative ordinary snow heat spending at node %d", node)
		}
		ordinary.Add(ordinary, heat)
	}
	return ordinary, nil
}
