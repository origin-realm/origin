// Package runoff holds the next-version liquid storage and surface outlet law.
// It has no nearest-ocean fallback and does not alter the existing V2 water law.
package runoff

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
)

// Liquid carries actual kilograms and sensible joules relative to liquid at
// 273.15 K. Its thermal state must come from the source account; an empty
// reservoir may not retain any energy. Phase admissibility belongs to the
// thermal caller, not to the geometric outlet law.
type Liquid struct {
	Kg        int64
	SensibleJ model.WideJ
}

type ReceiverKind uint8

const (
	SurfaceReceiver ReceiverKind = iota + 1
	MarineReceiver
)

type Receiver struct {
	Kind    ReceiverKind
	NodeID  int
	BasinID int // active wet basin for a marine recipient
}

// SpillPlan is immutable after NewSpillEngine. Both nil fields mean the node
// is held independently. A certified downhill edge may have zero storage;
// a depression's positive capacity is its volume at the certified saddle.
// Evaporation is possible only from explicitly exposed surface storage.
type SpillPlan struct {
	NodeID       int
	MayEvaporate bool
	SpillAtKg    *big.Int
	Next         *Receiver
}

type EvaporationDemand struct {
	RequestedKg int64
	// A cap from a named, real local thermal account, not additional energy.
	// The caller debits CoolingSpentJ from that account exactly once.
	CoolingGrantJ model.WideJ
}

type EvaporationReceipt struct {
	NodeID         int
	RequestedKg    int64
	UnmetKg        int64
	LiquidParcel   Liquid // liquid mass/sensible heat removed from the pond
	VaporEnthalpyJ model.WideJ
	CoolingSpentJ  model.WideJ
}

type SpillReceipt struct {
	FromSurfaceID int
	To            Receiver
	Parcel        Liquid
}

type HeldLiquid struct {
	NodeID int
	Kg     int64 // diagnostic portion of Storage, never a second reservoir
	Reason string
}

type SpillResult struct {
	Storage     []Liquid // in the same order as the supplied plans
	Transfers   []SpillReceipt
	Evaporation []EvaporationReceipt
	HeldLiquid  []HeldLiquid
}

type SpillEngine struct {
	plans       []SpillPlan
	index       map[int]int
	surface     *waterSurface
	fixedMarine map[int]MarineBinding
}

func NewSpillEngine(plans []SpillPlan) (*SpillEngine, error) {
	e := &SpillEngine{plans: slices.Clone(plans), index: make(map[int]int, len(plans))}
	// The plans are private and read-only. Keep the common (zero) sill and
	// all endpoint copies in two allocations instead of two objects per face.
	var zero big.Int
	targets := make([]Receiver, len(plans))
	for i := range e.plans {
		p := &e.plans[i]
		if p.NodeID < 0 {
			return nil, fmt.Errorf("runoff: negative surface node ID")
		}
		if _, exists := e.index[p.NodeID]; exists {
			return nil, fmt.Errorf("runoff: duplicate surface node %d", p.NodeID)
		}
		e.index[p.NodeID] = i
		if p.Next == nil && p.SpillAtKg == nil {
			continue
		}
		if p.Next == nil || p.SpillAtKg == nil || p.SpillAtKg.Sign() < 0 || p.Next.NodeID < 0 ||
			(p.Next.Kind != SurfaceReceiver && p.Next.Kind != MarineReceiver) ||
			(p.Next.Kind == MarineReceiver && p.Next.BasinID < 0) {
			return nil, fmt.Errorf("runoff: invalid outlet for node %d", p.NodeID)
		}
		targets[i] = *p.Next
		p.Next = &targets[i]
		if p.SpillAtKg.Sign() == 0 {
			p.SpillAtKg = &zero
		} else {
			p.SpillAtKg = new(big.Int).Set(p.SpillAtKg)
		}
	}
	if err := e.checkAcyclic(); err != nil {
		return nil, err
	}
	return e, nil
}

// Advance first realizes available evaporation from starting exposed storage,
// then admits already-accounted local inflows, and moves only water above a
// certified outlet's sill. This is one synchronous graph pass, not a claim
// about river speed. Incoming transfers cannot traverse another edge during
// this pass. Missing marine recipients leave their offers in source storage.
func (e *SpillEngine) Advance(before, localIn []Liquid, evap []EvaporationDemand, acceptingWet []Receiver) (SpillResult, error) {
	registered, err := marineRegistry(acceptingWet)
	if err != nil {
		return SpillResult{}, err
	}
	return e.advance(before, localIn, evap, func(plan SpillPlan) bool {
		return registered[*plan.Next] && !e.fixedMarine[plan.NodeID].LocalRunoffOnly
	})
}

func (e *SpillEngine) advance(before, localIn []Liquid, evap []EvaporationDemand, accept func(SpillPlan) bool) (SpillResult, error) {
	n := len(e.plans)
	if len(before) != n || len(localIn) != n || len(evap) != n {
		return SpillResult{}, fmt.Errorf("runoff: input size differs from the checked topology")
	}
	var err error
	result := SpillResult{Storage: make([]Liquid, n)}
	var nonempty, pending []uint64
	for i, p := range e.plans {
		if !validLiquid(before[i]) || !validLiquid(localIn[i]) ||
			evap[i].RequestedKg < 0 || evap[i].CoolingGrantJ.High < 0 {
			return SpillResult{}, fmt.Errorf("runoff: invalid opening water or evaporation at %d", p.NodeID)
		}
		after, receipt, err := evaporatePond(p, before[i], evap[i])
		if err != nil {
			return SpillResult{}, err
		}
		if receipt.RequestedKg != 0 {
			if result.Evaporation == nil {
				count := 1
				for _, demand := range evap[i+1:] {
					if demand.RequestedKg != 0 {
						count++
					}
				}
				result.Evaporation = make([]EvaporationReceipt, 0, count)
			}
			result.Evaporation = append(result.Evaporation, receipt)
		}
		result.Storage[i], err = addLiquid(after, localIn[i])
		if err != nil {
			return SpillResult{}, err
		}
		if result.Storage[i].Kg > 0 {
			if nonempty == nil {
				nonempty = make([]uint64, (n-1)/64+1)
			}
			nonempty[i/64] |= uint64(1) << (i % 64)
		}
	}
	if e.surface != nil {
		return e.advanceWaterSurface(result, nonempty, accept)
	}
	// A checked empty liquid pool cannot send. Select all actual senders before
	// splitting any source, then retain the original source-index order.
	transferCount := 0
	for wordIndex, word := range nonempty {
		for word != 0 {
			bit := bits.TrailingZeros64(word)
			word &^= uint64(1) << bit
			i := wordIndex*64 + bit
			p := e.plans[i]
			if p.Next == nil || (p.Next.Kind == MarineReceiver && !accept(p)) {
				continue
			}
			if overflowAbove(result.Storage[i].Kg, p.SpillAtKg) == 0 {
				continue
			}
			if pending == nil {
				pending = make([]uint64, (n-1)/64+1)
			}
			pending[wordIndex] |= uint64(1) << bit
			transferCount++
		}
	}
	if transferCount != 0 {
		result.Transfers = make([]SpillReceipt, 0, transferCount)
	}
	for wordIndex, word := range pending {
		pending[wordIndex] = 0
		for word != 0 {
			bit := bits.TrailingZeros64(word)
			word &^= uint64(1) << bit
			i := wordIndex*64 + bit
			p := e.plans[i]
			opening := result.Storage[i]
			excess := overflowAbove(opening.Kg, p.SpillAtKg)
			left, parcel, err := splitLiquid(opening, excess)
			if err != nil {
				return SpillResult{}, err
			}
			result.Storage[i] = left
			if left.Kg == 0 {
				nonempty[wordIndex] &^= uint64(1) << bit
			}
			result.Transfers = append(result.Transfers, SpillReceipt{FromSurfaceID: p.NodeID, To: *p.Next, Parcel: parcel})
		}
	}
	// Every source has already been quoted. Incoming stock is never added to
	// the sender set of this same day, including an earlier-index receiver.
	for _, transfer := range result.Transfers {
		if transfer.To.Kind != SurfaceReceiver {
			continue
		}
		i := e.index[transfer.To.NodeID]
		result.Storage[i], err = addLiquid(result.Storage[i], transfer.Parcel)
		if err != nil {
			return SpillResult{}, err
		}
		nonempty[i/64] |= uint64(1) << (i % 64)
	}
	heldCount := 0
	for wordIndex, word := range nonempty {
		for word != 0 {
			bit := bits.TrailingZeros64(word)
			word &^= uint64(1) << bit
			i := wordIndex*64 + bit
			p := e.plans[i]
			mass := result.Storage[i].Kg
			switch {
			case p.Next == nil && mass > 0:
			case p.Next != nil && p.Next.Kind == MarineReceiver && !accept(p):
				if overflowAbove(mass, p.SpillAtKg) == 0 {
					continue
				}
			default:
				continue
			}
			if pending == nil {
				pending = make([]uint64, (n-1)/64+1)
			}
			pending[wordIndex] |= uint64(1) << bit
			heldCount++
		}
	}
	if heldCount != 0 {
		result.HeldLiquid = make([]HeldLiquid, 0, heldCount)
	}
	for wordIndex, word := range pending {
		for word != 0 {
			bit := bits.TrailingZeros64(word)
			word &^= uint64(1) << bit
			i := wordIndex*64 + bit
			p := e.plans[i]
			if p.Next == nil {
				result.HeldLiquid = append(result.HeldLiquid, HeldLiquid{NodeID: p.NodeID, Kg: result.Storage[i].Kg, Reason: "outlet-unproved"})
			} else {
				excess := overflowAbove(result.Storage[i].Kg, p.SpillAtKg)
				result.HeldLiquid = append(result.HeldLiquid, HeldLiquid{NodeID: p.NodeID, Kg: excess, Reason: "marine-recipient-unconfirmed"})
			}
		}
	}
	return result, nil
}

func overflowAbove(kg int64, capacity *big.Int) int64 {
	if capacity == nil || !capacity.IsInt64() {
		return 0
	}
	return max(0, kg-capacity.Int64())
}

func marineRegistry(acceptingWet []Receiver) (map[Receiver]bool, error) {
	result := make(map[Receiver]bool, len(acceptingWet))
	nodes := make(map[int]bool, len(acceptingWet))
	for _, receiver := range acceptingWet {
		if receiver.Kind != MarineReceiver || receiver.NodeID < 0 || receiver.BasinID < 0 || nodes[receiver.NodeID] {
			return nil, fmt.Errorf("runoff: invalid or duplicate active wet recipient")
		}
		nodes[receiver.NodeID] = true
		result[receiver] = true
	}
	return result, nil
}

func (e *SpillEngine) checkAcyclic() error {
	degree := make([]int, len(e.plans))
	next := make([]int, len(e.plans))
	for i, p := range e.plans {
		next[i] = -1
		if p.Next != nil && p.Next.Kind == SurfaceReceiver {
			destination, ok := e.index[p.Next.NodeID]
			if !ok {
				return fmt.Errorf("runoff: missing certified surface recipient %d", p.Next.NodeID)
			}
			degree[destination]++
			next[i] = destination
		}
	}
	queue := make([]int, 0, len(e.plans))
	for i, indegree := range degree {
		if indegree == 0 {
			queue = append(queue, i)
		}
	}
	for i := 0; i < len(queue); i++ {
		if destination := next[queue[i]]; destination >= 0 {
			degree[destination]--
			if degree[destination] == 0 {
				queue = append(queue, destination)
			}
		}
	}
	if len(queue) != len(e.plans) {
		return fmt.Errorf("runoff: cyclic spill plans must resolve their common depression")
	}
	return nil
}

func validLiquid(stock Liquid) bool {
	return stock.Kg >= 0 && (stock.Kg > 0 || stock.SensibleJ == (model.WideJ{}))
}

func addLiquid(a, b Liquid) (Liquid, error) {
	if b.Kg > math.MaxInt64-a.Kg {
		return Liquid{}, fmt.Errorf("runoff: kg overflow")
	}
	heat, err := model.AddWideJ(a.SensibleJ, b.SensibleJ)
	return Liquid{Kg: a.Kg + b.Kg, SensibleJ: heat}, err
}

func splitLiquid(stock Liquid, kg int64) (remaining, parcel Liquid, err error) {
	if !validLiquid(stock) || kg < 0 || kg > stock.Kg {
		return Liquid{}, Liquid{}, fmt.Errorf("runoff: invalid liquid split")
	}
	if kg == 0 {
		return stock, Liquid{}, nil
	}
	if kg == stock.Kg {
		return Liquid{}, stock, nil
	}
	if stock.SensibleJ == (model.WideJ{}) {
		return Liquid{Kg: stock.Kg - kg}, Liquid{Kg: kg}, nil
	}
	total := stock.SensibleJ.BigInt()
	parcelJ := liquidShare(total, kg, stock.Kg)
	taken, err := model.WideJFromBig(parcelJ)
	if err != nil {
		return Liquid{}, Liquid{}, err
	}
	left, err := model.WideJFromBig(total.Sub(total, parcelJ))
	if err != nil {
		return Liquid{}, Liquid{}, err
	}
	return Liquid{Kg: stock.Kg - kg, SensibleJ: left}, Liquid{Kg: kg, SensibleJ: taken}, nil
}

// Rounding a parcel toward zero leaves all residual sensible joules in the
// physical remainder, with the final joule following its
// last kilogram rather than being re-created at reception.
func liquidShare(total *big.Int, mass, whole int64) *big.Int {
	share := new(big.Int).Mul(total, big.NewInt(mass))
	return share.Quo(share, big.NewInt(whole))
}

func evaporatePond(plan SpillPlan, stock Liquid, d EvaporationDemand) (Liquid, EvaporationReceipt, error) {
	receipt := EvaporationReceipt{NodeID: plan.NodeID, RequestedKg: d.RequestedKg, UnmetKg: d.RequestedKg}
	if !plan.MayEvaporate || stock.Kg == 0 || d.RequestedKg == 0 {
		return stock, receipt, nil
	}
	total := stock.SensibleJ.BigInt()
	vaporization := big.NewInt(model.VaporizationJPerKg)
	allAsVapor := new(big.Int).Mul(big.NewInt(stock.Kg), vaporization)
	if total.Cmp(allAsVapor) >= 0 {
		return Liquid{}, EvaporationReceipt{}, fmt.Errorf("runoff: pond sensible heat is not compatible with a liquid reservoir")
	}
	grant := d.CoolingGrantJ.BigInt()
	lo, hi := int64(0), min(stock.Kg, d.RequestedKg)
	for lo < hi {
		amount := lo + (hi-lo)/2 + (hi-lo)%2
		cost := new(big.Int).Mul(big.NewInt(amount), vaporization)
		cost.Sub(cost, liquidShare(total, amount, stock.Kg))
		if cost.Cmp(grant) <= 0 {
			lo = amount
		} else {
			hi = amount - 1
		}
	}
	left, parcel, err := splitLiquid(stock, lo)
	if err != nil {
		return Liquid{}, EvaporationReceipt{}, err
	}
	receipt.LiquidParcel, receipt.UnmetKg = parcel, d.RequestedKg-lo
	vapor := new(big.Int).Mul(big.NewInt(lo), vaporization)
	receipt.VaporEnthalpyJ, err = model.WideJFromBig(vapor)
	if err != nil {
		return Liquid{}, EvaporationReceipt{}, err
	}
	receipt.CoolingSpentJ, err = model.WideJFromBig(vapor.Sub(vapor, parcel.SensibleJ.BigInt()))
	return left, receipt, err
}
