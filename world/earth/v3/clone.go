package v3

import (
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

func cloneState(s State) State {
	s.Dry = slices.Clone(s.Dry)
	s.Wet = cloneWet(s.Wet)
	s.Runoff = slices.Clone(s.Runoff)
	s.Ice = slices.Clone(s.Ice)
	return s
}

func cloneWet(s wetstep.State) wetstep.State {
	s.Nodes = slices.Clone(s.Nodes)
	s.PressureRemainderKg = slices.Clone(s.PressureRemainderKg)
	return s
}

func cloneAir(s model.AirTransfer) model.AirTransfer {
	s.Air = slices.Clone(s.Air)
	s.VaporKg = slices.Clone(s.VaporKg)
	s.Faces = slices.Clone(s.Faces)
	return s
}

func clonePrepared(p Prepared) Prepared {
	p.Dry = slices.Clone(p.Dry)
	p.Requests = slices.Clone(p.Requests)
	p.Surface = slices.Clone(p.Surface)
	for index, surface := range p.Surface {
		surface.Wet = slices.Clone(surface.Wet)
		for j := range surface.Wet {
			surface.Wet[j].Posts = slices.Clone(surface.Wet[j].Posts)
			surface.Wet[j].DetachedHeatWindows = slices.Clone(surface.Wet[j].DetachedHeatWindows)
		}
		p.Surface[index] = surface
	}
	p.FixedHeat = slices.Clone(p.FixedHeat)
	p.DryEvap = slices.Clone(p.DryEvap)
	p.RunoffDemand = slices.Clone(p.RunoffDemand)
	p.IceEvap = slices.Clone(p.IceEvap)
	p.LocalPosts = slices.Clone(p.LocalPosts)
	return p
}

func clonePlan(p Planned) Planned {
	p.WetPosts = slices.Clone(p.WetPosts)
	p.Phases = slices.Clone(p.Phases)
	p.RunoffIn = slices.Clone(p.RunoffIn)
	p.IceForcing = slices.Clone(p.IceForcing)
	p.IcePrior = slices.Clone(p.IcePrior)
	p.TerrainInputs = slices.Clone(p.TerrainInputs)
	p.DryAfterLocal = slices.Clone(p.DryAfterLocal)
	p.BareDeposits = slices.Clone(p.BareDeposits)
	p.DrySettled = slices.Clone(p.DrySettled)
	p.FixedHeat = slices.Clone(p.FixedHeat)
	p.Condensation = slices.Clone(p.Condensation)
	for i, c := range p.Condensation {
		c.Offers = slices.Clone(c.Offers)
		c.ConfirmedLocal = slices.Clone(c.ConfirmedLocal)
		c.WetDeposits = slices.Clone(c.WetDeposits)
		for j := range c.WetDeposits {
			c.WetDeposits[j].ReceiptIDs = slices.Clone(c.WetDeposits[j].ReceiptIDs)
		}
		p.Condensation[i] = c
	}
	return p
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
	r.Phases = slices.Clone(r.Phases)
	r.SimplePhases = slices.Clone(r.SimplePhases)
	r.DeferredSimpleContacts = slices.Clone(r.DeferredSimpleContacts)
	r.SimpleFlotation = slices.Clone(r.SimpleFlotation)
	r.IcebergFaces = slices.Clone(r.IcebergFaces)
	r.PressureFaces = slices.Clone(r.PressureFaces)
	r.HeatFaces = slices.Clone(r.HeatFaces)
	r.HeadM = slices.Clone(r.HeadM)
	r.Basins = slices.Clone(r.Basins)
	return r
}

func cloneSpill(r runoff.SpillResult) runoff.SpillResult {
	r.Storage = slices.Clone(r.Storage)
	r.Transfers = slices.Clone(r.Transfers)
	r.Evaporation = slices.Clone(r.Evaporation)
	r.HeldLiquid = slices.Clone(r.HeldLiquid)
	return r
}

func cloneTrace(t Trace) Trace {
	t.Prepared = clonePrepared(t.Prepared)
	t.SubmittedPosts = slices.Clone(t.SubmittedPosts)
	t.FinalDry = cloneDryFinalization(t.FinalDry)
	t.RunoffOpeningEvap = slices.Clone(t.RunoffOpeningEvap)
	t.LocalQuote = cloneQuote(t.LocalQuote)
	t.Air = cloneAir(t.Air)
	t.Plan = clonePlan(t.Plan)
	t.Wet = cloneWetResult(t.Wet)
	t.Runoff = cloneSpill(t.Runoff)
	t.Ice = slices.Clone(t.Ice)
	t.FinalTemperature = slices.Clone(t.FinalTemperature)
	return t
}

func cloneDryFinalization(f DryFinalization) DryFinalization {
	f.Cells = slices.Clone(f.Cells)
	f.Temperature = slices.Clone(f.Temperature)
	f.BareDeposits = slices.Clone(f.BareDeposits)
	f.Water = slices.Clone(f.Water)
	f.Flora = slices.Clone(f.Flora)
	f.Condensation = slices.Clone(f.Condensation)
	for i, c := range f.Condensation {
		c.Offers = slices.Clone(c.Offers)
		c.Confirmed = slices.Clone(c.Confirmed)
		f.Condensation[i] = c
	}
	return f
}
