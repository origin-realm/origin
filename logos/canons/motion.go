// Package canons provides reference law implementations.
// Only universal/reusable canons belong here.
// World-specific laws belong in their world package.
package canons

import (
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/genesis"
)

// Motion is the canon of movement. It governs the verb "move".
type Motion struct{}

func (m *Motion) Name() string      { return "motion" }
func (m *Motion) Governs() []string { return []string{"move"} }

// ShapeOf declares the temporal shape of movement — a step is one moment's
// deed, and takes no longer.
func (m *Motion) ShapeOf(_ string) genesis.TimeShape {
	return genesis.TimeShape{} // instant, by default
}

func (m *Motion) Adjudicate(f *genesis.Firmament, will *origin.Will, _ origin.Moment) (*origin.Decree, error) {
	being := f.Behold(will.Petitioner)
	if being == nil {
		return nil, origin.NewLament(origin.LamentNotFound,
			fmt.Sprintf("petitioner %s does not exist", will.Petitioner))
	}

	posComp, hasPos := being.Components["position"]
	if !hasPos {
		return nil, origin.NewLament(origin.LamentForbidden,
			"being has no position component — cannot move")
	}

	currentPos, ok := posComp.Value.(origin.Position)
	if !ok {
		return nil, origin.NewLament(origin.LamentInternal,
			"position component has invalid type")
	}

	dx, _ := ToFloat(will.Substance["dx"])
	dy, _ := ToFloat(will.Substance["dy"])
	dz, _ := ToFloat(will.Substance["dz"])

	speedComp, hasSpeed := being.Components["speed"]
	maxDist := 1.0
	if hasSpeed {
		if spd, ok := ToFloat(speedComp.Value); ok {
			maxDist = spd
		}
	}

	dist := math.Sqrt(dx*dx + dy*dy + dz*dz)
	if dist > maxDist {
		scale := maxDist / dist
		dx *= scale
		dy *= scale
		dz *= scale
	}

	newPos := origin.Position{
		X: currentPos.X + dx,
		Y: currentPos.Y + dy,
		Z: currentPos.Z + dz,
	}

	return &origin.Decree{
		Seal:       origin.MintSigil(),
		WillSigil:  will.Sigil,
		Petitioner: will.Petitioner,
		Verb:       "move",
		Verdict:    origin.VerdictGranted,
		Canon:      m.Name(),
		Subjects:   []origin.Sigil{will.Petitioner},
		Deltas: []origin.Delta{
			{
				Subject:   will.Petitioner,
				Component: "position",
				Before:    currentPos,
				After:     newPos,
			},
		},
		Ancestry: []origin.Sigil{},
		Enacted:  time.Now(),
	}, nil
}

// ToFloat converts numeric interface values to float64.
// Exported for use by world-specific canons.
func ToFloat(v interface{}) (float64, bool) {
	switch val := v.(type) {
	case float64:
		return val, true
	case float32:
		return float64(val), true
	case int:
		return float64(val), true
	case int64:
		return float64(val), true
	case uint64:
		return float64(val), true
	case json.Number:
		if n, err := val.Float64(); err == nil && !math.IsInf(n, 0) && !math.IsNaN(n) {
			return n, true
		}
		return 0, false
	default:
		return 0, false
	}
}
