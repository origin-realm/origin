package v3audit

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

type WetAuditor struct {
	graphSHA, stateSHA, routeSHA string
	nodes                        []wetstep.Support
	faces                        []freesurface.Face
	routes                       map[string]wetstep.RouteBinding
}

const localRunoffPrefix = "lgm-local/"

// NewWet binds public, already source-verified geometry and route evidence.
// A posting cannot enlarge this authority by naming a new route ID.
func NewWet(graph *wetstep.Topology, routeSourceSHA string, routes []wetstep.RouteBinding) (*WetAuditor, error) {
	if graph == nil {
		return nil, fmt.Errorf("V3 audit: missing wet topology")
	}
	a := &WetAuditor{graphSHA: graph.SHA256(), nodes: graph.Nodes(), faces: graph.Faces(), routes: make(map[string]wetstep.RouteBinding, len(routes))}
	if !digest(a.graphSHA) || len(a.nodes) == 0 {
		return nil, fmt.Errorf("V3 audit: topology has no verified source identity or supports")
	}
	for i, n := range a.nodes {
		if n.Cell < 0 || n.AreaM2 <= 0 || (n.Class != wetstep.CertifiedOpen && n.Class != wetstep.UnknownClosed && n.Class != wetstep.UnderFixedShelf) {
			return nil, fmt.Errorf("V3 audit: invalid wet support %d", i)
		}
	}
	for i, f := range a.faces {
		if f.From < 0 || f.To < 0 || f.From >= len(a.nodes) || f.To >= len(a.nodes) || f.From == f.To || f.WetLengthM <= 0 || f.DistanceM <= 0 ||
			math.IsNaN(f.WetLengthM) || math.IsNaN(f.DistanceM) || math.IsInf(f.WetLengthM, 0) || math.IsInf(f.DistanceM, 0) {
			return nil, fmt.Errorf("V3 audit: invalid true face %d", i)
		}
		p, q := a.nodes[f.From], a.nodes[f.To]
		if p.Class != wetstep.CertifiedOpen || q.Class != wetstep.CertifiedOpen || p.SourceBasin != q.SourceBasin {
			return nil, fmt.Errorf("V3 audit: true face %d crosses an unproved wet basin", i)
		}
	}
	a.stateSHA = a.stateIdentity()
	if routeSourceSHA == "" && len(routes) == 0 {
		return a, nil
	}
	if !digest(routeSourceSHA) {
		return nil, fmt.Errorf("V3 audit: route source must have its independent digest")
	}
	ordered := append([]wetstep.RouteBinding(nil), routes...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].ID < ordered[j].ID })
	for _, r := range ordered {
		if r.ID == "" || r.SourceSurfaceID < 0 || r.WetNodeID < 0 || r.WetNodeID >= len(a.nodes) {
			return nil, fmt.Errorf("V3 audit: invalid route binding %q", r.ID)
		}
		n := a.nodes[r.WetNodeID]
		localID := strings.HasPrefix(r.ID, localRunoffPrefix)
		if (r.LocalRunoffOnly && (!localID || len(r.ID) == len(localRunoffPrefix) || n.Class != wetstep.UnknownClosed || r.Kind != wetstep.Runoff)) ||
			(!r.LocalRunoffOnly && (localID || n.Class != wetstep.CertifiedOpen ||
				(r.Kind != wetstep.Runoff && r.Kind != wetstep.ShelfDrain && r.Kind != wetstep.CalvedIceberg))) {
			return nil, fmt.Errorf("V3 audit: invalid route binding %q", r.ID)
		}
		if _, exists := a.routes[r.ID]; exists {
			return nil, fmt.Errorf("V3 audit: duplicate route binding %q", r.ID)
		}
		a.routes[r.ID] = r
	}
	raw, err := json.Marshal(ordered)
	if err != nil {
		return nil, err
	}
	h := sha256.New()
	h.Write([]byte("origin.earth.wetstep.route-index/1\x00" + a.graphSHA + routeSourceSHA))
	h.Write(raw)
	a.routeSHA = hex.EncodeToString(h.Sum(nil))
	return a, nil
}

// RouteSHA256 reports the independently encoded, source-bound wet route index.
func (a *WetAuditor) RouteSHA256() string { return a.routeSHA }

// CheckSimpleState verifies a loaded Simple wet cut against bound materials
// without reconstructing any opening state or running a day.
func (a *WetAuditor) CheckSimpleState(s wetstep.State) error {
	return a.checkSimpleState(s)
}

func digest(value string) bool {
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size && hex.EncodeToString(decoded) == value
}

func (a *WetAuditor) checkState(state wetstep.State) error {
	if state.Scheme != "origin.earth.wetstep/1" || state.GraphSHA256 != a.stateSHA || state.RouteSHA256 != a.routeSHA || len(state.Nodes) != len(a.nodes) || len(state.PressureRemainderKg) != len(a.faces) {
		return fmt.Errorf("V3 audit: wet state changed scheme, graph, route binding or shape")
	}
	for i, stock := range state.Nodes {
		p := stockPools(stock)
		if err := validatePools(a.nodes[i], &p); err != nil {
			return fmt.Errorf("V3 audit wet node %d: %w", i, err)
		}
	}
	for i, r := range state.PressureRemainderKg {
		if math.IsNaN(r) || math.IsInf(r, 0) || math.Abs(r) >= 1 {
			return fmt.Errorf("V3 audit: invalid pressure fraction at face %d", i)
		}
	}
	return nil
}

// The physical graph identity is distinct from its source manifest hash.
// Independently encode the documented v1 pressure graph, including ordered
// face geometry and opening reference loads; do not trust an incoming state.
func (a *WetAuditor) stateIdentity() string {
	h := sha256.New()
	h.Write([]byte("origin.earth.free-surface.overdamped0C/1\x00" + a.graphSHA))
	var word [8]byte
	put := func(v uint64) { binary.LittleEndian.PutUint64(word[:], v); h.Write(word[:]) }
	put(uint64(len(a.nodes)))
	for _, n := range a.nodes {
		put(uint64(n.AreaM2))
		put(uint64(n.AreaM2 * 50_000))
		put(uint64(n.SourceBasin))
		if n.Class == wetstep.CertifiedOpen {
			put(1)
		} else {
			put(0)
		}
	}
	put(uint64(len(a.faces)))
	for _, f := range a.faces {
		put(uint64(f.From))
		put(uint64(f.To))
		put(math.Float64bits(f.WetLengthM))
		put(math.Float64bits(f.DistanceM))
		put(math.Float64bits(f.SillWetDepthM))
		put(uint64(len(f.ChannelEvidenceID)))
		h.Write([]byte(f.ChannelEvidenceID))
	}
	return hex.EncodeToString(h.Sum(nil))
}
