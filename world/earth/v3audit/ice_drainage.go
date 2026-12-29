package v3audit

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// Independently bind cross-layer edges to the original positive-area ice
// support and an explicit one-face next receiver. Subsequent day audits
// recompute the transfer from old stock and current intake, before crediting
// any neighbor; an arrival cannot traverse a second face that day.
func (a *Auditor) checkIceDrainageGeometry(b runoff.RunoffBinding) error {
	for _, pin := range a.terrain {
		from := pin.origin.Surface
		if from != runoff.BareLandSurface {
			index, found := a.iceIndex[pin.origin.IceSupportID]
			if !found {
				return fmt.Errorf("V3 audit: ice drainage lacks its original support at %d", pin.id)
			}
			ice := a.ice[index]
			if ice.AreaM2 <= 0 || pin.area <= 0 || ice.Cell != pin.origin.CellID ||
				(from == runoff.GroundedIceSurface && ice.Kind != water.GroundedIceSupport) ||
				(from == runoff.ShelfTopSurface && ice.Kind != water.ShelfIceSupport) {
				return fmt.Errorf("V3 audit: ice drainage does not use its original top-surface support at %d", pin.id)
			}
		}
		if domain := b.Drainage.IceRedirectDomain(pin.id); domain != "" {
			if err := a.checkIceFedRedirect(b.Drainage, pin, domain); err != nil {
				return err
			}
		}
		if pin.next == nil || pin.next.Kind != runoff.SurfaceReceiver {
			continue // actual marine permissions are checked against independent wet routes above
		}
		j, present := a.terrainIndex[pin.next.NodeID]
		if !present || !iceDrainageAdjacent(pin.id, pin.next.NodeID, b.Graph.Cols) {
			return fmt.Errorf("V3 audit: ice drainage replaced an original D4 adjacency at %d", pin.id)
		}
		to := a.terrain[j].origin.Surface
		if from == to || (from != runoff.BareLandSurface && to == runoff.BareLandSurface) {
			continue
		}
		if from == runoff.BareLandSurface {
			return fmt.Errorf("V3 audit: ice drainage goes from bare land onto ice at %d", pin.id)
		}
		path, ok := b.Drainage.At(pin.next.NodeID)
		end, hasEnd := a.terrainIndex[path.TerminalRawID]
		if !ok || !hasEnd || (a.terrain[end].origin.Surface != runoff.BareLandSurface && !a.certifiedIceDrain(a.terrain[end])) {
			return fmt.Errorf("V3 audit: ice drainage crossed ice-top kinds without a true bare/open exit at %d", pin.id)
		}
	}
	return nil
}

func (a *Auditor) checkIceFedRedirect(table *runoff.DrainageTable, pin terrainPin, domain string) error {
	path, ok := table.At(pin.id)
	if !ok || pin.origin.Surface == runoff.BareLandSurface {
		return fmt.Errorf("V3 audit: original ice catchment claimed bare or absent source %d", pin.id)
	}
	if path.Evidence.Role != "ice_redirect" {
		if path.Kind != runoff.DrainageEndorheic || path.DestinationID != "modern-endo-hybas-"+domain {
			return fmt.Errorf("V3 audit: unredirected ice source %d no longer reaches its original bare catchment", pin.id)
		}
		return nil
	}
	end, hasEnd := a.terrainIndex[path.TerminalRawID]
	if path.Kind != runoff.DrainageExternal || !hasEnd || !a.certifiedIceTail(a.terrain[end]) || pin.next == nil {
		return fmt.Errorf("V3 audit: redirected ice source %d lacks a verified open marine tail", pin.id)
	}
	if pin.next.Kind == runoff.SurfaceReceiver {
		target := table.IceRedirectDomain(pin.next.NodeID)
		if pin.next.NodeID != path.NextRawID || (target != "" && target != domain) {
			return fmt.Errorf("V3 audit: redirected ice at %d has a different physical face or borrows the other domain", pin.id)
		}
	}
	return nil
}

func (a *Auditor) certifiedIceDrain(pin terrainPin) bool {
	return pin.origin.Surface != runoff.BareLandSurface && a.certifiedIceTail(pin)
}

func (a *Auditor) certifiedIceTail(pin terrainPin) bool {
	return pin.next != nil && pin.next.Kind == runoff.MarineReceiver && !pin.localRunoffOnly &&
		pin.next.NodeID >= 0 && pin.next.NodeID < len(a.wet.nodes) && a.wet.nodes[pin.next.NodeID].Class == wetstep.CertifiedOpen
}

func iceDrainageAdjacent(from, to, cols int) bool {
	if from == to || cols < 2 {
		return false
	}
	switch from / cols {
	case to / cols:
		return (from+1)%cols == to%cols || (to+1)%cols == from%cols
	case to/cols - 1, to/cols + 1:
		return from%cols == to%cols
	}
	return false
}
