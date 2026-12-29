package spec

import (
	"fmt"
	"strings"
)

// QuantityConstraintEndpoint is a limiting measurement in its original
// writing. Index identifies the zero-based input to IntersectQuantities.
type QuantityConstraintEndpoint struct {
	Measurement Measurement
	Inclusive   bool
	Index       int
}

// QuantityIntersection gives the tightest lower and upper endpoints. A nil
// side is unbounded. When Empty is true, the endpoints explain the conflict.
// This is a derived result, not a new canonical quantity writing.
type QuantityIntersection struct {
	Lower *QuantityConstraintEndpoint
	Upper *QuantityConstraintEndpoint
	Empty bool
}

type quantityConstraintCut struct {
	endpoint QuantityConstraintEndpoint
	lower    bool
}

// IntersectQuantities finds the values that satisfy every bound and closed
// interval. It uses AsQuantity to admit each input under book. An empty list,
// other quantity writings, and intervals with reversed ends are errors.
//
// All endpoints must have the same nonblank unit and compare exactly at the
// finest input position under Measurement.Compare, even if they do not limit
// the result. Each selected endpoint preserves its original measurement.
// Of equal limits, the stricter cut wins; then the finer writing wins; then
// the earliest input wins.
func IntersectQuantities(book string, constraints ...Quantity) (QuantityIntersection, error) {
	if len(constraints) == 0 {
		return QuantityIntersection{}, fmt.Errorf("quantity intersection requires at least one constraint")
	}

	var cuts []quantityConstraintCut
	for index, constraint := range constraints {
		quantity, err := AsQuantity(constraint, book)
		if err != nil {
			return QuantityIntersection{}, fmt.Errorf("constraint %d: %w", index, err)
		}
		switch quantity.Word {
		case "bound":
			cuts = append(cuts, quantityConstraintCut{
				endpoint: QuantityConstraintEndpoint{
					Measurement: *quantity.Value,
					Inclusive:   quantity.Inclusivity == "inclusive",
					Index:       index,
				},
				lower:    quantity.Side == "lower",
			})
		case "interval":
			lower, upper := quantity.Ends[0], quantity.Ends[1]
			order, err := lower.Compare(upper)
			if err != nil {
				return QuantityIntersection{}, fmt.Errorf("constraint %d interval endpoints: %w", index, err)
			}
			if order > 0 {
				return QuantityIntersection{}, fmt.Errorf("constraint %d interval has reversed endpoints", index)
			}
			cuts = append(cuts,
				quantityConstraintCut{
					endpoint: QuantityConstraintEndpoint{Measurement: lower, Inclusive: true, Index: index},
					lower:    true,
				},
				quantityConstraintCut{
					endpoint: QuantityConstraintEndpoint{Measurement: upper, Inclusive: true, Index: index},
				},
			)
		default:
			return QuantityIntersection{}, fmt.Errorf("constraint %d: quantity word %q is not a bound or interval", index, quantity.Word)
		}
	}

	finest := cuts[0].endpoint
	for _, cut := range cuts[1:] {
		if cut.endpoint.Measurement.Position > finest.Measurement.Position {
			finest = cut.endpoint
		}
	}
	scale := Measurement{Position: finest.Measurement.Position, Unit: finest.Measurement.Unit}
	for _, cut := range cuts {
		if strings.TrimSpace(cut.endpoint.Measurement.Unit) == "" {
			return QuantityIntersection{}, fmt.Errorf("constraint %d endpoint has no unit", cut.endpoint.Index)
		}
		if _, err := cut.endpoint.Measurement.Compare(scale); err != nil {
			return QuantityIntersection{}, fmt.Errorf("constraint %d endpoint on common scale from constraint %d: %w", cut.endpoint.Index, finest.Index, err)
		}
	}

	var lower, upper *QuantityConstraintEndpoint
	for index := range cuts {
		cut := &cuts[index]
		tightest := &upper
		if cut.lower {
			tightest = &lower
		}
		if *tightest == nil {
			*tightest = &cut.endpoint
			continue
		}
		tighter, err := tighterQuantityCut(cut, *tightest)
		if err != nil {
			return QuantityIntersection{}, err
		}
		if tighter {
			*tightest = &cut.endpoint
		}
	}

	var result QuantityIntersection
	if lower != nil {
		endpoint := *lower
		result.Lower = &endpoint
	}
	if upper != nil {
		endpoint := *upper
		result.Upper = &endpoint
	}
	if lower != nil && upper != nil {
		order, err := lower.Measurement.Compare(upper.Measurement)
		if err != nil {
			return QuantityIntersection{}, fmt.Errorf("constraint %d lower and constraint %d upper: %w", lower.Index, upper.Index, err)
		}
		result.Empty = order > 0 || (order == 0 && !(lower.Inclusive && upper.Inclusive))
	}
	return result, nil
}

// Cuts arrive in input order, so replacing only for a strictly stronger
// choice also keeps the earliest input on a complete tie.
func tighterQuantityCut(cut *quantityConstraintCut, current *QuantityConstraintEndpoint) (bool, error) {
	order, err := cut.endpoint.Measurement.Compare(current.Measurement)
	if err != nil {
		return false, fmt.Errorf("constraint %d and constraint %d endpoints: %w", cut.endpoint.Index, current.Index, err)
	}
	if order != 0 {
		if cut.lower {
			return order > 0, nil
		}
		return order < 0, nil
	}
	if cut.endpoint.Inclusive != current.Inclusive {
		return !cut.endpoint.Inclusive, nil
	}
	return cut.endpoint.Measurement.Position > current.Measurement.Position, nil
}
