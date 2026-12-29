package wetstep

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/origin-realm/origin/world/earth/heat/dynamicsea"
	"github.com/origin-realm/origin/world/earth/model"
)

type SimpleContactKind uint8

const (
	SimpleDetachedContact SimpleContactKind = iota + 1
	SimpleIcebergContact
)

// SimpleContactGrant is one actual, unused thermal window, not a request
// to spend general warm water. Patch endpoints in the existing modeled 900
// denominator bound the true overlap; the source also names opening-solid
// and reachable-liquid budgets. These receipts do not own heat or mass.
type SimpleContactGrant struct {
	ID                                 string
	HeatReceiptID                      string
	FirstPostingIndex, EndPostingIndex int // Node-local thermal journal, [first,end).
	Node                               int
	Kind                               SimpleContactKind
	StartSecond, Seconds               int64
	PatchLo, PatchHi                   int64
	ReachableLiquidKg, OpeningSolidKg  int64
	HeatJ                              model.WideJ
}

const SimpleContactDeferredOpenSnowMelt = "same-node-open-snow-melt"
const simpleContactSeconds = model.SecondsPerDay / 8

// DeferredSimpleContact names the paid snow claim that already exercised
// the node's warm bank. It is a denial, not another heat/mass receipt.
type DeferredSimpleContact struct {
	Contact               SimpleContactGrant
	Reason                string
	OpenSnowMeltReceiptID string
}

func (s *Solver) settleSimplePhases(nodes []NodeStock, out *Result, grants []SimpleContactGrant) error {
	if len(grants) == 0 {
		return nil
	}
	fresh, err := acceptedCalving(out.Postings)
	if err != nil {
		return err
	}
	last := make(map[int]int64)
	used := make(map[string]bool)
	wantedHeat := make(map[string]bool, len(grants))
	for _, g := range grants {
		wantedHeat[g.HeatReceiptID] = true
	}
	heatPosts := make(map[string]Posting, len(grants))
	openSnowPayments := make(map[int]string)
	var snowCost map[int]*big.Int
	for pi, p := range out.Postings {
		if !p.Accepted {
			continue
		}
		if p.Kind == OpenSnowMelt && openSnowPayments[p.Node] == "" {
			openSnowPayments[p.Node] = p.ReceiptID
		}
		if p.Kind == OpenSnowMelt && s.graph.support[p.Node].IcebergAfterSnow {
			// OpenSnowMelt is the receiving leg, not the liquid debit.
			// Authenticate both legs of every competing melt before any
			// remaining part of this node's heat cap can be used.
			prefix, ok := strings.CutSuffix(p.ReceiptID, ":liquid")
			if !ok || pi == 0 {
				return fmt.Errorf("wet step: competing snowfall %s lacks its heat leg", p.ReceiptID)
			}
			debit := out.Postings[pi-1]
			cost := p.MeltHeatIntoNodeJ.BigInt()
			if !debit.Accepted || debit.Kind != HeatOnly || debit.ReceiptID != prefix+":heat" ||
				debit.Node != p.Node || debit.SourceSurfaceID != p.SourceSurfaceID ||
				debit.CounterpartHIntoNodeJ != debit.LiquidSensibleJ ||
				cost.Sign() <= 0 || new(big.Int).Add(cost, debit.LiquidSensibleJ.BigInt()).Sign() != 0 {
				return fmt.Errorf("wet step: competing snowfall %s has no matching paid heat", p.ReceiptID)
			}
			if snowCost == nil {
				snowCost = make(map[int]*big.Int)
			}
			if snowCost[p.Node] == nil {
				snowCost[p.Node] = new(big.Int)
			}
			snowCost[p.Node].Add(snowCost[p.Node], cost)
		}
		if wantedHeat[p.ReceiptID] {
			heatPosts[p.ReceiptID] = p.Posting
		}
	}
	for _, g := range grants {
		if g.Node < 0 || g.Node >= len(nodes) || g.ID == "" || used[g.ID] || g.StartSecond < last[g.Node] ||
			g.Seconds != simpleContactSeconds || g.StartSecond%simpleContactSeconds != 0 || g.StartSecond > model.SecondsPerDay-simpleContactSeconds ||
			g.Kind < SimpleDetachedContact || g.Kind > SimpleIcebergContact ||
			g.ReachableLiquidKg <= 0 || g.OpeningSolidKg <= 0 || g.HeatJ.High < 0 || g.HeatJ == (model.WideJ{}) ||
			g.HeatReceiptID == "" || g.FirstPostingIndex < 0 || g.EndPostingIndex <= g.FirstPostingIndex {
			return fmt.Errorf("wet step: invalid/reused thermal contact %q", g.ID)
		}
		used[g.ID], last[g.Node] = true, g.StartSecond+g.Seconds
		n := &nodes[g.Node]
		support := s.graph.support[g.Node]
		if support.Class != CertifiedOpen || g.PatchLo < 0 || g.PatchHi <= g.PatchLo || g.PatchHi > support.AreaM2*900 {
			return fmt.Errorf("wet step: no proved open-water footprint for %q", g.ID)
		}
		p, ok := heatPosts[g.HeatReceiptID]
		if !ok || g.HeatReceiptID != fmt.Sprintf("thermal:%d:%d", g.Node, g.EndPostingIndex-1) ||
			p.Node != g.Node || p.Kind != HeatOnly || p.SupportEvidenceID != fmt.Sprintf("thermal-open:%d:%d", g.Node, g.StartSecond) ||
			p.LiquidSensibleJ.High < 0 || p.LiquidSensibleJ != p.CounterpartHIntoNodeJ ||
			p.IceSensibleJ != (model.WideJ{}) || p.IcebergSensibleJ != (model.WideJ{}) || p.FloatingSnowSensibleJ != (model.WideJ{}) ||
			p.LiquidSensibleJ.BigInt().Cmp(g.HeatJ.BigInt()) < 0 {
			return fmt.Errorf("wet step: contact %q has no single accepted, actual open-water heat posting", g.ID)
		}
		delete(heatPosts, g.HeatReceiptID) // The same actual posting cannot authorize any second contact.
		// Every node pays new snow first. The liquid account has ALREADY
		// paid the debits. This separate cap only allocates backed windows;
		// do not subtract the same joules a second time from the liquid.
		payer := g
		snowID := openSnowPayments[g.Node]
		if snowID != "" && support.IcebergAfterSnow && g.Kind == SimpleIcebergContact {
			capJ := g.HeatJ.BigInt()
			due := snowCost[g.Node]
			if due == nil {
				return fmt.Errorf("wet step: missing priority claim")
			}
			if due.Cmp(capJ) >= 0 {
				due.Sub(due, capJ)
			} else {
				capJ.Sub(capJ, due)
				due.SetUint64(0)
				payer.HeatJ, err = model.WideJFromBig(capJ)
				if err != nil {
					return err
				}
				snowID = ""
			}
		}
		if snowID != "" {
			out.DeferredSimpleContacts = append(out.DeferredSimpleContacts, DeferredSimpleContact{
				Contact: g, Reason: SimpleContactDeferredOpenSnowMelt, OpenSnowMeltReceiptID: snowID,
			})
			continue // Preserve the existing liquid warmth and both solids; pressure and drift still execute.
		}
		if n.Column.LiquidKg == 0 {
			continue
		}
		cover := ModeledCoverNumerator900(support, n.Column.IceKg)
		r := SimplePhaseReceipt{Node: g.Node, Contact: g}
		switch g.Kind {
		case SimpleDetachedContact:
			lo, hi := max(cover, n.DetachedPatchLo), n.DetachedPatchHi
			if n.DetachedProvedKg == 0 || g.PatchLo < lo || g.PatchHi > hi {
				continue
			} // A later covered/empty patch has no thermal path.
			selected := min(g.OpeningSolidKg, coverShare(n.DetachedProvedKg, g.PatchHi-g.PatchLo, hi-n.DetachedPatchLo))
			cold, err := proportionJ(n.DetachedSnowSensibleJ, selected, n.DetachedSnowKg)
			if err != nil {
				return err
			}
			grant, err := contactWarmth(support, n.Column, payer)
			if err != nil {
				return err
			}
			m, err := dynamicsea.MeltUnsupportedSnow(n.Column, selected, cold, grant)
			if err != nil {
				return err
			}
			n.Column, n.DetachedSnowKg, n.DetachedProvedKg = m.State, n.DetachedSnowKg-m.MeltedKg, n.DetachedProvedKg-m.MeltedKg
			n.DetachedSnowSensibleJ, err = model.WideJFromBig(new(big.Int).Add(new(big.Int).Sub(n.DetachedSnowSensibleJ.BigInt(), cold.BigInt()), m.SnowColdJ.BigInt()))
			if err != nil {
				return err
			}
			if n.DetachedProvedKg == 0 {
				n.DetachedPatchLo, n.DetachedPatchHi = 0, 0
			}
			r.SnowMeltKg, r.SnowHeatJ = m.MeltedKg, m.UsedJ
		case SimpleIcebergContact:
			if g.PatchLo < cover {
				continue
			}
			today := fresh[g.Node]
			old := n.IcebergKg - today.IcebergKg
			selected := min(old, g.OpeningSolidKg)
			wholeCold, err := model.WideJFromBig(new(big.Int).Sub(n.IcebergSensibleJ.BigInt(), today.IcebergSensibleJ.BigInt()))
			if err != nil {
				return err
			}
			cold, err := proportionJ(wholeCold, selected, old)
			if err != nil {
				return err
			}
			grant, err := contactWarmth(support, n.Column, payer)
			if err != nil {
				return err
			}
			m, err := dynamicsea.MeltUnsupportedSnow(n.Column, selected, cold, grant)
			if err != nil {
				return err
			}
			n.Column, n.IcebergKg = m.State, n.IcebergKg-m.MeltedKg
			n.IcebergSensibleJ, err = model.WideJFromBig(new(big.Int).Add(new(big.Int).Sub(n.IcebergSensibleJ.BigInt(), cold.BigInt()), m.SnowColdJ.BigInt()))
			if err != nil {
				return err
			}
			r.IcebergMeltKg, r.IcebergHeatJ = m.MeltedKg, m.UsedJ
		}
		out.SimplePhases = append(out.SimplePhases, r)
	}
	return nil
}

func proportionJ(j model.WideJ, n, d int64) (model.WideJ, error) {
	if d <= 0 || n <= 0 {
		return model.WideJ{}, nil
	}
	x := j.BigInt()
	return model.WideJFromBig(x.Quo(x.Mul(x, big.NewInt(n)), big.NewInt(d)))
}

func contactWarmth(s Support, c dynamicsea.Column, g SimpleContactGrant) (model.WideJ, error) {
	q := c.LiquidSensibleJ.BigInt()
	if q.Sign() <= 0 {
		return model.WideJ{}, nil
	}
	a := new(big.Rat).SetFrac64(g.PatchHi-g.PatchLo, s.AreaM2*900)
	l := new(big.Rat).SetFrac64(min(g.ReachableLiquidKg, c.LiquidKg), c.LiquidKg)
	if l.Cmp(a) < 0 {
		a = l
	}
	q.Mul(q, a.Num()).Quo(q, a.Denom())
	if cap := g.HeatJ.BigInt(); cap.Cmp(q) < 0 {
		q = cap
	}
	return model.WideJFromBig(q)
}
