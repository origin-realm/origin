package dynamicsea

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

// Node is a homogeneous, finite sensible-heat store. Capacity already includes
// the actual carrier mass. Zero capacity and zero temperature mean absent;
// there is no implied 271 K water temperature behind an absent surface.
type Node struct {
	TemperatureK  float64
	CapacityJPerK float64
	uncertaintyK  float64 // Representation only: one whole J plus temperature arithmetic roundoff.
}

func NewNode(temperatureK, capacityJPerK float64) (Node, error) {
	node := Node{TemperatureK: temperatureK, CapacityJPerK: capacityJPerK}
	return node, validateNode(node)
}

// LiquidNode and IceNode share Column's phase/reference diagnosis. In
// particular liquid capacity uses the current liquid mass and cp_FE=4089.75,
// while ice uses 2050 J/(kg K). The ice value is bulk temperature, not its skin.
func LiquidNode(column Column) (Node, error) {
	d, err := Diagnose(column)
	if err != nil {
		return Node{}, err
	}
	if !d.HasLiquid {
		return Node{}, nil
	}
	return materialNode(d.LiquidK, d.LiquidCapacityJPerK)
}

func IceNode(column Column) (Node, error) {
	d, err := Diagnose(column)
	if err != nil {
		return Node{}, err
	}
	if !d.HasIce {
		return Node{}, nil
	}
	return materialNode(d.IceK, d.IceCapacityJPerK)
}

func materialNode(temperature, capacity float64) (Node, error) {
	node, err := NewNode(temperature, capacity)
	// Relative 0°C enthalpy, actual carrier mass and a floating division
	// enter Diagnose. Different masses encoded at equal temperature can
	// therefore land on neighboring float64 values despite identical input
	// temperature. A massive store could amplify that into many false joules.
	// Treat overlapping representation intervals as no resolvable gradient.
	node.uncertaintyK = 1/capacity + 4*(math.Nextafter(temperature, math.Inf(1))-temperature)
	return node, err
}

type SurfaceKind uint8

const (
	OpenWaterSurface SurfaceKind = iota
	FloatingIceSurface
	FixedShelfSurface
)

// SurfaceNode selects only the genuinely exposed material. An absent face
// produces no node; an occupied face without its named phase is inconsistent.
// A fixed shelf must receive its own host-supplied temperature/capacity. No
// shelf capacity or temperature is inferred from the ocean beneath it.
func SurfaceNode(kind SurfaceKind, exposedAreaM2 int64, column Column, shelf Node) (Node, error) {
	if kind > FixedShelfSurface || exposedAreaM2 < 0 {
		return Node{}, fmt.Errorf("dynamic sea: invalid exposed surface")
	}
	if exposedAreaM2 == 0 {
		return Node{}, nil
	}
	var node Node
	var err error
	switch kind {
	case OpenWaterSurface:
		node, err = LiquidNode(column)
	case FloatingIceSurface:
		node, err = IceNode(column)
	case FixedShelfSurface:
		node, err = NewNode(shelf.TemperatureK, shelf.CapacityJPerK)
	}
	if err != nil {
		return Node{}, err
	}
	if node.CapacityJPerK == 0 {
		return Node{}, fmt.Errorf("dynamic sea: exposed surface has no named heat carrier")
	}
	return node, nil
}

// ExchangeResult is one signed integer transaction, not two independently
// rounded fluxes. The host adds FromDeltaJ and ToDeltaJ to the selected stores.
// Positive ToDeltaJ means heat went from from to to; the reverse is permitted.
type ExchangeResult struct {
	FromDeltaJ model.WideJ
	ToDeltaJ   model.WideJ
}

// Exchange solves two finite heat capacities with backward-Euler sensible
// exchange. conductanceWPerK is G for the whole contact, already area-scaled:
//
// q = (Tfrom-Tto) / (1/Cfrom + 1/Cto + 1/(G*dt)).
//
// contactAreaM2 is an exposure guard only and MUST NOT multiply G again. The
// host constructs G=h*area exactly once when it starts with h in W/(m² K).
// Missing node/contact, zero G, zero dt and equal T all give exact zero. No
// latent transfer, cloud/LW source, phase switch or hidden ocean coupling occurs.
func Exchange(from, to Node, conductanceWPerK, seconds float64, contactAreaM2 int64) (ExchangeResult, error) {
	if err := validateNode(from); err != nil {
		return ExchangeResult{}, err
	}
	if err := validateNode(to); err != nil {
		return ExchangeResult{}, err
	}
	if !finiteBoundary(conductanceWPerK) || !finiteBoundary(seconds) || conductanceWPerK < 0 || seconds < 0 || contactAreaM2 < 0 {
		return ExchangeResult{}, fmt.Errorf("dynamic sea: invalid sensible contact or duration")
	}
	difference := from.TemperatureK - to.TemperatureK
	if from.CapacityJPerK == 0 || to.CapacityJPerK == 0 || contactAreaM2 == 0 ||
		conductanceWPerK == 0 || seconds == 0 || math.Abs(difference) <= from.uncertaintyK+to.uncertaintyK {
		return ExchangeResult{}, nil
	}
	resistance := 1/from.CapacityJPerK + 1/to.CapacityJPerK + 1/(conductanceWPerK*seconds)
	q := difference / resistance
	// Truncate toward zero once, so integer quantization cannot cross the
	// two-body equilibrium for a sub-joule contact. Untransferred heat stays
	// in its original carrier. Conversion checks the signed 128-bit range.
	toJ, err := model.RoundWideJ(math.Trunc(q))
	if err != nil {
		return ExchangeResult{}, err
	}
	fromJ, err := model.NegateWideJ(toJ)
	if err != nil {
		return ExchangeResult{}, err
	}
	return ExchangeResult{FromDeltaJ: fromJ, ToDeltaJ: toJ}, nil
}

func validateNode(node Node) error {
	if !finiteBoundary(node.TemperatureK) || !finiteBoundary(node.CapacityJPerK) || node.CapacityJPerK < 0 ||
		node.CapacityJPerK == 0 && node.TemperatureK != 0 || node.CapacityJPerK > 0 && node.TemperatureK <= 0 {
		return fmt.Errorf("dynamic sea: invalid or unbacked sensible node")
	}
	return nil
}

func finiteBoundary(value float64) bool { return !math.IsNaN(value) && !math.IsInf(value, 0) }
