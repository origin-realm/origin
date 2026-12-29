package earth

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

type v3IceFedDayRow struct {
	OpeningKg                   string `json:"opening_kg"`
	NewInKg                     string `json:"new_in_kg"`
	TransferInKg                string `json:"transfer_in_kg"`
	HandedToSeaRouteKg          string `json:"handed_to_sea_route_kg"`
	AcceptedOceanKg             string `json:"accepted_ocean_kg"`
	ReturnedToOriginalBarePitKg string `json:"returned_to_original_bare_pit_kg"`
	ClosingKg                   string `json:"closing_kg"`
	ClosingOnSeaRouteKg         string `json:"closing_on_sea_route_kg"`
	ClosingOnOriginalPitRouteKg string `json:"closing_on_original_pit_route_kg"`
}

type v3IceFedAmounts struct {
	opening, fresh, transferIn, handed, accepted, toBarePit, onSeaRoute, onPitRoute big.Int
}

// Only actual paid boundary faces affect these original catchments. A land
// handoff into an ocean-going route is not a wet credit, and a handoff into
// the original bare catchment does not imply it reached its terminal today.
func (x *v3DeliveryIndex) recordIceFedTransfer(sums map[string]*v3IceFedAmounts, from, to int, kg *big.Int) error {
	source, target := x.iceFed[from], x.iceFed[to]
	if source == target {
		return nil
	}
	if source == "" {
		sums[target].transferIn.Add(&sums[target].transferIn, kg)
		return nil
	}
	if target != "" {
		return fmt.Errorf("runoff delivery: original ice catchments cannot hand water to one another")
	}
	ledger := sums[source]
	if x.paths[to].target == v3CertifiedOpen {
		ledger.handed.Add(&ledger.handed, kg)
		return nil
	}
	basin := x.drainage.nodes[to].basin
	if int(x.iceBins[to])%len(iceRunoffSurfaces) != 0 || basin < 0 || x.drainage.basins[basin] != "modern-endo-hybas-"+source {
		return fmt.Errorf("runoff delivery: ice catchment %s transferred outside its original bare pit or certified open route", source)
	}
	ledger.toBarePit.Add(&ledger.toBarePit, kg)
	return nil
}

func (x *v3DeliveryIndex) iceFedDay(before, after v3.State, local []runoff.Liquid, sums map[string]*v3IceFedAmounts) (map[string]v3IceFedDayRow, error) {
	var word big.Int
	for i, pit := range x.iceFed {
		s := sums[pit]
		s.opening.Add(&s.opening, word.SetInt64(before.Runoff[i].Kg))
		s.fresh.Add(&s.fresh, word.SetInt64(local[i].Kg))
		closeKg := word.SetInt64(after.Runoff[i].Kg)
		if x.paths[i].target == v3CertifiedOpen {
			s.onSeaRoute.Add(&s.onSeaRoute, closeKg)
		} else {
			s.onPitRoute.Add(&s.onPitRoute, closeKg)
		}
	}
	proof := make(map[string]v3IceFedDayRow, len(sums))
	for pit, s := range sums {
		var closing big.Int
		closing.Add(&s.onSeaRoute, &s.onPitRoute)
		word.Add(&s.opening, &s.fresh).Add(&word, &s.transferIn).Sub(&word, &s.handed).Sub(&word, &s.accepted).Sub(&word, &s.toBarePit)
		if word.Cmp(&closing) != 0 {
			return nil, fmt.Errorf("runoff delivery: original ice catchment %s does not close", pit)
		}
		proof[pit] = v3IceFedDayRow{OpeningKg: s.opening.String(), NewInKg: s.fresh.String(), TransferInKg: s.transferIn.String(),
			HandedToSeaRouteKg: s.handed.String(), AcceptedOceanKg: s.accepted.String(), ReturnedToOriginalBarePitKg: s.toBarePit.String(),
			ClosingKg: closing.String(), ClosingOnSeaRouteKg: s.onSeaRoute.String(), ClosingOnOriginalPitRouteKg: s.onPitRoute.String()}
	}
	return proof, nil
}
