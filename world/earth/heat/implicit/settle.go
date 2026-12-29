package implicit

import (
	"fmt"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

// Round both positive and negative face fluxes with the same half-open bins
// [k−1/2,k+1/2), so the difference of the two rounded faces of a cell is
// either the floor or the ceil of its unrounded net flux. This avoids a
// two-quantum tie error from rounding ±0.5 away from zero in both directions.
func nearest(value float64) float64 {
	whole := math.Floor(value)
	if value-whole >= 0.5 {
		return whole + 1
	}
	return whole
}

func exactInt64(v int64) model.WideJ {
	return model.WideJ{High: v >> 63, Low: uint64(v)}
}

func (s *Solver) settleLine(out *model.AirTransfer, work *lineWork, start, stride int, faces []int, nodes, origin int, periodic bool) error {
	for i := range faces {
		index := (i + origin) % nodes
		faceIndex := faces[index]
		dry, err := model.RoundWideJ(nearest(work.dry[i]))
		if err != nil {
			return fmt.Errorf("face %d dry energy: %w", faceIndex, err)
		}
		wet := nearest(work.wet[i])
		if !finite(wet) || wet <= -math.Ldexp(1, 63) || wet >= math.Ldexp(1, 63) {
			return fmt.Errorf("face %d vapor flux not representable in signed kg", faceIndex)
		}
		wetKg := int64(wet)
		work.dryFlux[i], work.wetFlux[i] = dry, wetKg
		face := &out.Faces[faceIndex]
		if start+index*stride != face.From { // The physical eastward seam is reversed in canonical storage.
			dry, err = model.NegateWideJ(dry)
			if err != nil {
				return fmt.Errorf("face %d dry energy orientation: %w", faceIndex, err)
			}
			wetKg = -wetKg
		}
		face.DryAirJ, face.VaporKg = dry, wetKg
	}
	for i := range nodes {
		var inboundJ, outboundJ model.WideJ
		var inboundKg, outboundKg int64
		if i > 0 || periodic {
			previous := (i + len(faces) - 1) % len(faces)
			inboundJ, inboundKg = work.dryFlux[previous], work.wetFlux[previous]
		}
		if i < len(faces) {
			outboundJ, outboundKg = work.dryFlux[i], work.wetFlux[i]
		}
		index := start + ((i+origin)%nodes)*stride
		if err := settleCell(out, index, s.columns[index].area, inboundJ, outboundJ, inboundKg, outboundKg); err != nil {
			return fmt.Errorf("cell %d: %w", index, err)
		}
	}
	return nil
}

func settleCell(out *model.AirTransfer, index int, area int64, incomingJ, outgoingJ model.WideJ, incomingKg, outgoingKg int64) error {
	// Settle the net, not sequentially debiting each neighboring face. A
	// column can forward simultaneous inflow but cannot end below zero.
	if incomingJ != outgoingJ {
		minusOut, err := model.NegateWideJ(outgoingJ)
		if err != nil {
			return err
		}
		net, err := model.AddWideJ(incomingJ, minusOut)
		if err != nil {
			return err
		}
		delta, err := model.EnergyFromWideJ(net, area)
		if err != nil {
			return err
		}
		result, err := model.AddEnergy(out.Air[index], delta, area)
		if err != nil {
			return err
		}
		if result.Jm2 < 0 {
			return fmt.Errorf("dry sensible-energy inventory below zero")
		}
		out.Air[index] = result
	}
	if incomingKg != outgoingKg {
		net, err := model.AddWideJ(exactInt64(incomingKg), exactInt64(-outgoingKg))
		if err != nil {
			return err
		}
		updated, err := model.AddWideJ(exactInt64(out.VaporKg[index]), net)
		if err != nil {
			return err
		}
		if updated.High != 0 || updated.Low > math.MaxInt64 {
			return fmt.Errorf("vapor inventory outside nonnegative signed kg")
		}
		out.VaporKg[index] = int64(updated.Low)
	}
	return nil
}
