package cloudfallout

import (
	"maps"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
)

func cloneFalloutState(s State) State {
	s.Core = cloneCore(s.Core)
	s.Clouds = slices.Clone(s.Clouds)
	s.Carry = slices.Clone(s.Carry)
	return s
}
func cloneSeam(s Seam) Seam {
	s.Core = cloneCore(s.Core)
	s.Requests = slices.Clone(s.Requests)
	s.Prepared = clonePrepared(s.Prepared)
	s.Air = cloneAir(s.Air)
	return s
}
func clonePlannerInput(p v3.CloudFalloutPlanInput) v3.CloudFalloutPlanInput {
	p.Requests = maps.Clone(p.Requests)
	p.BarePrior = maps.Clone(p.BarePrior)
	p.FixedPrior = maps.Clone(p.FixedPrior)
	p.WetPrior = maps.Clone(p.WetPrior)
	p.WetWarmCap = maps.Clone(p.WetWarmCap)
	p.ExtraRunoff = slices.Clone(p.ExtraRunoff)
	return p
}
func cloneFullResult(r DayResult) DayResult {
	r.State = cloneFalloutState(r.State)
	r.Budget.Process = maps.Clone(r.Budget.Process)
	r.Trace = cloneFullTrace(r.Trace)
	return r
}
func cloneFullTrace(t FullTrace) FullTrace {
	t.Forcing = slices.Clone(t.Forcing)
	t.Drivers = slices.Clone(t.Drivers)
	t.OriginalSeam = cloneSeam(t.OriginalSeam)
	t.Core = cloneV3Trace(t.Core)
	t.CoreState = cloneCore(t.CoreState)
	t.Cells = slices.Clone(t.Cells)
	for i := range t.Cells {
		t.Cells[i].Fall = cloneCellFall(t.Cells[i].Fall)
	}
	t.FinalTemperature = slices.Clone(t.FinalTemperature)
	t.SitePayments = slices.Clone(t.SitePayments)
	r := t.Receivers
	r.MaterialBare = slices.Clone(r.MaterialBare)
	for i := range r.MaterialBare {
		r.MaterialBare[i] = cloneMaterialBareTrace(r.MaterialBare[i])
	}
	r.Grounded = slices.Clone(r.Grounded)
	for i := range r.Grounded {
		r.Grounded[i] = cloneGroundedTrace(r.Grounded[i])
	}
	r.SimpleContacts = slices.Clone(r.SimpleContacts)
	r.OpeningWet = cloneWet(r.OpeningWet)
	r.LocalQuote = cloneQuote(r.LocalQuote)
	r.Prefix = slices.Clone(r.Prefix)
	r.PrefixPreview = cloneQuote(r.PrefixPreview)
	r.Submitted = slices.Clone(r.Submitted)
	r.PhaseWindows = slices.Clone(r.PhaseWindows)
	r.FinalWet = cloneWetResult(r.FinalWet)
	r.Wet = slices.Clone(r.Wet)
	for i := range r.Wet {
		r.Wet[i].Posts = slices.Clone(r.Wet[i].Posts)
		r.Wet[i].Preview = cloneWetLanding(r.Wet[i].Preview)
		r.Wet[i].Actual = cloneWetLanding(r.Wet[i].Actual)
	}
	r.Shelf = slices.Clone(r.Shelf)
	for i := range r.Shelf {
		r.Shelf[i].Support = cloneMaterialSupport(r.Shelf[i].Support)
		r.Shelf[i].Application.Postings = slices.Clone(r.Shelf[i].Application.Postings)
		r.Shelf[i].Preview = cloneShelfLanding(r.Shelf[i].Preview)
		r.Shelf[i].Actual = cloneShelfLanding(r.Shelf[i].Actual)
		r.Shelf[i].Receipts = slices.Clone(r.Shelf[i].Receipts)
	}
	r.BareConsumed = maps.Clone(r.BareConsumed)
	r.FixedConsumed = maps.Clone(r.FixedConsumed)
	r.CloudRunoff = slices.Clone(r.CloudRunoff)
	r.OrdinaryRunoff = slices.Clone(r.OrdinaryRunoff)
	r.MergedRunoff = slices.Clone(r.MergedRunoff)
	t.Receivers = r
	return t
}
func cloneCellFall(t CellFallTrace) CellFallTrace {
	t.Opening.Requests = slices.Clone(t.Opening.Requests)
	t.Offers = slices.Clone(t.Offers)
	t.Landings = slices.Clone(t.Landings)
	t.Receipt.Endpoints = slices.Clone(t.Receipt.Endpoints)
	t.Settled.Sites = slices.Clone(t.Settled.Sites)
	return t
}
func cloneWetLanding(r cloudlanding.WetResult) cloudlanding.WetResult {
	r.Receipts = slices.Clone(r.Receipts)
	r.ExtraReceipts = slices.Clone(r.ExtraReceipts)
	r.Reasons = slices.Clone(r.Reasons)
	return r
}
func cloneShelfLanding(r cloudlanding.ShelfResult) cloudlanding.ShelfResult {
	r.Application.Postings = slices.Clone(r.Application.Postings)
	r.Receipts = slices.Clone(r.Receipts)
	r.Reasons = slices.Clone(r.Reasons)
	return r
}
func cloneAir(a model.AirTransfer) model.AirTransfer {
	a.Air = slices.Clone(a.Air)
	a.VaporKg = slices.Clone(a.VaporKg)
	a.Faces = slices.Clone(a.Faces)
	return a
}
func cloneQuote(q wetstep.SourceQuote) wetstep.SourceQuote {
	q.Nodes = slices.Clone(q.Nodes)
	q.Postings = slices.Clone(q.Postings)
	q.SimpleFlotation = slices.Clone(q.SimpleFlotation)
	return q
}
func cloneWetResult(r wetstep.Result) wetstep.Result {
	r.State = cloneWet(r.State)
	r.Postings = slices.Clone(r.Postings)
	r.SimpleFlotation = slices.Clone(r.SimpleFlotation)
	r.SimplePhases = slices.Clone(r.SimplePhases)
	r.IcebergFaces = slices.Clone(r.IcebergFaces)
	r.DeferredSimpleContacts = slices.Clone(r.DeferredSimpleContacts)
	r.Phases = slices.Clone(r.Phases)
	r.PressureFaces = slices.Clone(r.PressureFaces)
	r.HeatFaces = slices.Clone(r.HeatFaces)
	r.HeadM = slices.Clone(r.HeadM)
	r.Basins = slices.Clone(r.Basins)
	return r
}
func clonePrepared(p v3.Prepared) v3.Prepared {
	p.Dry = slices.Clone(p.Dry)
	p.Requests = slices.Clone(p.Requests)
	p.BareDemand = slices.Clone(p.BareDemand)
	p.Surface = slices.Clone(p.Surface)
	for i := range p.Surface {
		p.Surface[i].Wet = slices.Clone(p.Surface[i].Wet)
		for j := range p.Surface[i].Wet {
			p.Surface[i].Wet[j].Posts = slices.Clone(p.Surface[i].Wet[j].Posts)
			p.Surface[i].Wet[j].DetachedHeatWindows = slices.Clone(p.Surface[i].Wet[j].DetachedHeatWindows)
		}
	}
	p.FixedHeat = slices.Clone(p.FixedHeat)
	p.DryEvap = slices.Clone(p.DryEvap)
	p.RunoffDemand = slices.Clone(p.RunoffDemand)
	p.IceEvap = slices.Clone(p.IceEvap)
	p.LocalPosts = slices.Clone(p.LocalPosts)
	return p
}
func clonePlan(p v3.Planned) v3.Planned {
	p.WetPosts = slices.Clone(p.WetPosts)
	p.TerrainInputs = slices.Clone(p.TerrainInputs)
	p.DryAfterLocal = slices.Clone(p.DryAfterLocal)
	p.DrySettled = slices.Clone(p.DrySettled)
	p.BareDeposits = slices.Clone(p.BareDeposits)
	p.FixedHeat = slices.Clone(p.FixedHeat)
	p.Phases = slices.Clone(p.Phases)
	p.RunoffIn = slices.Clone(p.RunoffIn)
	p.IceForcing = slices.Clone(p.IceForcing)
	p.IcePrior = slices.Clone(p.IcePrior)
	p.Condensation = slices.Clone(p.Condensation)
	for i := range p.Condensation {
		c := &p.Condensation[i]
		c.Offers = slices.Clone(c.Offers)
		c.ConfirmedLocal = slices.Clone(c.ConfirmedLocal)
		c.WetDeposits = slices.Clone(c.WetDeposits)
		for j := range c.WetDeposits {
			c.WetDeposits[j].ReceiptIDs = slices.Clone(c.WetDeposits[j].ReceiptIDs)
		}
	}
	return p
}
func cloneV3Trace(t v3.Trace) v3.Trace {
	t.Prepared = clonePrepared(t.Prepared)
	t.Air = cloneAir(t.Air)
	t.Plan = clonePlan(t.Plan)
	t.LocalQuote = cloneQuote(t.LocalQuote)
	t.Wet = cloneWetResult(t.Wet)
	t.RunoffOpeningEvap = slices.Clone(t.RunoffOpeningEvap)
	t.SubmittedPosts = slices.Clone(t.SubmittedPosts)
	t.Ice = slices.Clone(t.Ice)
	t.FinalTemperature = slices.Clone(t.FinalTemperature)
	t.Runoff.Storage = slices.Clone(t.Runoff.Storage)
	t.Runoff.Transfers = slices.Clone(t.Runoff.Transfers)
	t.Runoff.Evaporation = slices.Clone(t.Runoff.Evaporation)
	t.Runoff.HeldLiquid = slices.Clone(t.Runoff.HeldLiquid)
	f := &t.FinalDry
	f.Cells = slices.Clone(f.Cells)
	f.Temperature = slices.Clone(f.Temperature)
	f.Water = slices.Clone(f.Water)
	f.BareDeposits = slices.Clone(f.BareDeposits)
	f.Flora = slices.Clone(f.Flora)
	f.Condensation = slices.Clone(f.Condensation)
	for i := range f.Condensation {
		f.Condensation[i].Offers = slices.Clone(f.Condensation[i].Offers)
		f.Condensation[i].Confirmed = slices.Clone(f.Condensation[i].Confirmed)
	}
	return t
}
