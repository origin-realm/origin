package v3audit

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

// CheckSimpleThermalSources binds contacts to the original same-node thermal
// journals. It does not trust heat.VerifyRetainedHeat, ProvedContact, a solver
// budget, an equal-valued other post, or a producer-selected source endpoint.
// The actual opening quote is independently checked once; journal replay below
// retains every local phase/cold/proof change in its original order.
func (a *WetAuditor) CheckSimpleThermalSources(cut string, before wetstep.State, posts []wetstep.Posting, quote wetstep.SourceQuote, surface []heat.SurfaceResultV3, grants []wetstep.SimpleContactGrant) error {
	if cut == "" {
		return fmt.Errorf("V3 simple audit: missing original thermal cut")
	}
	if err := a.CheckQuoteSimple(before, posts, quote); err != nil {
		return err
	}
	paidPrefix, seenCount := 0, 0
	paidMatches := true
	seenNode := make([]bool, len(a.nodes))
	usedHeat := make(map[string]bool)
	var expected []wetstep.SimpleContactGrant
	for cell, parent := range surface {
		for _, w := range parent.Wet {
			node := w.Node
			if node < 0 || node >= len(a.nodes) || seenNode[node] || a.nodes[node].Cell != cell || w.Opening != before.Nodes[node] {
				return fmt.Errorf("V3 simple audit: original thermal site/opening changed at cell=%d node=%d", cell, node)
			}
			seenNode[node] = true
			seenCount++
			if paidMatches {
				remaining := posts[paidPrefix:]
				paidMatches = len(w.Posts) <= len(remaining) && slices.Equal(w.Posts, remaining[:len(w.Posts)])
				if paidMatches {
					paidPrefix += len(w.Posts)
				}
			}
			support := a.nodes[node]
			x := simpleStockOf(w.Opening)
			index := 0
			replayTo := func(end int) error {
				if end < index || end > len(w.Posts) {
					return fmt.Errorf("V3 simple audit: nonmonotone actual thermal journal at node=%d", node)
				}
				for index < end {
					p := w.Posts[index]
					if p.Node != node || !matchesThermalPostingID(p.ReceiptID, node, index) {
						return fmt.Errorf("V3 simple audit: original thermal post renamed/moved at node=%d index=%d", node, index)
					}
					prior := x.floatOpening()
					mass, heat := wetPostingAmounts(p)
					x.core.addPosting(mass, heat, nil)
					for k := range x.core.mass {
						if !x.core.mass[k].IsInt64() || x.core.mass[k].Sign() < 0 {
							return fmt.Errorf("V3 simple audit: actual thermal journal overdraw at node=%d index=%d", node, index)
						}
					}
					if p.LiquidKg != 0 || p.IceKg != 0 || p.FloatingSnowKg != 0 {
						if _, err := simpleFlotation(support, node, p.ReceiptID, prior, &x); err != nil {
							return err
						}
					}
					if err := validateSimple(support, &x); err != nil {
						return err
					}
					index++
				}
				return nil
			}
			if support.Class != wetstep.CertifiedOpen && len(w.DetachedHeatWindows) != 0 {
				return fmt.Errorf("V3 simple audit: unknown/covered node=%d gained a thermal contact", node)
			}
			endSecond := int64(-1)
			endJournal := -1
			for wi, q := range w.DetachedHeatWindows {
				if q.StartSecond < 0 || q.StartSecond%10800 != 0 || q.Seconds != 10800 || q.StartSecond > 86400-10800 || q.FirstPostingIndex < 0 || q.EndPostingIndex < q.FirstPostingIndex || q.EndPostingIndex > len(w.Posts) || q.RetainedOpenHeatJ.High < 0 {
					return fmt.Errorf("V3 simple audit: invalid actual thermal interval at node=%d window=%d", node, wi)
				}
				if wi > 0 && (q.StartSecond != endSecond || q.FirstPostingIndex != endJournal) {
					return fmt.Errorf("V3 simple audit: overlapping/omitted thermal interval at node=%d window=%d", node, wi)
				}
				if wi == 0 && (w.Opening.DetachedSnowKg > 0 || w.Opening.IcebergKg > 0) && (q.StartSecond != 0 || q.FirstPostingIndex != 0) {
					return fmt.Errorf("V3 simple audit: opening old solid lost its first actual thermal interval at node=%d", node)
				}
				if err := replayTo(q.FirstPostingIndex); err != nil {
					return err
				}
				openingIce, openingLiquid := x.core.mass[icePool].Int64(), x.core.mass[liquidPool].Int64()
				openingDetached, openingProved, openingLo, openingHi := x.detached.Int64(), x.proved, x.lo, x.hi
				if wi == 0 && w.Opening.DetachedSnowKg == 0 && w.Opening.IcebergKg == 0 && openingDetached != 0 {
					return fmt.Errorf("V3 simple audit: omitted first detached thermal interval at node=%d", node)
				}
				if err := replayTo(q.EndPostingIndex); err != nil {
					return err
				}
				if q.CoveredBefore900 != min(support.AreaM2*900, openingIce) || q.CoveredAfter900 != min(support.AreaM2*900, x.core.mass[icePool].Int64()) || q.RealLiquidBeforeKg != openingLiquid || q.RealLiquidAfterKg != x.core.mass[liquidPool].Int64() || q.DetachedBeforeKg != openingDetached || q.DetachedAfterKg != x.detached.Int64() || q.DetachedProvedBeforeKg != openingProved || q.DetachedPatchBeforeLo != openingLo || q.DetachedPatchBeforeHi != openingHi {
					return fmt.Errorf("V3 simple audit: thermal interval physical endpoints/proof differ at node=%d window=%d", node, wi)
				}
				endSecond, endJournal = q.StartSecond+q.Seconds, q.EndPostingIndex
				if q.RetainedOpenHeatJ == (model.WideJ{}) {
					if q.RetainedHeatPostingID != "" {
						return fmt.Errorf("V3 simple audit: zero thermal remainder names paid heat")
					}
					continue
				}
				if q.EndPostingIndex <= q.FirstPostingIndex || usedHeat[q.RetainedHeatPostingID] {
					return fmt.Errorf("V3 simple audit: duplicated/missing positive thermal post at node=%d", node)
				}
				actual := w.Posts[q.EndPostingIndex-1]
				want := wetstep.Posting{ReceiptID: fmt.Sprintf("thermal:%d:%d", node, q.EndPostingIndex-1), Node: node, Kind: wetstep.HeatOnly, SupportEvidenceID: fmt.Sprintf("thermal-open:%d:%d", node, q.StartSecond), LiquidSensibleJ: q.RetainedOpenHeatJ, CounterpartHIntoNodeJ: q.RetainedOpenHeatJ}
				if q.RetainedHeatPostingID != actual.ReceiptID || actual != want {
					return fmt.Errorf("V3 simple audit: positive open heat is not the original same-window exact terminal post at node=%d window=%d", node, wi)
				}
				usedHeat[q.RetainedHeatPostingID] = true
				if q.RealLiquidBeforeKg <= 0 || q.RealLiquidAfterKg <= 0 {
					return fmt.Errorf("V3 simple audit: empty actual liquid generated positive open heat at node=%d", node)
				}
				whole := support.AreaM2 * 900
				open := whole - q.CoveredBefore900
				shareHeat := func(overlap int64) (model.WideJ, error) {
					if overlap <= 0 {
						return model.WideJ{}, nil
					}
					if open <= 0 || overlap > open {
						return model.WideJ{}, fmt.Errorf("V3 simple audit: contact exceeds actual opening footprint")
					}
					return simpleWide(simpleShare(joules(q.RetainedOpenHeatJ), overlap, open))
				}
				g := wetstep.SimpleContactGrant{ID: fmt.Sprintf("ocean-contact/%s/%d/%d", cut, node, q.StartSecond), Node: node, StartSecond: q.StartSecond, Seconds: q.Seconds, HeatReceiptID: q.RetainedHeatPostingID, FirstPostingIndex: q.FirstPostingIndex, EndPostingIndex: q.EndPostingIndex}
				hasDetached := false
				if openingProved > 0 {
					lo, hi := max(openingLo, q.CoveredBefore900), openingHi
					if hi > lo {
						heatJ, err := shareHeat(hi - lo)
						if err != nil {
							return err
						}
						liquid := simpleShare(number(min(q.RealLiquidBeforeKg, q.RealLiquidAfterKg)), hi-lo, whole).Int64()
						if heatJ != (model.WideJ{}) && liquid > 0 {
							g.Kind = wetstep.SimpleDetachedContact
							g.PatchLo, g.PatchHi = lo, hi
							g.ReachableLiquidKg, g.OpeningSolidKg, g.HeatJ = liquid, openingProved, heatJ
							hasDetached = true
						}
					}
				}
				if !hasDetached {
					if w.Opening.IcebergKg <= 0 {
						continue
					}
					g.PatchLo, g.PatchHi = max(q.CoveredBefore900, q.CoveredAfter900), whole
					if g.PatchHi <= g.PatchLo {
						continue
					}
					heatJ, err := shareHeat(g.PatchHi - g.PatchLo)
					if err != nil {
						return err
					}
					liquid := simpleShare(number(min(q.RealLiquidBeforeKg, q.RealLiquidAfterKg)), g.PatchHi-g.PatchLo, whole).Int64()
					if heatJ == (model.WideJ{}) || liquid <= 0 {
						continue
					}
					g.Kind = wetstep.SimpleIcebergContact
					g.ReachableLiquidKg, g.OpeningSolidKg, g.HeatJ = liquid, w.Opening.IcebergKg, heatJ
				}
				expected = append(expected, g)
			}
			if len(w.DetachedHeatWindows) > 0 && (endSecond != 86400 || endJournal != len(w.Posts)) {
				return fmt.Errorf("V3 simple audit: last actual thermal interval omitted at node=%d", node)
			}
			if err := replayTo(len(w.Posts)); err != nil {
				return err
			}
			closing := simpleStockOf(w.Closing)
			if err := compareSimple(fmt.Sprintf("original thermal closing node=%d", node), &closing, &x); err != nil {
				return err
			}
			if support.Class == wetstep.CertifiedOpen && len(w.DetachedHeatWindows) == 0 && (w.Opening.DetachedSnowKg > 0 || w.Opening.IcebergKg > 0 || x.detached.Sign() > 0) {
				return fmt.Errorf("V3 simple audit: actual old/detached stock lost all source windows at node=%d", node)
			}
			for _, post := range w.Posts {
				if strings.HasPrefix(post.SupportEvidenceID, "thermal-open:") && !usedHeat[post.ReceiptID] {
					return fmt.Errorf("V3 simple audit: original positive open heat lost its window at node=%d post=%s", node, post.ReceiptID)
				}
			}
		}
	}
	if seenCount != len(a.nodes) || !paidMatches || paidPrefix != len(posts) {
		return fmt.Errorf("V3 simple audit: original complete thermal journals changed/omitted paid E source posts")
	}
	if !slices.Equal(expected, grants) {
		for i := 0; i < min(len(expected), len(grants)); i++ {
			if expected[i] != grants[i] {
				return fmt.Errorf("V3 simple audit: contact source index=%d got %+v want %+v", i, grants[i], expected[i])
			}
		}
		return fmt.Errorf("V3 simple audit: contact source census got %d want %d", len(grants), len(expected))
	}
	return nil
}

func matchesThermalPostingID(got string, node, index int) bool {
	var digits [len("thermal:") + 20 + 1 + 20]byte
	want := append(digits[:0], "thermal:"...)
	want = strconv.AppendInt(want, int64(node), 10)
	want = append(want, ':')
	want = strconv.AppendInt(want, int64(index), 10)
	return got == string(want)
}
