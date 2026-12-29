package runoff

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

// QuoteOpeningEvaporation returns only the part of the zero-local-inflow
// proposal that the native physical prepare actually consumes. An envelope
// proof below can exclude all later materialization failures. Otherwise it
// performs the exact full proposal, keeping the original checks and errors.
// The separate proposal with real local inflow is always a full OfferMarine.
func (e *SpillEngine) QuoteOpeningEvaporation(cut string, before []Liquid, demands []EvaporationDemand,
	routes []MarineBinding, heads []MarineHead) ([]EvaporationReceipt, error) {
	allowed, err := marineOutward(e.index, routes, heads, e.validMarineBinding)
	if err != nil {
		return nil, err
	}
	if len(before) != len(e.plans) || len(demands) != len(e.plans) || cut == "" {
		return e.fullOpeningEvaporation(cut, before, demands, allowed)
	}
	var totalKg int64
	var totalAbsJ model.WideJ
	var receipts []EvaporationReceipt
	for i, plan := range e.plans {
		stock, demand := before[i], demands[i]
		if !validLiquid(stock) || demand.RequestedKg < 0 || demand.CoolingGrantJ.High < 0 {
			return nil, fmt.Errorf("runoff: invalid opening water or evaporation at %d", plan.NodeID)
		}
		if stock.Kg > math.MaxInt64-totalKg {
			return e.fullOpeningEvaporation(cut, before, demands, allowed)
		}
		totalKg += stock.Kg
		magnitude := stock.SensibleJ
		if magnitude != (model.WideJ{}) {
			if magnitude.High < 0 {
				magnitude, err = model.NegateWideJ(magnitude)
				if err != nil {
					return e.fullOpeningEvaporation(cut, before, demands, allowed)
				}
			}
			totalAbsJ, err = model.AddWideJ(totalAbsJ, magnitude)
			if err != nil {
				return e.fullOpeningEvaporation(cut, before, demands, allowed)
			}
		}
		if demand.RequestedKg == 0 {
			continue
		}
		_, receipt, err := evaporatePond(plan, stock, demand)
		if err != nil {
			return nil, err
		}
		receipts = append(receipts, receipt)
	}
	// Every split rounds toward zero, so both shares have the original sign and
	// conservatively partition absolute heat. Evaporation only takes one share.
	// The synchronous outgoing pass and the subsequent receiving pass never
	// count one parcel twice in a holding. The checked totals therefore bound
	// every kg/int128 J addition, even if several surface sources flow to one
	// receiver. The validated route map already guarantees each allowed marine
	// posting matches the exact same plan outlet. None of the transferred or
	// held parcels are returned by an opening-only quote.
	return receipts, nil
}

func (e *SpillEngine) fullOpeningEvaporation(cut string, before []Liquid, demands []EvaporationDemand,
	allowed map[int]MarineBinding) ([]EvaporationReceipt, error) {
	result, err := e.advance(before, make([]Liquid, len(e.plans)), demands, func(plan SpillPlan) bool {
		_, accepted := allowed[plan.NodeID]
		return accepted
	})
	if err != nil {
		return nil, err
	}
	offer, err := newMarineOffer(cut, e.index, result, allowed)
	if err != nil {
		return nil, err
	}
	return offer.Evaporation(), nil
}
