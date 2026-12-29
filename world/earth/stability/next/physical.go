package nextgate

import (
	"fmt"
	"maps"
	"math"
	"math/big"
	"strings"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
)

const vaporJPerKg = int64(2_500_000)
const fusionJPerKg = int64(334_000)

// AirBinding consumes the actual frozen B/C binary64 words. In particular
// Capacity is the authoritative rounded 1004*(Md/A), not a recomputed real
// product Cp*Md silently substituted for that already-bound coefficient.
type AirBinding struct {
	AreaM2                                int64
	DryMassBits, CpBits, CapacityJm2KBits uint64
	SourceSHA256                          string
}

func FinalAirField(id, finalHOwner string, columns []AirBinding) (Field, error) {
	f := Field{ID: id, Role: "air-temperature", Kind: Temperature, Alias: finalHOwner, Available: true}
	for _, column := range columns {
		mass, cp, capacity := math.Float64frombits(column.DryMassBits), math.Float64frombits(column.CpBits), math.Float64frombits(column.CapacityJm2KBits)
		if column.AreaM2 <= 0 || !positive(mass) || !positive(capacity) || cp != 1004 || column.SourceSHA256 == "" || math.Float64bits(cp*(mass/float64(column.AreaM2))) != column.CapacityJm2KBits {
			return Field{}, fmt.Errorf("next gate: final-C air has no exact bound Md/Cp/capacity")
		}
		denominator := new(big.Rat).Mul(new(big.Rat).SetFloat64(capacity), new(big.Rat).SetInt64(column.AreaM2))
		f.AreaM2 = append(f.AreaM2, column.AreaM2)
		f.Scale = append(f.Scale, new(big.Rat).Inv(denominator))
	}
	f.Source = "actual final Core.Dry.Heat.Air / bound B capacity; same decoded source columns"
	return f, nil
}

func positive(x float64) bool { return x > 0 && !math.IsNaN(x) && !math.IsInf(x, 0) }

func WholeEnergy(e model.Energy, area int64) (model.WideJ, error) {
	j, err := auditwhole.Energy(e, area)
	if err != nil {
		return model.WideJ{}, err
	}
	return auditwhole.Encode(j)
}

func rawInteger(v model.WideJ) *big.Int {
	return auditwhole.Decode(v)
}

func (f Field) factor(cell int) *big.Rat {
	if f.Kind == Temperature {
		return new(big.Rat).Set(f.Scale[cell])
	}
	numerator := int64(1)
	if f.Kind == Carbon {
		numerator = 1000
	}
	return big.NewRat(numerator, max(1, f.AreaM2[cell]))
}

func (f Field) raw(view View, cell int) (model.WideJ, bool) {
	id := f.ID
	if f.Alias != "" {
		id = f.Alias
	}
	values := view.Values[id]
	if !f.Available || cell >= len(values) {
		return model.WideJ{}, false
	}
	if known, explicit := view.Known[id]; explicit && (cell >= len(known) || !known[cell]) {
		return model.WideJ{}, false
	}
	return values[cell], true
}

func normalize(raw *big.Int, f Field, cell int) *big.Rat {
	return new(big.Rat).Mul(new(big.Rat).SetInt(raw), f.factor(cell))
}

type inventory struct {
	Water, Heat, Carbon *big.Int
	Complete            bool
}

func inventories(fields []Field, view View, cells int) inventory {
	r := inventory{Water: new(big.Int), Heat: new(big.Int), Carbon: new(big.Int), Complete: true}
	for _, f := range fields {
		if f.Kind == Temperature {
			continue
		}
		for cell := 0; cell < cells; cell++ {
			word, ok := f.raw(view, cell)
			if !ok {
				r.Complete = false
				continue
			}
			value := rawInteger(word)
			switch f.Kind {
			case Water:
				r.Water.Add(r.Water, value)
				r.Heat.Add(r.Heat, new(big.Int).Mul(value, big.NewInt(f.LatentJPerKg)))
			case Carbon:
				r.Carbon.Add(r.Carbon, value)
			case Heat:
				r.Heat.Add(r.Heat, value)
			}
		}
	}
	return r
}

func phaseForRole(role string) (int64, bool) {
	switch role {
	case "vapor":
		return vaporJPerKg, true
	case "cloud-ice", "bare-snow", "grounded-snow", "shelf-snow", "grounded-smb", "shelf-smb", "pure-salt-ice", "supported-floating-snow", "detached-floating-snow", "iceberg":
		return -fusionJPerKg, true
	case "cloud-liquid", "soil-liquid", "wet-liquid", "retained-liquid":
		return 0, true
	}
	return 0, false
}

func sameBudget(left, right model.Budget) bool {
	return left.Water == right.Water && left.Heat == right.Heat && left.Flora == right.Flora && len(left.Process) > 0 && len(left.Process) == len(right.Process) && maps.Equal(left.Process, right.Process)
}

func ledgerMatches(l model.Ledger, opening, closing, net *big.Int) bool {
	input, output := new(big.Int), new(big.Int)
	if net.Sign() >= 0 {
		input.Set(net)
	} else {
		output.Neg(net)
	}
	return l.Opening == opening.String() && l.Closing == closing.String() && l.In == input.String() && l.Out == output.String() && l.Residual == "0" && new(big.Int).Sub(closing, opening).Cmp(net) == 0
}

func canonicalCarry(spec CarrySpec, v Carry) bool {
	switch spec.Kind {
	case UnsignedRate:
		return v.Integer >= 0 && v.Integer < 1_000_000_000 && v.NumeratorHex == "" && v.Shift == 0 && v.FloatBits == 0
	case SignedRate:
		return v.Integer > -1_000_000_000 && v.Integer < 1_000_000_000 && v.NumeratorHex == "" && v.Shift == 0 && v.FloatBits == 0
	case DyadicPlan:
		if v.Integer != 0 || v.FloatBits != 0 {
			return false
		}
		if v.NumeratorHex == "" {
			return v.Shift == 0
		}
		if v.Shift == 0 || v.Shift > 1074 || strings.ToLower(v.NumeratorHex) != v.NumeratorHex {
			return false
		}
		n, ok := new(big.Int).SetString(v.NumeratorHex, 16)
		return ok && n.Sign() > 0 && n.Text(16) == v.NumeratorHex && n.Bit(0) == 1 && n.BitLen() <= int(v.Shift)
	case BoundFace:
		x := math.Float64frombits(v.FloatBits)
		// The true source law supplies the bound/recurrence to CheckActual.
		// Finiteness alone must never certify it as a physical quantity.
		return !math.IsNaN(x) && !math.IsInf(x, 0) && v.Integer == 0 && v.NumeratorHex == "" && v.Shift == 0
	case BoundedInteger:
		return spec.Denominator > 0 && v.Integer >= 0 && v.Integer < spec.Denominator && v.NumeratorHex == "" && v.Shift == 0 && v.FloatBits == 0
	}
	return false
}

func materialForHeatRole(role string) string {
	switch role {
	case "wet-liquid-sensible":
		return "wet-liquid"
	case "pure-salt-ice-cold":
		return "pure-salt-ice"
	case "supported-floating-snow-cold":
		return "supported-floating-snow"
	case "detached-floating-snow-cold":
		return "detached-floating-snow"
	case "iceberg-cold":
		return "iceberg"
	case "bare-snow-cold":
		return "bare-snow"
	case "grounded-snow-cold":
		return "grounded-snow"
	case "shelf-snow-cold":
		return "shelf-snow"
	case "grounded-smb-cold":
		return "grounded-smb"
	case "shelf-smb-cold":
		return "shelf-smb"
	case "retained-liquid-sensible":
		return "retained-liquid"
	}
	return ""
}
