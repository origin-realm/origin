// Vision is the sovereign's gift of sight —
// the eighth step of the tick, now kept within the kernel.
// A soul may know the world only as the world reveals itself to it:
// itself, and those beings within the reach of its senses.
// The kernel meant here is the legacy Sovereign that Perceive hangs on, not
// package kernel; this sight is not on the Realm path.
package genesis

import (
	"math"

	"github.com/origin-realm/origin"
)

// Vision is what a soul may know of the world at one moment.
// It is a copy, not a window — what is beheld cannot be altered by the beholder.
type Vision struct {
	Moment origin.Moment
	Self   BeingView
	Nearby []BeingView
}

// BeingView is one soul's sight of another being, or of itself.
// It carries only what the senses may carry; nothing more is told.
type BeingView struct {
	Sigil     origin.Sigil
	Name      string
	Archetype string
	Position  origin.Position
	Health    float64
	Morale    float64
	Faction   string
	Role      string
	Distance  float64
}

// Perceive beholds the world as a given soul may see it, within a horizon.
// Those beyond the horizon are unseen; those dissolved are already gone.
// The returned vision is a snapshot, safe to hold beyond the sovereign's locks.
func (s *Sovereign) Perceive(sigil origin.Sigil, horizon float64) *Vision {
	s.mu.Lock()
	defer s.mu.Unlock()

	self := s.firmament.Behold(sigil)
	if self == nil {
		return nil
	}

	vision := &Vision{
		Moment: s.moment,
		Self:   viewOf(self, 0),
	}

	selfPos := getPosition(self)
	for _, being := range s.firmament.Congregation() {
		if being.Sigil == sigil || being.Dissolved != nil {
			continue
		}
		dist := distance(getPosition(being), selfPos)
		if dist > horizon {
			continue
		}
		vision.Nearby = append(vision.Nearby, viewOf(being, dist))
	}

	return vision
}

// viewOf renders one being as another may behold it.
func viewOf(being *origin.Being, dist float64) BeingView {
	return BeingView{
		Sigil:     being.Sigil,
		Name:      getStringComp(being, "name"),
		Archetype: being.Archetype,
		Position:  getPosition(being),
		Health:    getFloatComp(being, "health"),
		Morale:    getFloatComp(being, "morale"),
		Faction:   getStringComp(being, "faction"),
		Role:      getStringComp(being, "role"),
		Distance:  dist,
	}
}

// getPosition reveals a being's place in the firmament, if it has one.
func getPosition(being *origin.Being) origin.Position {
	if being == nil {
		return origin.Position{}
	}
	if comp, present := being.Components["position"]; present {
		if pos, ok := comp.Value.(origin.Position); ok {
			return pos
		}
	}
	return origin.Position{}
}

// getFloatComp measures a being's component, if the measure is a number.
func getFloatComp(being *origin.Being, name string) float64 {
	if being == nil {
		return 0
	}
	if comp, present := being.Components[name]; present {
		if value, ok := comp.Value.(float64); ok {
			return value
		}
	}
	return 0
}

// getStringComp reads a being's component, if it speaks in words.
func getStringComp(being *origin.Being, name string) string {
	if being == nil {
		return ""
	}
	if comp, present := being.Components[name]; present {
		if value, ok := comp.Value.(string); ok {
			return value
		}
	}
	return ""
}

// distance measures the space between two points of the firmament.
func distance(a, b origin.Position) float64 {
	dx := a.X - b.X
	dy := a.Y - b.Y
	dz := a.Z - b.Z
	return math.Sqrt(dx*dx + dy*dy + dz*dz)
}
