package earth

import (
	"fmt"
	"math/big"
	"strconv"

	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

var iceRunoffDestinations = [...]string{"certified_open", "local_marine_562", "local_marine_612", "endorheic", "unknown"}
var iceRunoffSurfaces = [...]string{"bare_land", "grounded_ice", "shelf_top"}

type v3IceSurfaceDayRow struct {
	v3UnknownDayRow
	AcceptedKg string `json:"accepted_kg"`
}

type v3IceSurfaceTransferRow struct {
	LiquidKg      string `json:"liquid_kg"`
	SensibleJ     string `json:"sensible_j"`
	TransferCount string `json:"transfer_count"`
}

func iceSurfaceStockBin(a runoff.DrainageAssignment) uint8 {
	var dest int
	switch a.Kind {
	case runoff.DrainageLocalMarineClosed:
		dest = int(v3ClosedSeaTarget(a.WetBasinID)) - 1
	case runoff.DrainageEndorheic:
		dest = 3
	case runoff.DrainageUnknown:
		dest = 4
	}
	return uint8(dest*len(iceRunoffSurfaces) + int(a.Surface-runoff.BareLandSurface))
}

// Describe stock at its actual location today, by destination of that node.
// Opening stock, same-day new water and neighboring credits are distinct;
// this does not claim to recover source provenance after mixing.
func (x *v3DeliveryIndex) iceSurfaceDay(before, after v3.State, t v3.Trace, iceFed map[string]*v3IceFedAmounts) (map[string]map[string]v3IceSurfaceDayRow, map[string]map[string]v3IceSurfaceTransferRow, error) {
	const surfaceCount = len(iceRunoffSurfaces)
	var sums [len(iceRunoffDestinations) * len(iceRunoffSurfaces)]struct {
		v3UnknownAmounts
		accepted big.Int
	}
	var transfers [len(iceRunoffDestinations)][surfaceCount][surfaceCount]struct {
		water, heat big.Int
		count       int
	}
	var word big.Int
	for i, bin := range x.iceBins {
		if int(bin) >= len(sums) || min(before.Runoff[i].Kg, t.Plan.RunoffIn[i].Kg, after.Runoff[i].Kg) < 0 {
			return nil, nil, fmt.Errorf("runoff delivery: annual ice route lacks a proved destination or stock")
		}
		s := &sums[bin]
		s.opening.Add(&s.opening, word.SetInt64(before.Runoff[i].Kg))
		s.input.Add(&s.input, word.SetInt64(t.Plan.RunoffIn[i].Kg))
		s.closing.Add(&s.closing, word.SetInt64(after.Runoff[i].Kg))
	}
	for _, e := range t.RunoffOpeningEvap {
		s := &sums[x.iceBins[x.drainage.byID[e.NodeID]]]
		s.evaporation.Add(&s.evaporation, word.SetInt64(e.LiquidParcel.Kg))
	}
	for _, paid := range t.Runoff.Transfers {
		i := x.drainage.byID[paid.FromSurfaceID]
		from := int(x.iceBins[i])
		s := &sums[from]
		kg := word.SetInt64(paid.Parcel.Kg)
		if paid.To.Kind == runoff.MarineReceiver {
			s.accepted.Add(&s.accepted, kg)
			if iceFed != nil {
				if ledger := iceFed[x.iceFed[i]]; ledger != nil {
					ledger.accepted.Add(&ledger.accepted, kg)
				}
			}
			continue
		}
		j := x.drainage.byID[paid.To.NodeID]
		to := int(x.iceBins[j])
		group, fromLayer, toLayer := from/surfaceCount, from%surfaceCount, to%surfaceCount
		if group != to/surfaceCount || (fromLayer == 0 && toLayer != 0) {
			return nil, nil, fmt.Errorf("runoff delivery: annual ice transfer jumps between distinct destinations or puts bare runoff onto ice")
		}
		s.transferOut.Add(&s.transferOut, kg)
		sums[to].transferIn.Add(&sums[to].transferIn, kg)
		actual := &transfers[group][fromLayer][toLayer]
		actual.water.Add(&actual.water, kg)
		actual.heat.Add(&actual.heat, paid.Parcel.SensibleJ.BigInt())
		actual.count++
		if iceFed != nil {
			if err := x.recordIceFedTransfer(iceFed, i, j, kg); err != nil {
				return nil, nil, err
			}
		}
	}
	rows := make(map[string]map[string]v3IceSurfaceDayRow, len(iceRunoffDestinations))
	directions := make(map[string]map[string]v3IceSurfaceTransferRow, len(iceRunoffDestinations))
	for i, dest := range iceRunoffDestinations {
		rows[dest] = make(map[string]v3IceSurfaceDayRow, surfaceCount)
		directions[dest] = make(map[string]v3IceSurfaceTransferRow, surfaceCount*surfaceCount)
		for j, surface := range iceRunoffSurfaces {
			s := &sums[i*surfaceCount+j]
			word.Add(&s.opening, &s.input).Add(&word, &s.transferIn).Sub(&word, &s.transferOut).Sub(&word, &s.evaporation).Sub(&word, &s.accepted)
			if word.Cmp(&s.closing) != 0 {
				return nil, nil, fmt.Errorf("runoff delivery: annual ice destination %s / %s stock does not close", dest, surface)
			}
			rows[dest][surface] = v3IceSurfaceDayRow{v3UnknownDayRow{OpeningKg: s.opening.String(), NewInKg: s.input.String(),
				TransferInKg: s.transferIn.String(), TransferOutKg: s.transferOut.String(), EvaporationKg: s.evaporation.String(), ClosingKg: s.closing.String()}, s.accepted.String()}
			for k, receiver := range iceRunoffSurfaces {
				moved := &transfers[i][j][k]
				directions[dest][surface+"_to_"+receiver] = v3IceSurfaceTransferRow{moved.water.String(), moved.heat.String(), strconv.Itoa(moved.count)}
			}
		}
	}
	return rows, directions, nil
}
