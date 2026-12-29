package wetstep

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// RouteBinding comes from a verified upstream route asset. A claim in a
// posting does not itself add or change a route. The host must verify the
// route asset and bind its digest before exposing the wet solver.
type RouteBinding struct {
	ID              string
	SourceSurfaceID int
	WetNodeID       int
	Kind            PostingKind
	LocalRunoffOnly bool `json:",omitempty"` // Admission to one closed node, not an ocean face.
}

const localRunoffPrefix = "lgm-local/"

func acceptsRoute(n Support, route RouteBinding) bool {
	if route.LocalRunoffOnly {
		return route.Kind == Runoff && n.Class == UnknownClosed &&
			strings.HasPrefix(route.ID, localRunoffPrefix) && len(route.ID) > len(localRunoffPrefix)
	}
	if strings.HasPrefix(route.ID, localRunoffPrefix) {
		return false
	}
	switch route.Kind {
	case Runoff, ShelfDrain, CalvedIceberg:
		return n.Class == CertifiedOpen
	default:
		return false
	}
}

func validateRoutes(graph *Topology, sourceSHA string, routes []RouteBinding) (map[string]RouteBinding, string, error) {
	if sourceSHA == "" && len(routes) == 0 {
		return nil, "", nil
	}
	decoded, err := hex.DecodeString(sourceSHA)
	if err != nil || len(decoded) != sha256.Size || hex.EncodeToString(decoded) != sourceSHA {
		return nil, "", fmt.Errorf("wet step: invalid proved-route source SHA-256")
	}
	ordered := slices.Clone(routes)
	slices.SortFunc(ordered, func(a, b RouteBinding) int { return cmp.Compare(a.ID, b.ID) })
	index := make(map[string]RouteBinding, len(ordered))
	for i, route := range ordered {
		if route.ID == "" || route.SourceSurfaceID < 0 || route.WetNodeID < 0 || route.WetNodeID >= len(graph.support) ||
			!acceptsRoute(graph.support[route.WetNodeID], route) || (i > 0 && ordered[i-1].ID == route.ID) {
			return nil, "", fmt.Errorf("wet step: invalid or repeated proved route %q", route.ID)
		}
		index[route.ID] = route
	}
	encoded, err := json.Marshal(ordered)
	if err != nil {
		return nil, "", err
	}
	key := sha256.New()
	key.Write([]byte("origin.earth.wetstep.route-index/1\x00" + graph.sha + sourceSHA))
	key.Write(encoded)
	return index, hex.EncodeToString(key.Sum(nil)), nil
}
