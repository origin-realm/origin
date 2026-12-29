package earth

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"strconv"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

const v3DeliveryDaySchema = "origin.earth.runoff-delivery-day/1"
const v3DeliveryNativeKey = "water.runoff_delivery_day_sha256"

type v3DeliveryTarget uint8

const (
	v3NotMarine v3DeliveryTarget = iota
	v3CertifiedOpen
	v3Mediterranean
	v3BlackSea
	v3DeliveryTargetCount
)

var v3DeliveryTargetNames = [v3DeliveryTargetCount]string{"", "certified_open", "local_marine_562", "local_marine_612"}

func v3ClosedSeaTarget(basin int) v3DeliveryTarget {
	switch basin {
	case 562:
		return v3Mediterranean
	case 612:
		return v3BlackSea
	default:
		return v3NotMarine
	}
}

type v3DeliveryPath struct {
	hops           int32
	target         v3DeliveryTarget
	unknownSurface runoff.TerrainSurface
}

type v3DeliveryIndex struct {
	drainage *v3DrainageIndex
	paths    []v3DeliveryPath
	wet      [v3DeliveryTargetCount][]int
	wetCount int
	iceBins  []uint8        // present only for the annual ice table; location, not parcel provenance
	iceFed   map[int]string // original ice-domain membership, not current destination
}

func indexV3DrainageDelivery(d *v3DrainageIndex, b runoff.RunoffBinding, wet []wetstep.Support, cut v3.State) (*v3DeliveryIndex, error) {
	if d == nil {
		return nil, nil
	}
	nodes := b.Graph.Nodes
	if len(nodes) != len(d.nodes) || len(nodes) != len(cut.Runoff) || len(wet) != len(cut.Wet.Nodes) {
		return nil, fmt.Errorf("runoff delivery: unbound cut geometry or stock")
	}
	x := &v3DeliveryIndex{drainage: d, paths: make([]v3DeliveryPath, len(nodes)), wetCount: len(wet)}
	if b.Drainage.IceSurfaceRouting() {
		x.iceBins = make([]uint8, len(nodes))
	}
	for i, s := range wet {
		if target := v3ClosedSeaTarget(s.SourceBasin); target != v3NotMarine && s.Class == wetstep.UnknownClosed {
			x.wet[target] = append(x.wet[target], i)
		}
	}
	for i, node := range nodes {
		a, _ := b.Drainage.At(node.MeshID) // the drainage index has validated all source IDs
		if pit := b.Drainage.IceRedirectDomain(node.MeshID); pit != "" {
			if a.Kind != runoff.DrainageExternal && (a.Kind != runoff.DrainageEndorheic || a.DestinationID != "modern-endo-hybas-"+pit) {
				return nil, fmt.Errorf("runoff delivery: original ice catchment %s lost its original pit or certified ocean tail", pit)
			}
			if x.iceFed == nil {
				x.iceFed = make(map[int]string)
			}
			x.iceFed[i] = pit
		}
		if x.iceBins != nil {
			x.iceBins[i] = iceSurfaceStockBin(a)
		}
		if a.Kind == runoff.DrainageUnknown {
			if a.Surface < runoff.BareLandSurface || a.Surface > runoff.ShelfTopSurface {
				return nil, fmt.Errorf("runoff delivery: unbound unknown surface at %d", node.ID)
			}
			x.paths[i].unknownSurface = a.Surface
		}
		if a.Kind != runoff.DrainageExternal && a.Kind != runoff.DrainageLocalMarineClosed {
			continue
		}
		if a.StepsToDestination < 1 || a.StepsToDestination > math.MaxInt32 || a.WetNodeID < 0 || a.WetNodeID >= len(wet) ||
			wet[a.WetNodeID].SourceBasin != a.WetBasinID || node.CapacityKg == nil || node.CapacityKg.Sign() != 0 ||
			node.MayEvaporate {
			return nil, fmt.Errorf("runoff delivery: unbound wet target at %d", node.ID)
		}
		// A fixed route has no pre-existing D0 stock, but a later ACK can
		// contain actual parcels awaiting their next daily movement.
		if cut.Day == 0 && cut.Runoff[i] != (runoff.Liquid{}) {
			return nil, fmt.Errorf("runoff delivery: nonempty D0 fixed route at %d", node.ID)
		}
		var target v3DeliveryTarget
		switch {
		case a.Kind == runoff.DrainageExternal && wet[a.WetNodeID].Class == wetstep.CertifiedOpen:
			target = v3CertifiedOpen
		case a.Kind == runoff.DrainageLocalMarineClosed && wet[a.WetNodeID].Class == wetstep.UnknownClosed:
			target = v3ClosedSeaTarget(a.WetBasinID)
		}
		if target == v3NotMarine {
			return nil, fmt.Errorf("runoff delivery: unauthorized marine target for %d", node.ID)
		}
		x.paths[i] = v3DeliveryPath{hops: int32(a.StepsToDestination), target: target}
	}
	return x, nil
}

type v3DeliveryDay struct {
	Schema                 string                                        `json:"schema"`
	Day                    int                                           `json:"day"`
	DrainageManifestSHA256 string                                        `json:"drainage_manifest_sha256"`
	OpeningStateSHA256     string                                        `json:"opening_state_sha256"`
	ClosingStateSHA256     string                                        `json:"closing_state_sha256"`
	Targets                map[string]v3DeliveryDayRow                   `json:"targets"`
	UnknownBySurface       map[string]v3UnknownDayRow                    `json:"unknown_by_surface"`
	IceSurfaceRunoff       map[string]map[string]v3IceSurfaceDayRow      `json:"ice_surface_runoff,omitempty"`
	IceSurfaceTransfers    map[string]map[string]v3IceSurfaceTransferRow `json:"ice_surface_transfers,omitempty"`
	IceFedRedirect         map[string]v3IceFedDayRow                     `json:"ice_fed_redirect,omitempty"`
}

type v3UnknownDayRow struct {
	OpeningKg     string `json:"opening_kg"`
	NewInKg       string `json:"new_in_kg"`
	TransferInKg  string `json:"transfer_in_kg"`
	TransferOutKg string `json:"transfer_out_kg"`
	EvaporationKg string `json:"evaporation_kg"`
	ClosingKg     string `json:"closing_kg"`
}

type v3UnknownAmounts struct {
	opening, input, transferIn, transferOut, evaporation, closing big.Int
}

type v3UnknownSurfaces [runoff.ShelfTopSurface + 1]v3UnknownAmounts

type v3DeliveryDayRow struct {
	NewInKg                string            `json:"new_in_kg"`
	ExpectedArrivalKgByDay map[string]string `json:"expected_arrival_kg_by_day"`
	AcceptedKg             string            `json:"accepted_kg"`
	OpeningRouteStorageKg  string            `json:"opening_route_storage_kg"`
	RouteStorageKg         string            `json:"route_storage_kg"`
	TerminalStorageKg      string            `json:"terminal_storage_kg"`
	WetOpeningKg           string            `json:"wet_opening_kg,omitempty"`
	WetClosingKg           string            `json:"wet_closing_kg,omitempty"`
}

type v3DeliveryDayAmounts struct {
	input, paid, opening, closing, terminal big.Int
	scheduled                               map[int]*big.Int
}

func (x *v3DeliveryIndex) day(before, after v3.State, trace v3.Trace, previous, receipt model.DayReceipt) (*v3DeliveryDay, error) {
	d := x.drainage
	n := len(x.paths)
	if previous.Day+1 != receipt.Day || int64(previous.Day) != before.Day || int64(receipt.Day) != after.Day ||
		before.RunoffSHA256 != d.runoffSHA || after.RunoffSHA256 != d.runoffSHA ||
		before.Wet.RouteSHA256 != d.wetRouteSHA || after.Wet.RouteSHA256 != d.wetRouteSHA ||
		len(before.Runoff) != n || len(after.Runoff) != n || len(trace.Plan.RunoffIn) != n ||
		len(before.Wet.Nodes) != x.wetCount || len(after.Wet.Nodes) != x.wetCount {
		return nil, fmt.Errorf("runoff delivery: incomplete or different bound D%d trace", receipt.Day)
	}
	var amounts [v3DeliveryTargetCount]v3DeliveryDayAmounts
	var unknown v3UnknownSurfaces
	for target := v3CertifiedOpen; target < v3DeliveryTargetCount; target++ {
		amounts[target].scheduled = make(map[int]*big.Int)
	}
	var word big.Int
	for i, path := range x.paths {
		if path.target == v3NotMarine && path.unknownSurface == runoff.UnknownSurface {
			continue
		}
		opening, closing, input := before.Runoff[i].Kg, after.Runoff[i].Kg, trace.Plan.RunoffIn[i].Kg
		if opening < 0 || closing < 0 || input < 0 {
			return nil, fmt.Errorf("runoff delivery: negative routed water at index %d", i)
		}
		if path.unknownSurface != runoff.UnknownSurface {
			row := &unknown[path.unknownSurface]
			row.opening.Add(&row.opening, word.SetInt64(opening))
			row.closing.Add(&row.closing, word.SetInt64(closing))
			row.input.Add(&row.input, word.SetInt64(input))
			continue
		}
		row := &amounts[path.target]
		row.opening.Add(&row.opening, word.SetInt64(opening))
		row.closing.Add(&row.closing, word.SetInt64(closing))
		if path.hops == 1 {
			row.terminal.Add(&row.terminal, &word)
		}
		if input > 0 {
			row.input.Add(&row.input, word.SetInt64(input))
			due := receipt.Day + int(path.hops) - 1 // new intake takes the first face today
			if row.scheduled[due] == nil {
				row.scheduled[due] = new(big.Int)
			}
			row.scheduled[due].Add(row.scheduled[due], &word)
		}
	}
	if err := x.addAccepted(trace, &amounts, &unknown); err != nil {
		return nil, err
	}
	proof := &v3DeliveryDay{Schema: v3DeliveryDaySchema, Day: receipt.Day, DrainageManifestSHA256: d.sourceSHA,
		OpeningStateSHA256: previous.StateSHA256, ClosingStateSHA256: receipt.StateSHA256, Targets: make(map[string]v3DeliveryDayRow)}
	var iceFed map[string]*v3IceFedAmounts
	if x.iceFed != nil {
		iceFed = make(map[string]*v3IceFedAmounts, 2)
		for _, pit := range x.iceFed {
			if iceFed[pit] == nil {
				iceFed[pit] = &v3IceFedAmounts{}
			}
		}
	}
	if x.iceBins != nil {
		var err error
		proof.IceSurfaceRunoff, proof.IceSurfaceTransfers, err = x.iceSurfaceDay(before, after, trace, iceFed)
		if err != nil {
			return nil, err
		}
	}
	if iceFed != nil {
		var err error
		proof.IceFedRedirect, err = x.iceFedDay(before, after, trace.Plan.RunoffIn, iceFed)
		if err != nil {
			return nil, err
		}
	}
	proof.UnknownBySurface = make(map[string]v3UnknownDayRow, 3)
	for surface, name := range map[runoff.TerrainSurface]string{
		runoff.BareLandSurface: "bare_land", runoff.GroundedIceSurface: "grounded_ice", runoff.ShelfTopSurface: "shelf_top",
	} {
		row := &unknown[surface]
		word.Add(&row.opening, &row.input).Add(&word, &row.transferIn).Sub(&word, &row.transferOut).Sub(&word, &row.evaporation)
		if word.Cmp(&row.closing) != 0 {
			return nil, fmt.Errorf("runoff delivery: unexplained D%d unknown %s stock", receipt.Day, name)
		}
		proof.UnknownBySurface[name] = v3UnknownDayRow{OpeningKg: row.opening.String(), NewInKg: row.input.String(),
			TransferInKg: row.transferIn.String(), TransferOutKg: row.transferOut.String(), EvaporationKg: row.evaporation.String(), ClosingKg: row.closing.String()}
	}
	for target := v3CertifiedOpen; target < v3DeliveryTargetCount; target++ {
		row := &amounts[target]
		word.Add(&row.opening, &row.input).Sub(&word, &row.paid)
		if word.Cmp(&row.closing) != 0 {
			return nil, fmt.Errorf("runoff delivery: unexplained D%d %s route stock", receipt.Day, v3DeliveryTargetNames[target])
		}
		out := v3DeliveryDayRow{NewInKg: row.input.String(), AcceptedKg: row.paid.String(), OpeningRouteStorageKg: row.opening.String(),
			RouteStorageKg: row.closing.String(), TerminalStorageKg: row.terminal.String(), ExpectedArrivalKgByDay: make(map[string]string, len(row.scheduled))}
		for day, kg := range row.scheduled {
			out.ExpectedArrivalKgByDay[strconv.Itoa(day)] = kg.String()
		}
		if len(x.wet[target]) != 0 {
			out.WetOpeningKg = v3DeliveryWetStock(before.Wet.Nodes, x.wet[target])
			out.WetClosingKg = v3DeliveryWetStock(after.Wet.Nodes, x.wet[target])
		}
		proof.Targets[v3DeliveryTargetNames[target]] = out
	}
	return proof, nil
}

func (x *v3DeliveryIndex) addAccepted(trace v3.Trace, totals *[v3DeliveryTargetCount]v3DeliveryDayAmounts, unknown *v3UnknownSurfaces) error {
	d := x.drainage
	var word big.Int
	for _, e := range trace.RunoffOpeningEvap {
		i, ok := d.byID[e.NodeID]
		if !ok || (x.paths[i].target != v3NotMarine && !v3UnpaidRunoffQuote(e)) {
			return fmt.Errorf("runoff delivery: unproved evaporation in a routed pool")
		}
		if layer := x.paths[i].unknownSurface; layer != runoff.UnknownSurface {
			row := &unknown[layer]
			row.evaporation.Add(&row.evaporation, word.SetInt64(e.LiquidParcel.Kg))
		}
	}
	// The independent full-day audit has already reconstructed the exact D4
	// faces, parcel and sill. Here attribute only actual paired marine payments.
	accepted := make(map[int]wetstep.Posting)
	for _, ack := range trace.Wet.Postings {
		if !ack.Accepted || (ack.Kind != wetstep.Runoff && ack.Kind != wetstep.ShelfDrain) {
			continue
		}
		if _, duplicate := accepted[ack.SourceSurfaceID]; duplicate {
			return fmt.Errorf("runoff delivery: duplicate paid wet credit at %d", ack.SourceSurfaceID)
		}
		accepted[ack.SourceSurfaceID] = ack.Posting
	}
	for _, paid := range trace.Runoff.Transfers {
		i, ok := d.byID[paid.FromSurfaceID]
		if !ok || paid.Parcel.Kg <= 0 {
			return fmt.Errorf("runoff delivery: unidentified transfer source %d", paid.FromSurfaceID)
		}
		path := x.paths[i]
		if paid.To.Kind == runoff.SurfaceReceiver {
			j, ok := d.byID[paid.To.NodeID]
			if !ok || x.paths[j].target != path.target || (path.target != v3NotMarine && path.hops != x.paths[j].hops+1) {
				return fmt.Errorf("runoff delivery: transfer without proved source or distance at %d", paid.FromSurfaceID)
			}
			from, to := path.unknownSurface, x.paths[j].unknownSurface
			if (from == runoff.UnknownSurface) != (to == runoff.UnknownSurface) {
				return fmt.Errorf("runoff delivery: transfer crossed the unknown destination boundary at %d", paid.FromSurfaceID)
			}
			if from != to {
				kg := word.SetInt64(paid.Parcel.Kg)
				unknown[from].transferOut.Add(&unknown[from].transferOut, kg)
				unknown[to].transferIn.Add(&unknown[to].transferIn, kg)
			}
			continue
		}
		ack, credited := accepted[paid.FromSurfaceID]
		local := path.target == v3Mediterranean || path.target == v3BlackSea
		if !credited || paid.To.Kind != runoff.MarineReceiver || path.hops != 1 || ack.Node != paid.To.NodeID ||
			(local && (v3ClosedSeaTarget(paid.To.BasinID) != path.target || ack.Kind != wetstep.Runoff)) ||
			ack.LocalRunoffOnly != local || ack.LiquidKg != paid.Parcel.Kg || ack.LiquidSensibleJ != paid.Parcel.SensibleJ ||
			ack.CounterpartHIntoNodeJ != paid.Parcel.SensibleJ {
			return fmt.Errorf("runoff delivery: no exact wet credit for %d", paid.FromSurfaceID)
		}
		row := &totals[path.target]
		row.paid.Add(&row.paid, word.SetInt64(paid.Parcel.Kg))
		delete(accepted, paid.FromSurfaceID)
	}
	if len(accepted) != 0 {
		return fmt.Errorf("runoff delivery: wet credit without a terrain debit")
	}
	return nil
}

func v3DeliveryWetStock(stocks []wetstep.NodeStock, indices []int) string {
	var total, word big.Int
	for _, i := range indices {
		n := &stocks[i]
		for _, kg := range [...]int64{n.Column.LiquidKg, n.Column.IceKg, n.FloatingSnowKg, n.DetachedSnowKg, n.IcebergKg} {
			total.Add(&total, word.SetInt64(kg))
		}
	}
	return total.String()
}

func (p *v3DeliveryDay) digest() (string, error) {
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	var value map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&value); err != nil {
		return "", err
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

type v3DeliveryObservation struct {
	DayProof *v3DeliveryDay `json:"day_proof"`
	ToDate   v3DeliveryCut  `json:"to_date"`
}

type v3DeliveryCut struct {
	Through int                         `json:"through"`
	Targets map[string]v3DeliveryCutRow `json:"targets"`
}

type v3DeliveryCutRow struct {
	CumulativeNewKg      string `json:"cumulative_new_kg"`
	CumulativeDueKg      string `json:"cumulative_due_kg"`
	CumulativeAcceptedKg string `json:"cumulative_accepted_kg"`
	ExpectedInTransitKg  string `json:"expected_in_transit_kg"`
	ActualInTransitKg    string `json:"actual_in_transit_kg"`
	OverdueKg            string `json:"overdue_kg"`
	WetNetKg             string `json:"wet_net_kg,omitempty"` // from D0, not the sum of runoff payments
	WetYearNetKg         string `json:"wet_year_net_kg,omitempty"`
}

type v3DeliveryToDate struct {
	day      int
	stateSHA string
	targets  [v3DeliveryTargetCount]v3DeliveryTargetHistory
}

type v3DeliveryTargetHistory struct {
	planned, due, accepted  big.Int
	scheduled               map[int]*big.Int
	routeStorage            string
	D0Wet, yearWet, lastWet string
}

// Append only an ACKed native day. This tracks cumulative delivery debt, not
// per-parcel FIFO: delayed/refused water may mix with subsequent collections.
func (c *v3DeliveryToDate) append(day *v3DeliveryDay) (v3DeliveryCut, error) {
	if day.Day != c.day+1 || (c.day > 0 && day.OpeningStateSHA256 != c.stateSHA) {
		return v3DeliveryCut{}, fmt.Errorf("runoff delivery: missing or detached day %d", day.Day)
	}
	out := v3DeliveryCut{Through: day.Day, Targets: make(map[string]v3DeliveryCutRow)}
	for t := v3CertifiedOpen; t < v3DeliveryTargetCount; t++ {
		name := v3DeliveryTargetNames[t]
		row, ok := day.Targets[name]
		if !ok {
			return v3DeliveryCut{}, fmt.Errorf("runoff delivery: missing %s at D%d", name, day.Day)
		}
		summary, err := c.targets[t].append(day.Day, row)
		if err != nil {
			return v3DeliveryCut{}, fmt.Errorf("runoff delivery: D%d %s: %w", day.Day, name, err)
		}
		out.Targets[name] = summary
	}
	c.day, c.stateSHA = day.Day, day.ClosingStateSHA256
	return out, nil
}

func (t *v3DeliveryTargetHistory) append(day int, row v3DeliveryDayRow) (v3DeliveryCutRow, error) {
	if day == 1 {
		t.scheduled = make(map[int]*big.Int)
		t.routeStorage, t.lastWet, t.D0Wet = "0", row.WetOpeningKg, row.WetOpeningKg
	}
	if row.OpeningRouteStorageKg != t.routeStorage || row.WetOpeningKg != t.lastWet || (row.WetOpeningKg == "") != (row.WetClosingKg == "") {
		return v3DeliveryCutRow{}, fmt.Errorf("opening water does not match the previous stock")
	}
	var newIn, paid, word, scheduled, expected, overdue big.Int
	if _, ok := newIn.SetString(row.NewInKg, 10); !ok || newIn.Sign() < 0 {
		return v3DeliveryCutRow{}, fmt.Errorf("invalid newly admitted water")
	}
	if _, ok := paid.SetString(row.AcceptedKg, 10); !ok || paid.Sign() < 0 {
		return v3DeliveryCutRow{}, fmt.Errorf("invalid actual water payment")
	}
	for key, kg := range row.ExpectedArrivalKgByDay {
		due, err := strconv.Atoi(key)
		if _, ok := word.SetString(kg, 10); !ok || err != nil || due < day || word.Sign() <= 0 {
			return v3DeliveryCutRow{}, fmt.Errorf("invalid arrival schedule")
		}
		if t.scheduled[due] == nil {
			t.scheduled[due] = new(big.Int)
		}
		t.scheduled[due].Add(t.scheduled[due], &word)
		scheduled.Add(&scheduled, &word)
	}
	if scheduled.Cmp(&newIn) != 0 {
		return v3DeliveryCutRow{}, fmt.Errorf("new water does not match its arrival schedule")
	}
	if today := t.scheduled[day]; today != nil {
		t.due.Add(&t.due, today)
		delete(t.scheduled, day)
	}
	t.planned.Add(&t.planned, &newIn)
	t.accepted.Add(&t.accepted, &paid)
	if overdue.Sub(&t.due, &t.accepted).Sign() < 0 {
		return v3DeliveryCutRow{}, fmt.Errorf("actual payment exceeds all water due to date")
	}
	if _, ok := word.SetString(row.RouteStorageKg, 10); !ok || word.Cmp(expected.Sub(&t.planned, &t.accepted)) != 0 {
		return v3DeliveryCutRow{}, fmt.Errorf("actual stock differs from cumulative water input minus payment")
	}
	result := v3DeliveryCutRow{CumulativeNewKg: t.planned.String(), CumulativeDueKg: t.due.String(), CumulativeAcceptedKg: t.accepted.String(),
		ExpectedInTransitKg: expected.Sub(&t.planned, &t.due).String(), ActualInTransitKg: row.RouteStorageKg, OverdueKg: overdue.String()}
	if row.WetClosingKg != "" {
		if (day-1)%365 == 0 {
			t.yearWet = row.WetOpeningKg
		}
		var closeWet, openWet big.Int
		if _, ok := closeWet.SetString(row.WetClosingKg, 10); !ok || closeWet.Sign() < 0 {
			return v3DeliveryCutRow{}, fmt.Errorf("invalid closing water body stock")
		}
		if _, ok := openWet.SetString(t.D0Wet, 10); !ok || openWet.Sign() < 0 {
			return v3DeliveryCutRow{}, fmt.Errorf("invalid D0 water body stock")
		}
		result.WetNetKg = word.Sub(&closeWet, &openWet).String()
		if _, ok := openWet.SetString(t.yearWet, 10); !ok || openWet.Sign() < 0 {
			return v3DeliveryCutRow{}, fmt.Errorf("invalid annual opening water body stock")
		}
		result.WetYearNetKg = word.Sub(&closeWet, &openWet).String()
	}
	t.routeStorage, t.lastWet = row.RouteStorageKg, row.WetClosingKg
	return result, nil
}
