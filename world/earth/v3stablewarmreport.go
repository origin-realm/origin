package earth

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3/cloudfallout"
)

type v3StableWarmCount struct {
	Nodes           int    `json:"nodes"`
	OpeningSolidsKg string `json:"opening_solid_stock_kg"`
}

type v3StableWarmReport struct {
	DeferredForOpenSnow      v3StableWarmCount `json:"deferred_for_accepted_open_snow"`
	DeferredWindowCount      int               `json:"deferred_window_count"`
	NoProvenPositiveWindow   v3StableWarmCount `json:"no_proven_positive_window"`
	AuthorizedButNoMelt      v3StableWarmCount `json:"authorized_but_no_melt"`
	PartlyOrFullyMelted      v3StableWarmCount `json:"partly_or_fully_melted"`
	ActuallyMeltedKg         string            `json:"actually_melted_kg"`
	ActuallyPaidForMeltJ     string            `json:"actually_paid_for_melt_j"`
	FirstDeferredNode        *int              `json:"first_deferred_node,omitempty"`
	FirstOpenSnowSnowReceipt string            `json:"first_open_snow_receipt,omitempty"`
}

type v3StableWarmNode struct {
	node int
	kind wetstep.SimpleContactKind
}

type v3StableWarmGroup struct {
	nodes int
	kg    big.Int
}

func (g *v3StableWarmGroup) add(kg int64) {
	g.nodes++
	var amount big.Int
	g.kg.Add(&g.kg, amount.SetInt64(kg))
}

func (g *v3StableWarmGroup) report() v3StableWarmCount {
	return v3StableWarmCount{g.nodes, g.kg.String()}
}

// The same kg may be within several 3h windows. For this reason the counts
// retain each blocked window, but material totals count each originally
// opening node/phase once. No opening quantity is called actual unperformed
// melt. This routine neither changes nor interprets the temperature law.
func summarizeV3StableWarm(r cloudfallout.FullTrace) (map[string]v3StableWarmReport, error) {
	return summarizeV3StableWarmLaw(r, false)
}

func summarizeV3StableWarmLaw(r cloudfallout.FullTrace, afterSnow bool) (map[string]v3StableWarmReport, error) {
	wet := r.Receivers.FinalWet
	open := r.Receivers.OpeningWet.Nodes
	grants := make(map[string]wetstep.SimpleContactGrant, len(r.Receivers.SimpleContacts))
	nodesWithGrants := make(map[v3StableWarmNode]bool)
	for _, g := range r.Receivers.SimpleContacts {
		if g.Node < 0 || g.Node >= len(open) || g.ID == "" || g.HeatJ.BigInt().Sign() <= 0 {
			return nil, fmt.Errorf("V3 stable warm report: no original positive grant at node %d", g.Node)
		}
		if _, exists := grants[g.ID]; exists {
			return nil, fmt.Errorf("V3 stable warm report: duplicate grant %q", g.ID)
		}
		grants[g.ID] = g
		nodesWithGrants[v3StableWarmNode{g.Node, g.Kind}] = true
	}

	openSnow := make(map[string]int)
	for _, p := range wet.Postings {
		if p.Accepted && p.Kind == wetstep.OpenSnowMelt {
			openSnow[p.ReceiptID] = p.Node
		}
	}
	deferred := make(map[v3StableWarmNode]wetstep.DeferredSimpleContact)
	seen := map[string]bool{}
	attempted := map[v3StableWarmNode]bool{}
	windows := make(map[wetstep.SimpleContactKind]int)
	meltAt := make(map[v3StableWarmNode]bool)
	for _, d := range wet.DeferredSimpleContacts {
		g := d.Contact
		where, paid := openSnow[d.OpenSnowMeltReceiptID]
		if seen[g.ID] || d.Reason != wetstep.SimpleContactDeferredOpenSnowMelt || !paid || where != g.Node || grants[g.ID] != g {
			return nil, fmt.Errorf("V3 stable warm report: conflict does not name the actual competing snow payment")
		}
		seen[g.ID] = true
		key := v3StableWarmNode{g.Node, g.Kind}
		if _, seen := deferred[key]; !seen {
			deferred[key] = d
		}
		windows[g.Kind]++
	}

	var snowKg, oldIceKg, snowJ, oldIceJ, amount big.Int
	for _, a := range wet.SimplePhases {
		key := v3StableWarmNode{a.Node, a.Contact.Kind}
		if _, conflict := deferred[key]; seen[a.Contact.ID] || conflict && (!afterSnow || key.kind != wetstep.SimpleIcebergContact) {
			return nil, fmt.Errorf("V3 stable warm report: conflict and payment both claim the same node day")
		}
		seen[a.Contact.ID] = true
		attempted[key] = true
		if a.Node != a.Contact.Node || min(a.SnowMeltKg, a.IcebergMeltKg) < 0 || grants[a.Contact.ID] != a.Contact ||
			a.IcebergMeltKg > 0 && key.kind != wetstep.SimpleIcebergContact || a.SnowMeltKg > 0 && key.kind != wetstep.SimpleDetachedContact {
			return nil, fmt.Errorf("V3 stable warm report: melt lacks an authorized grant")
		}
		if a.SnowMeltKg > 0 || a.IcebergMeltKg > 0 {
			meltAt[key] = true
		}
		snowKg.Add(&snowKg, amount.SetInt64(a.SnowMeltKg))
		oldIceKg.Add(&oldIceKg, amount.SetInt64(a.IcebergMeltKg))
		snowJ.Add(&snowJ, a.SnowHeatJ.BigInt())
		oldIceJ.Add(&oldIceJ, a.IcebergHeatJ.BigInt())
	}

	if afterSnow {
		for _, g := range grants {
			// A later window can have no receipt if cover has changed.
			// Don't charge an earlier denial with blocking that window too.
			if !seen[g.ID] && g.Kind == wetstep.SimpleIcebergContact {
				attempted[v3StableWarmNode{g.Node, g.Kind}] = true
			}
		}
	}
	out := make(map[string]v3StableWarmReport, 2)
	for _, phase := range []struct {
		kind      wetstep.SimpleContactKind
		name      string
		kg, paidJ *big.Int
	}{
		{wetstep.SimpleDetachedContact, "detached_snow", &snowKg, &snowJ},
		{wetstep.SimpleIcebergContact, "old_iceberg", &oldIceKg, &oldIceJ},
	} {
		var blocked, noGrant, noMelt, melted v3StableWarmGroup
		view := v3StableWarmReport{
			ActuallyMeltedKg: phase.kg.String(), ActuallyPaidForMeltJ: phase.paidJ.String(),
			DeferredWindowCount: windows[phase.kind],
		}
		for node, prior := range open {
			key := v3StableWarmNode{node, phase.kind}
			kg := prior.DetachedSnowKg
			if phase.kind == wetstep.SimpleIcebergContact {
				kg = prior.IcebergKg
			}
			switch {
			case deferred[key].OpenSnowMeltReceiptID != "" && !attempted[key]:
				blocked.add(kg)
				if view.FirstDeferredNode == nil {
					index := node
					view.FirstDeferredNode = &index
					view.FirstOpenSnowSnowReceipt = deferred[key].OpenSnowMeltReceiptID
				}
			case meltAt[key]:
				melted.add(kg)
			case nodesWithGrants[key]:
				noMelt.add(kg)
			case kg > 0:
				noGrant.add(kg)
			}
		}
		view.DeferredForOpenSnow, view.NoProvenPositiveWindow = blocked.report(), noGrant.report()
		view.AuthorizedButNoMelt, view.PartlyOrFullyMelted = noMelt.report(), melted.report()
		out[phase.name] = view
	}
	return out, nil
}
