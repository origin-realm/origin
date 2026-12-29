package v3audit

import (
	"fmt"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
	"slices"
)

func (a *Auditor) checkCloudTerrain(g model.Grid, old, next v3.State, t v3.Trace, sites [][]exposure, ctx CloudAuditContext) error {
	var inputs []runoff.RunoffInput
	for cell := range g.Cells {
		offers, err := offerFromRaw(t.Air.VaporKg[cell], ctx.Residual[cell])
		if err != nil {
			return err
		}
		for k, s := range sites[cell] {
			var origin runoff.RunoffOrigin
			var kg int64
			switch s.kind {
			case bareExposure:
				origin = runoff.RunoffOrigin{CellID: cell, Surface: runoff.BareLandSurface, IceSupportID: -1}
				kg = t.FinalDry.Water[cell].RunoffKg
			case fixedExposure:
				support := a.ice[s.index]
				kind := runoff.GroundedIceSurface
				if support.Kind == water.ShelfIceSupport {
					kind = runoff.ShelfTopSurface
				}
				origin = runoff.RunoffOrigin{CellID: cell, Surface: kind, IceSupportID: support.ID}
				q := offers[k].Requested
				f := t.Ice[s.index].Flux
				kg = q.RainKg + q.DewKg - f.Frost.Kg + f.Melted.Kg
			default:
				continue
			}
			if kg > 0 {
				inputs = append(inputs, runoff.RunoffInput{From: origin, Parcel: runoff.Liquid{Kg: kg}})
			}
		}
	}
	ordinary, err := cloudMergeInputs(nil, inputs)
	if err != nil {
		return err
	}
	actualOrdinary, err := cloudMergeInputs(nil, ctx.OrdinaryRunoff)
	if err != nil {
		return err
	}
	if !slices.Equal(ordinary, actualOrdinary) {
		return fmt.Errorf("cloud audit: actual ordinary terrain source differs")
	}
	inputs, err = cloudMergeInputs(ctx.CloudRunoff, ordinary)
	if err != nil {
		return err
	}
	if !slices.Equal(inputs, ctx.MergedRunoff) {
		return fmt.Errorf("cloud audit: cloud and ordinary origin were not merged once before intake")
	}
	if !slices.Equal(inputs, t.Plan.TerrainInputs) {
		return fmt.Errorf("V3 audit: local terrain input lost/reassigned its actual dry or fixed-ice source")
	}
	return a.checkExactTerrainRunoff(old, next, t, inputs)
}
