package v3

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

func stepOceanWithWindows(ops Operators, prior wetstep.State, posts []wetstep.Posting, phase []wetstep.PhaseWindow, surface []heat.SurfaceResultV3) (wetstep.Result, error) {
	if prior.Scheme != wetstep.SimpleStateScheme {
		return ops.Wet.Step(prior, posts, phase, model.SecondsPerDay)
	}
	engine, ok := ops.Wet.(interface {
		StepWithSimpleContacts(wetstep.State, []wetstep.Posting, []wetstep.PhaseWindow, int64, []wetstep.SimpleContactGrant) (wetstep.Result, error)
	})
	if !ok {
		return wetstep.Result{}, fmt.Errorf("v3: configured simple ocean cannot accept real thermal windows")
	}
	grants, err := simpleOceanWindows(ops.OpeningCut, ops.WetSupports, surface)
	if err != nil {
		return wetstep.Result{}, err
	}
	return engine.StepWithSimpleContacts(prior, posts, phase, model.SecondsPerDay, grants)
}

func simpleOceanWindows(cut string, supports []wetstep.Support, surface []heat.SurfaceResultV3) ([]wetstep.SimpleContactGrant, error) {
	var grants []wetstep.SimpleContactGrant
	for _, site := range surface {
		for _, node := range site.Wet {
			if node.Node < 0 || node.Node >= len(supports) {
				return nil, fmt.Errorf("v3: heat window lost true wet node")
			}
			support := supports[node.Node]
			if support.Class != wetstep.CertifiedOpen && len(node.DetachedHeatWindows) > 0 {
				return nil, fmt.Errorf("v3: unproved water supplied heat contact")
			}
			for _, w := range node.DetachedHeatWindows {
				if err := w.VerifyRetainedHeat(node.Node, node.Posts); err != nil {
					return nil, err
				}
				proved, err := w.ProvedContact(support.AreaM2)
				if err != nil {
					return nil, err
				}
				g := wetstep.SimpleContactGrant{ID: fmt.Sprintf("ocean-contact/%s/%d/%d", cut, node.Node, w.StartSecond), Node: node.Node,
					StartSecond: w.StartSecond, Seconds: w.Seconds, HeatReceiptID: w.RetainedHeatPostingID,
					FirstPostingIndex: w.FirstPostingIndex, EndPostingIndex: w.EndPostingIndex}
				if proved.HeatJ != (model.WideJ{}) && proved.ReachableLiquidKg > 0 {
					g.Kind, g.PatchLo, g.PatchHi = wetstep.SimpleDetachedContact, proved.PatchLo, proved.PatchHi
					g.ReachableLiquidKg, g.OpeningSolidKg, g.HeatJ = proved.ReachableLiquidKg, w.DetachedProvedBeforeKg, proved.HeatJ
				} else if node.Opening.IcebergKg > 0 {
					// A modeled floating iceberg can use the exclusive open-water
					// window with a positive paid liquid remainder. Never reuse a
					// window already reserved to detached snow, or use this day's
					// calving as an opening heat sink.
					g.PatchLo, g.PatchHi = max(w.CoveredBefore900, w.CoveredAfter900), support.AreaM2*900
					if g.PatchHi <= g.PatchLo {
						continue
					}
					j, err := w.ContactHeatJ(support.AreaM2, g.PatchHi-g.PatchLo)
					if err != nil {
						return nil, err
					}
					liquid := new(big.Int).Mul(big.NewInt(min(w.RealLiquidBeforeKg, w.RealLiquidAfterKg)), big.NewInt(g.PatchHi-g.PatchLo))
					liquid.Quo(liquid, big.NewInt(g.PatchHi))
					if j == (model.WideJ{}) || liquid.Sign() <= 0 {
						continue
					}
					g.Kind, g.ReachableLiquidKg, g.OpeningSolidKg, g.HeatJ = wetstep.SimpleIcebergContact, liquid.Int64(), node.Opening.IcebergKg, j
				} else {
					continue
				}
				grants = append(grants, g)
			}
		}
	}
	return grants, nil
}
