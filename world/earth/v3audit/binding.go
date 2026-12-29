package v3audit

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

type terrainPin struct {
	id              int
	origin          runoff.RunoffOrigin
	area            int64
	mayEvaporate    bool
	capacity        *big.Int
	next            *runoff.Receiver
	marineRoute     string
	sillMM          int64
	localRunoffOnly bool
	initialHeadMM   int64
}
type originPart struct {
	index int
	area  int64
}
type exposure struct {
	id, kind, index int
	area            int64
}

const (
	bareExposure = iota + 1
	fixedExposure
	wetExposure
)

// Auditor retains immutable projections of independently loaded geometry.
// It is read-only after construction and may audit concurrent candidates.
type Auditor struct {
	wholeIceContact    bool
	wet                *WetAuditor
	terrainSHA, iceSHA string
	terrain            []terrainPin
	terrainIndex       map[int]int
	waterHead          []waterHeadPoint // nil for the legacy, static D4 contract
	ice                []water.IceSupport
	iceIndex           map[int]int
	origins            map[runoff.RunoffOrigin][]originPart
	wetByCell          map[int][]int
}

// NewWholeM2 uses the measured whole-area posting contract. New remains the
// legacy verification identity for reproducing older preflight archives.
func NewWholeM2(topology *wetstep.Topology, routes []wetstep.RouteBinding, terrain runoff.RunoffBinding, ice water.IceSupportsV3) (*Auditor, error) {
	a, err := New(topology, routes, terrain, ice)
	if err != nil {
		return nil, err
	}
	a.wholeIceContact = true
	return a, nil
}

// New binds the exact parsed terrain/ice assets, not a receipt's claim about
// where its water came from. The route-source seed is independently encoded.
func New(topology *wetstep.Topology, routes []wetstep.RouteBinding, terrain runoff.RunoffBinding, ice water.IceSupportsV3) (*Auditor, error) {
	if topology == nil || !digest(terrain.SourceSHA256) || !digest(ice.SourceSHA256) || terrain.CoastManifestSHA256 != topology.SHA256() || ice.CoastSHA256 != topology.SHA256() || terrain.IceSupportManifestSHA256 != ice.SupportSHA256 {
		return nil, fmt.Errorf("V3 audit: immutable terrain/ice/coast identities disagree")
	}
	seed := sha256.Sum256([]byte("soliii-globe-v3-route-sources/1\n" + terrain.SourceSHA256 + "\n" + ice.SourceSHA256 + "\n"))
	wet, err := NewWet(topology, hex.EncodeToString(seed[:]), routes)
	if err != nil {
		return nil, err
	}
	n := len(terrain.Graph.Nodes)
	a := &Auditor{wet: wet, terrainSHA: terrain.SourceSHA256, iceSHA: ice.SourceSHA256,
		terrain: make([]terrainPin, 0, n), terrainIndex: make(map[int]int, n),
		iceIndex: make(map[int]int), origins: make(map[runoff.RunoffOrigin][]originPart), ice: slices.Clone(ice.Supports), wetByCell: make(map[int][]int)}
	// These are immutable audit-owned values. Do not allocate identical
	// zero capacities or a separate heap object for every D4 receiver.
	zeroCapacity := new(big.Int)
	receivers := make([]runoff.Receiver, n)
	for i, s := range wet.nodes {
		a.wetByCell[s.Cell] = append(a.wetByCell[s.Cell], i)
	}
	expected := make(map[string]wetstep.RouteBinding)
	for i, s := range a.ice {
		if s.ID < 0 || s.AreaM2 <= 0 || s.Cell < 0 || s.SourcePoints <= 0 || (s.Kind != water.GroundedIceSupport && s.Kind != water.ShelfIceSupport) || (i > 0 && a.ice[i-1].ID >= s.ID) {
			return nil, fmt.Errorf("V3 audit: unordered or invalid fixed-ice support")
		}
		a.iceIndex[s.ID] = i
		if s.Calving != nil {
			copy := *s.Calving
			a.ice[i].Calving = &copy
			r := wetstep.RouteBinding{ID: copy.SupportEvidenceID, SourceSurfaceID: s.ID, WetNodeID: copy.WetNodeID, Kind: wetstep.CalvedIceberg}
			if _, exists := expected[r.ID]; exists {
				return nil, fmt.Errorf("V3 audit: duplicate route evidence")
			}
			expected[r.ID] = r
		}
	}
	seenRaw := make(map[int]bool)
	for i, node := range terrain.Graph.Nodes {
		if node.ID < 0 || len(node.Members) == 0 {
			return nil, fmt.Errorf("V3 audit: missing terrain support")
		}
		if _, exists := a.terrainIndex[node.ID]; exists {
			return nil, fmt.Errorf("V3 audit: duplicate terrain source")
		}
		a.terrainIndex[node.ID] = i
		p := terrainPin{id: node.ID, mayEvaporate: node.MayEvaporate}
		if node.CapacityKg != nil {
			if node.CapacityKg.Sign() == 0 {
				p.capacity = zeroCapacity
			} else {
				p.capacity = new(big.Int).Set(node.CapacityKg)
			}
		}
		if node.Next != nil {
			receivers[i] = *node.Next
			p.next = &receivers[i]
		}
		for k, point := range node.Members {
			if point.ID < 0 || point.ID >= len(ice.RawSupportID) || seenRaw[point.ID] || point.AreaM2 <= 0 || point.CellID < 0 {
				return nil, fmt.Errorf("V3 audit: overlapping/absent raw terrain ownership")
			}
			seenRaw[point.ID] = true
			iceID := -1
			if point.Surface == runoff.GroundedIceSurface || point.Surface == runoff.ShelfTopSurface {
				iceID = int(ice.RawSupportID[point.ID])
				if _, ok := a.iceIndex[iceID]; !ok {
					return nil, fmt.Errorf("V3 audit: fixed terrain has no ice source")
				}
			}
			origin := runoff.RunoffOrigin{CellID: point.CellID, Surface: point.Surface, IceSupportID: iceID}
			if k == 0 {
				p.origin = origin
			} else if p.origin != origin {
				return nil, fmt.Errorf("V3-A audit: one terrain pool hides different thermal owners")
			}
			p.area += point.AreaM2
		}
		parts := a.origins[p.origin]
		a.origins[p.origin] = append(parts, originPart{i, p.area})
		if p.next != nil && p.next.Kind == runoff.MarineReceiver {
			if node.Exit == nil {
				return nil, fmt.Errorf("V3 audit: marine outlet has no actual edge")
			}
			p.sillMM = node.Members[0].ElevationMM
			prefix := "orog-d4/"
			if sill, initial, datum, local := terrain.Drainage.LocalHeadAt(node.ID); local {
				row, exists := terrain.Drainage.At(node.ID)
				if !exists || row.Kind != runoff.DrainageLocalMarineClosed || row.WetRawID != node.Exit.ToMeshID ||
					len(node.Members) != 1 || p.origin.Surface != runoff.BareLandSurface || datum == "" ||
					sill != p.sillMM || initial >= sill || p.next.NodeID < 0 || p.next.NodeID >= len(wet.nodes) ||
					wet.nodes[p.next.NodeID].Class != wetstep.UnknownClosed || wet.nodes[p.next.NodeID].SourceBasin != p.next.BasinID {
					return nil, fmt.Errorf("V3 audit: unproved local runoff outlet for terrain source %d", node.ID)
				}
				p.localRunoffOnly, p.initialHeadMM = true, initial
				prefix = localRunoffPrefix
			}
			p.marineRoute = fmt.Sprintf("%s%s/%d/%d/%d/%d", prefix, terrain.SourceSHA256, node.ID, node.Exit.ToMeshID, p.next.BasinID, p.next.NodeID)
			kind := wetstep.Runoff
			if node.Surface == runoff.ShelfTopSurface {
				kind = wetstep.ShelfDrain
			}
			r := wetstep.RouteBinding{ID: p.marineRoute, SourceSurfaceID: node.ID, WetNodeID: p.next.NodeID, Kind: kind, LocalRunoffOnly: p.localRunoffOnly}
			if _, exists := expected[r.ID]; exists {
				return nil, fmt.Errorf("V3 audit: duplicate route evidence")
			}
			expected[r.ID] = r
		}
		a.terrain = append(a.terrain, p)
	}
	if len(expected) != len(routes) {
		return nil, fmt.Errorf("V3 audit: complete supplied route list differs from immutable sources")
	}
	for _, r := range routes {
		if expected[r.ID] != r {
			return nil, fmt.Errorf("V3 audit: route %q is not source-bound", r.ID)
		}
	}
	if terrain.Drainage.IceSurfaceRouting() {
		if err := a.checkIceDrainageGeometry(terrain); err != nil {
			return nil, err
		}
	}
	if terrain.WaterSurfaceHead {
		a.waterHead, err = bindWaterHead(terrain.Graph, len(ice.RawSupportID))
		if err != nil {
			return nil, err
		}
	}
	return a, nil
}

func (a *Auditor) sites(layout model.Grid) ([][]exposure, error) {
	groups := make([][]exposure, len(layout.Cells))
	next := 0
	iceByCell := make([][]int, len(groups))
	wetByCell := make([][]int, len(groups))
	for i, s := range a.ice {
		if s.Cell >= len(groups) {
			return nil, fmt.Errorf("V3 audit: ice parent out of range")
		}
		iceByCell[s.Cell] = append(iceByCell[s.Cell], i)
	}
	for i, s := range a.wet.nodes {
		if s.Cell >= len(groups) {
			return nil, fmt.Errorf("V3 audit: wet parent out of range")
		}
		wetByCell[s.Cell] = append(wetByCell[s.Cell], i)
	}
	for cell, c := range layout.Cells {
		if !c.JointKnown || c.AreaM2 <= 0 || c.Row != cell/layout.Cols || c.Col != cell%layout.Cols {
			return nil, fmt.Errorf("V3 audit: joint layout changed")
		}
		add := func(kind, index int, area int64) {
			groups[cell] = append(groups[cell], exposure{next, kind, index, area})
			next++
		}
		if c.LandNoIceM2 > 0 {
			add(bareExposure, cell, c.LandNoIceM2)
		}
		var grounded, shelf, open int64
		for _, i := range iceByCell[cell] {
			s := a.ice[i]
			add(fixedExposure, i, s.AreaM2)
			if s.Kind == water.GroundedIceSupport {
				grounded += s.AreaM2
			} else {
				shelf += s.AreaM2
			}
		}
		for _, i := range wetByCell[cell] {
			s := a.wet.nodes[i]
			if s.Class != wetstep.UnderFixedShelf {
				add(wetExposure, i, s.AreaM2)
				open += s.AreaM2
			}
		}
		if grounded != c.LandIceM2 || shelf != c.NonLandIceM2 || open != c.OpenSeaM2 || c.LandNoIceM2+grounded+shelf+open != c.AreaM2 {
			return nil, fmt.Errorf("V3 audit: disjoint support areas fail parent %d", cell)
		}
	}
	return groups, nil
}
