package v3

import (
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// ComputeDetailed produces one atomic, unpublished candidate day. Only the
// native host can adopt it, with the same opening cut and one ManagedRun ACK.
// It never adopts QuoteSources.Nodes or a parent projection as marine state.
func ComputeDetailed(layout model.Grid, pristine State, forcing []model.Forcing, drivers []model.V2Drivers, ops Operators) (DayResult, error) {
	return computeDetailed(layout, pristine, forcing, drivers, ops, false)
}

func computeDetailed(layout model.Grid, pristine State, forcing []model.Forcing, drivers []model.V2Drivers, ops Operators, boundOpening bool) (DayResult, error) {
	if err := validateInputs(layout, pristine, forcing, drivers, ops); err != nil {
		return DayResult{}, err
	}
	requests := make([]water.WaterV3Requests, len(pristine.Dry))
	for cell := range requests {
		var err error
		requests[cell], err = water.DemandV3(layout.Cells[cell], forcing[cell], pristine.Dry[cell].Water.Carry)
		if err != nil {
			return DayResult{}, fmt.Errorf("v3 cell %d climate request: %w", cell, err)
		}
	}
	var prepared Prepared
	var openingEvap []runoff.EvaporationReceipt
	var err error
	if boundOpening {
		prepared, err = ops.openingPrepare(layout, pristine, slices.Clone(forcing), slices.Clone(drivers), slices.Clone(requests), &openingEvap)
	} else {
		prepared, err = ops.Prepare(layout, cloneState(pristine), slices.Clone(forcing), slices.Clone(drivers), slices.Clone(requests))
	}
	if err != nil {
		return DayResult{}, fmt.Errorf("v3 local source prepare: %w", err)
	}
	prepared.Requests = requests
	if err := validatePrepared(pristine, prepared, ops); err != nil {
		return DayResult{}, err
	}
	// Evaporation in the terrain law is funded only from opening storage;
	// later local precipitation is deliberately absent from this preview.
	// The sealed physical opening consumed this same quote in prepare. A caller
	// supplying general Operators still gets both original validations.
	if !boundOpening {
		openingOffer, err := ops.OfferRunoff(ops.OpeningCut, slices.Clone(pristine.Runoff), make([]runoff.Liquid, len(pristine.Runoff)), slices.Clone(prepared.RunoffDemand))
		if err != nil || openingOffer == nil {
			return DayResult{}, fmt.Errorf("v3 opening terrain evaporation: %w", nonNil(err, "missing immutable offer"))
		}
		openingEvap = openingOffer.Evaporation()
	}
	localQuote, err := ops.Wet.QuoteSources(cloneWet(pristine.Wet), slices.Clone(prepared.LocalPosts))
	if err != nil {
		return DayResult{}, fmt.Errorf("v3 wet local preflight: %w", err)
	}
	localReceipts, err := checkedReceipts(prepared.LocalPosts, localQuote.Postings)
	if err != nil {
		return DayResult{}, err
	}
	for _, receipt := range localQuote.Postings {
		if !receipt.Accepted {
			return DayResult{}, fmt.Errorf("v3: local thermal/evaporation posting %q was not paid: %s", receipt.ReceiptID, receipt.Reason)
		}
	}
	if err := creditOpeningVapor(pristine, &prepared, openingEvap, ops); err != nil {
		return DayResult{}, err
	}
	air := make([]model.Energy, len(prepared.Dry))
	vapor := make([]int64, len(prepared.Dry))
	for cell, dry := range prepared.Dry {
		air[cell], vapor[cell] = dry.Heat.Air, dry.VaporKg
	}
	transported, err := ops.Air(air, vapor)
	if err != nil {
		return DayResult{}, fmt.Errorf("v3 dry atmosphere transport: %w", err)
	}
	if len(transported.Air) != len(air) || len(transported.VaporKg) != len(vapor) || transported.Substeps < 1 {
		return DayResult{}, fmt.Errorf("v3: atmosphere did not return the complete actual transported state")
	}
	for cell := range air {
		if transported.VaporKg[cell] < 0 || !validEnergy(transported.Air[cell], layout.Cells[cell].AreaM2) {
			return DayResult{}, fmt.Errorf("v3: invalid transported dry state at cell %d", cell)
		}
	}
	plan, err := ops.PlanAfterAir(layout, cloneState(pristine), clonePrepared(prepared), cloneAir(transported), slices.Clone(forcing), slices.Clone(drivers))
	if err != nil {
		return DayResult{}, fmt.Errorf("v3 actual-vapor source planning: %w", err)
	}
	if len(plan.RunoffIn) != len(pristine.Runoff) || len(plan.IceForcing) != len(pristine.Ice) {
		return DayResult{}, fmt.Errorf("v3: local runoff or ice source plan is incomplete")
	}
	beforeWater, incoming, demand := pristine.Runoff, plan.RunoffIn, prepared.RunoffDemand
	if !boundOpening {
		// Only the sealed Physical.OfferRunoff can borrow its read-only inputs.
		beforeWater, incoming, demand = slices.Clone(beforeWater), slices.Clone(incoming), slices.Clone(demand)
	}
	offer, err := ops.OfferRunoff(ops.OpeningCut, beforeWater, incoming, demand)
	if err != nil || offer == nil {
		return DayResult{}, fmt.Errorf("v3 actual terrain source offer: %w", nonNil(err, "missing immutable offer"))
	}
	if !slices.Equal(openingEvap, offer.Evaporation()) {
		return DayResult{}, fmt.Errorf("v3: later rain or phase source changed already paid opening evaporation")
	}
	posts, err := appendUnique(prepared.LocalPosts, plan.WetPosts)
	if err != nil {
		return DayResult{}, err
	}
	var routedPosts []wetstep.Posting
	for _, post := range offer.Postings() {
		routedPosts = append(routedPosts, runoffPosting(post))
	}
	iceQuotes := make([]water.IceSupportQuoteV3, len(pristine.Ice))
	for index, support := range ops.IceSupports {
		input := plan.IceForcing[index]
		if input.SublimationRequestKg != 0 || input.SublimationHeatJ != (model.WideJ{}) {
			return DayResult{}, fmt.Errorf("v3: ice source %d attempted a second opening evaporation", support.ID)
		}
		prior := prepared.IceEvap[index].Stock
		if len(plan.IcePrior) != 0 {
			if len(plan.IcePrior) != len(prepared.IceEvap) {
				return DayResult{}, fmt.Errorf("v3 cloud fallout: incomplete fixed receiving priors")
			}
			if err := validateCloudFalloutIcePrior(prior, plan.IcePrior[index]); err != nil {
				return DayResult{}, err
			}
			prior = plan.IcePrior[index]
		}
		iceQuotes[index], err = water.QuoteIceSupportV3(ops.OpeningCut, support, prior, input)
		if err != nil {
			return DayResult{}, fmt.Errorf("v3 ice source %d planning: %w", support.ID, err)
		}
		if post, exists := iceQuotes[index].Posting(); exists {
			routedPosts = append(routedPosts, icePosting(post))
		}
	}
	// Validate all new IDs once. Rebuilding a full prefix index for every
	// individual source would make a source-resolved day quadratic in outlets.
	posts, err = appendUnique(posts, routedPosts)
	if err != nil {
		return DayResult{}, err
	}
	// Exactly one final wet transaction. It recomputes sources from pristine,
	// applies local phase once, then pressure kg+enthalpy and same-graph heat.
	wet, err := stepOceanWithWindows(ops, cloneWet(pristine.Wet), slices.Clone(posts), slices.Clone(plan.Phases), prepared.Surface)
	if err != nil {
		return DayResult{}, fmt.Errorf("v3 final wet transaction: %w", err)
	}
	acknowledged, err := checkedReceipts(posts, wet.Postings)
	if err != nil {
		return DayResult{}, err
	}
	for id, quote := range localReceipts {
		ack := acknowledged[id]
		if !ack.Accepted || ack.Posting != quote.Posting {
			return DayResult{}, fmt.Errorf("v3: final wet transaction did not preserve paid local preflight %q", id)
		}
	}
	land, err := resolveRunoff(ops.OpeningCut, offer, acknowledged)
	if err != nil {
		return DayResult{}, fmt.Errorf("v3 final runoff resolve: %w", err)
	}
	ice, err := resolveIce(ops.OpeningCut, iceQuotes, acknowledged)
	if err != nil {
		return DayResult{}, fmt.Errorf("v3 final source-ice resolve: %w", err)
	}
	var final DryFinalization
	if boundOpening {
		// Physical.finalize reads the accepted posts, plan and drivers. It
		// neither writes to them nor retains the million-node terrain day.
		final, err = ops.FinalizeDry(layout, pristine, prepared, transported, plan, wet, land, ice, forcing, drivers)
	} else {
		final, err = ops.FinalizeDry(layout, cloneState(pristine), clonePrepared(prepared), cloneAir(transported), clonePlan(plan), cloneWetResult(wet), cloneSpill(land), slices.Clone(ice), slices.Clone(forcing), slices.Clone(drivers))
	}
	if err != nil {
		return DayResult{}, fmt.Errorf("v3 accepted-source dry finalization: %w", err)
	}
	if len(final.Cells) != len(pristine.Dry) || len(final.Temperature) != len(final.Cells) || len(final.Water) != len(final.Cells) || len(final.Condensation) != len(final.Cells) || len(final.Flora) != len(final.Cells) {
		return DayResult{}, fmt.Errorf("v3: final dry state or physical diagnostic is incomplete")
	}
	next := State{Day: pristine.Day + 1, RunoffSHA256: pristine.RunoffSHA256, IceSupportsSHA256: pristine.IceSupportsSHA256,
		Dry: slices.Clone(final.Cells), Wet: cloneWet(wet.State), Runoff: slices.Clone(land.Storage), Ice: make([]water.IceSupportStockV3, len(ice))}
	for index, resolved := range ice {
		if resolved.Stock.SupportID != pristine.Ice[index].SupportID || resolved.Stock.Day != next.Day {
			return DayResult{}, fmt.Errorf("v3: ice source identity or day changed during final settlement")
		}
		next.Ice[index] = resolved.Stock
	}
	for cell := range next.Dry {
		confirmation := final.Condensation[cell]
		if confirmation.Cell != cell {
			return DayResult{}, fmt.Errorf("v3: accepted condensation identity changed at cell %d", cell)
		}
		remaining, paid, err := water.ResolveCondensationV3(transported.VaporKg[cell], confirmation.Offers, confirmation.Confirmed)
		if err != nil || remaining != confirmation.RemainingVaporKg || paid != confirmation.Paid || remaining != next.Dry[cell].VaporKg || final.Flora[cell].State != next.Dry[cell].Flora {
			return DayResult{}, fmt.Errorf("v3: actual condensation or plant payment mismatches cell %d", cell)
		}
		// The original whole-cell rates were integrated once. Local source
		// solvers never create separate copies of a parent's fractional carry.
		next.Dry[cell].Water.Carry = requests[cell].Carry
		if next.Dry[cell].VaporKg < 0 || !validDryHeat(next.Dry[cell].Heat, layout.Cells[cell].AreaM2) {
			return DayResult{}, fmt.Errorf("v3: invalid final dry state at cell %d", cell)
		}
	}
	if wet.State.GraphSHA256 != pristine.Wet.GraphSHA256 || wet.State.RouteSHA256 != pristine.Wet.RouteSHA256 || len(wet.State.Nodes) != len(pristine.Wet.Nodes) {
		return DayResult{}, fmt.Errorf("v3: wet authority changed topology or source routes during the day")
	}
	trace := Trace{OpeningCut: ops.OpeningCut, Prepared: clonePrepared(prepared), RunoffOpeningEvap: slices.Clone(openingEvap),
		LocalQuote: cloneQuote(localQuote), Air: cloneAir(transported), Plan: clonePlan(plan), Wet: cloneWetResult(wet), Runoff: cloneSpill(land),
		Ice: slices.Clone(ice), FinalTemperature: slices.Clone(final.Temperature), FinalDry: cloneDryFinalization(final), SubmittedPosts: slices.Clone(posts)}
	budget, err := ops.Audit(layout, cloneState(pristine), cloneState(next), slices.Clone(forcing), slices.Clone(drivers), cloneTrace(trace))
	if err != nil {
		return DayResult{}, fmt.Errorf("v3 independent complete-source audit: %w", err)
	}
	if budget.Water.Residual != "0" || budget.Heat.Residual != "0" || budget.Flora.Residual != "0" {
		return DayResult{}, fmt.Errorf("v3: the water, enthalpy and vegetation budgets did not all close")
	}
	budget.Process = maps.Clone(budget.Process)
	return DayResult{State: next, Budget: budget, Trace: trace}, nil
}

func validateInputs(layout model.Grid, state State, forcing []model.Forcing, drivers []model.V2Drivers, ops Operators) error {
	n := len(layout.Cells)
	if layout.Rows <= 0 || layout.Cols <= 0 || n == 0 || n/layout.Rows != layout.Cols || n%layout.Rows != 0 || len(state.Dry) != n || len(forcing) != n || len(drivers) != n || state.Day < 0 || state.Day == math.MaxInt64 {
		return fmt.Errorf("v3: missing complete pristine grid, source forcing or common day")
	}
	if ops.OpeningCut == "" || state.RunoffSHA256 == "" || state.IceSupportsSHA256 == "" || ops.Wet == nil || ops.Prepare == nil || ops.Air == nil || ops.PlanAfterAir == nil || ops.OfferRunoff == nil || ops.FinalizeDry == nil || ops.Audit == nil {
		return fmt.Errorf("v3: an opening pin or a required real physical binding is missing")
	}
	if len(state.Wet.Nodes) != len(ops.WetSupports) || len(state.Runoff) != len(ops.RunoffSites) || len(state.Ice) != len(ops.IceSupports) {
		return fmt.Errorf("v3: authoritative wet, terrain or ice support identities are incomplete")
	}
	for cell, dry := range state.Dry {
		if layout.Cells[cell].AreaM2 <= 0 || dry.VaporKg < 0 || !validDryHeat(dry.Heat, layout.Cells[cell].AreaM2) || drivers[cell].DayOfYear != int(state.Day%365)+1 || drivers[cell].CO2MilliPPM <= 0 {
			return fmt.Errorf("v3: invalid dry opening or divergent calendar at cell %d", cell)
		}
	}
	for index, stock := range state.Ice {
		if stock.SupportID != ops.IceSupports[index].ID || stock.Day != state.Day {
			return fmt.Errorf("v3: source ice %d is not at the pristine world cut", index)
		}
	}
	return nil
}

func validatePrepared(pristine State, p Prepared, ops Operators) error {
	n := len(pristine.Dry)
	if len(p.Dry) != n || len(p.Requests) != n || len(p.Surface) != n || len(p.DryEvap) != n || len(p.RunoffDemand) != len(pristine.Runoff) || len(p.IceEvap) != len(pristine.Ice) {
		return fmt.Errorf("v3: missing actual dry, wet, terrain or per-source evaporation preparation")
	}
	var expected []wetstep.Posting
	seenWet := make([]bool, len(pristine.Wet.Nodes))
	for cell, surface := range p.Surface {
		if p.Dry[cell].VaporKg != pristine.Dry[cell].VaporKg || surface.Dry.Heat.Sea != (model.Energy{}) {
			return fmt.Errorf("v3: local preparation inserted unreceipted vapor or a second marine heat stock")
		}
		for _, wet := range surface.Wet {
			if wet.Node < 0 || wet.Node >= len(seenWet) || seenWet[wet.Node] || ops.WetSupports[wet.Node].Cell != cell || wet.Opening != pristine.Wet.Nodes[wet.Node] {
				return fmt.Errorf("v3: local surface quote changed wet ownership or its pristine opening")
			}
			seenWet[wet.Node] = true
			expected = append(expected, wet.Posts...)
		}
	}
	for _, seen := range seenWet {
		if !seen {
			return fmt.Errorf("v3: an authoritative wet support was omitted from local thermal quoting")
		}
	}
	if !slices.Equal(expected, p.LocalPosts) {
		return fmt.Errorf("v3: local posting list is not the exact surface-quote prefix")
	}
	for _, post := range p.LocalPosts {
		switch post.Kind {
		case wetstep.HeatOnly, wetstep.PaidPhase, wetstep.LiquidEvaporation, wetstep.IceSublimation, wetstep.SnowSublimation, wetstep.FloatingSnowMelt:
		default:
			return fmt.Errorf("v3: a future deposition or routed parcel was used to fund opening evaporation")
		}
	}
	return nil
}

func creditOpeningVapor(pristine State, p *Prepared, terrain []runoff.EvaporationReceipt, ops Operators) error {
	for cell, paid := range p.DryEvap {
		if paid.Stock != p.Dry[cell].Water || paid.LiquidEvaporatedKg < 0 || paid.SnowSublimated.Kg < 0 {
			return fmt.Errorf("v3: bare-surface evaporation is not tied to its actual prepared stock")
		}
		if err := addVapor(&p.Dry[cell].VaporKg, paid.LiquidEvaporatedKg); err != nil {
			return err
		}
		if err := addVapor(&p.Dry[cell].VaporKg, paid.SnowSublimated.Kg); err != nil {
			return err
		}
	}
	orderedTerrain := true
	for index := 1; index < len(ops.RunoffSites); index++ {
		if ops.RunoffSites[index-1].SurfaceID >= ops.RunoffSites[index].SurfaceID {
			orderedTerrain = false
			break
		}
	}
	if orderedTerrain {
		for index := 1; index < len(terrain); index++ {
			if terrain[index-1].NodeID >= terrain[index].NodeID {
				orderedTerrain = false
				break
			}
		}
	}
	if orderedTerrain {
		for _, site := range ops.RunoffSites {
			if site.Cell < 0 || site.Cell >= len(p.Dry) {
				return fmt.Errorf("v3: duplicate or unbound terrain evaporation support")
			}
		}
		siteIndex := 0
		for _, paid := range terrain {
			for siteIndex < len(ops.RunoffSites) && ops.RunoffSites[siteIndex].SurfaceID < paid.NodeID {
				siteIndex++
			}
			if siteIndex == len(ops.RunoffSites) || ops.RunoffSites[siteIndex].SurfaceID != paid.NodeID {
				return fmt.Errorf("v3: terrain evaporation lacks a unique parent source")
			}
			cell := ops.RunoffSites[siteIndex].Cell
			if err := addVapor(&p.Dry[cell].VaporKg, paid.LiquidParcel.Kg); err != nil {
				return err
			}
		}
	} else {
		terrainCells := make(map[int]int, len(ops.RunoffSites))
		for _, site := range ops.RunoffSites {
			if _, exists := terrainCells[site.SurfaceID]; exists || site.Cell < 0 || site.Cell >= len(p.Dry) {
				return fmt.Errorf("v3: duplicate or unbound terrain evaporation support")
			}
			terrainCells[site.SurfaceID] = site.Cell
		}
		seenTerrain := make(map[int]bool, len(terrain))
		for _, paid := range terrain {
			cell, exists := terrainCells[paid.NodeID]
			if !exists || seenTerrain[paid.NodeID] {
				return fmt.Errorf("v3: terrain evaporation lacks a unique parent source")
			}
			seenTerrain[paid.NodeID] = true
			if err := addVapor(&p.Dry[cell].VaporKg, paid.LiquidParcel.Kg); err != nil {
				return err
			}
		}
	}
	for index, paid := range p.IceEvap {
		if paid.Stock.Day != pristine.Day || paid.Stock.SupportID != pristine.Ice[index].SupportID || paid.Stock.SMB != pristine.Ice[index].SMB {
			return fmt.Errorf("v3: ice evaporation altered its day, identity or old SMB inventory")
		}
		cell := ops.IceSupports[index].Cell
		if cell < 0 || cell >= len(p.Dry) {
			return fmt.Errorf("v3: per-source ice evaporation has no parent")
		}
		if err := addVapor(&p.Dry[cell].VaporKg, paid.Sublimated.Kg); err != nil {
			return err
		}
	}
	for _, post := range p.LocalPosts {
		var mass int64
		switch post.Kind {
		case wetstep.LiquidEvaporation:
			mass = -post.LiquidKg
		case wetstep.IceSublimation:
			mass = -post.IceKg
		case wetstep.SnowSublimation:
			mass = -post.FloatingSnowKg
		default:
			continue
		}
		if post.Node < 0 || post.Node >= len(ops.WetSupports) || mass <= 0 {
			return fmt.Errorf("v3: paid wet evaporation has an invalid source or phase")
		}
		if err := addVapor(&p.Dry[ops.WetSupports[post.Node].Cell].VaporKg, mass); err != nil {
			return err
		}
	}
	return nil
}

func addVapor(stock *int64, paid int64) error {
	if paid < 0 || *stock < 0 || paid > math.MaxInt64-*stock {
		return fmt.Errorf("v3: actual paid source vapor is negative or out of range")
	}
	*stock += paid
	return nil
}

func validEnergy(e model.Energy, area int64) bool { return area > 0 && e.RemJ >= 0 && e.RemJ < area }
func validDryHeat(h DryHeat, area int64) bool {
	return validEnergy(h.Air, area) && validEnergy(h.Land, area) && validEnergy(h.FixedIce, area)
}

func nonNil(err error, fallback string) error {
	if err != nil {
		return err
	}
	return fmt.Errorf("%s", fallback)
}
