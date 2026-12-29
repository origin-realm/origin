package v3audit

import (
	"fmt"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

func (a *WetAuditor) applySimplePhases(stocks []simpleStock, posts []wetstep.PostingReceipt, windows []wetstep.PhaseWindow, receipts []wetstep.PhaseReceipt, flotation []wetstep.SimpleFlotationReceipt, cursor *int) error {
	if len(windows) != len(receipts) {
		return fmt.Errorf("V3 simple audit: missing/extra local phase receipts")
	}
	used := make(map[int]bool)
	for _, r := range posts {
		if r.Accepted && r.Kind == wetstep.PaidPhase {
			used[r.Node] = true
		}
	}
	for i, w := range windows {
		if w.Node < 0 || w.Node >= len(stocks) || a.nodes[w.Node].Class != wetstep.CertifiedOpen || used[w.Node] || receipts[i].Node != w.Node || w.Limits.FreezeKg < 0 || w.Limits.MeltKg < 0 {
			return fmt.Errorf("V3 simple audit: phase %d changed support/order/authority", i)
		}
		used[w.Node] = true
		prior := stocks[w.Node].floatOpening()
		if err := checkPhase(&stocks[w.Node].core, w, receipts[i]); err != nil {
			return fmt.Errorf("V3 simple audit phase node %d: %w", w.Node, err)
		}
		want, err := simpleFlotation(a.nodes[w.Node], w.Node, "phase-window", prior, &stocks[w.Node])
		if err != nil {
			return err
		}
		if err := takeSimpleFlotation(want, flotation, cursor); err != nil {
			return err
		}
		if err := validateSimple(a.nodes[w.Node], &stocks[w.Node]); err != nil {
			return err
		}
	}
	if *cursor != len(flotation) {
		return fmt.Errorf("V3 simple audit: extra/unordered flotation receipt at %d", *cursor)
	}
	return nil
}
