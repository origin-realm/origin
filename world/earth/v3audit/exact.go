// Package v3audit checks V3's disjoint material supports and actual typed
// transfers independently of the wet solver's own budget implementation.
package v3audit

import (
	"fmt"
	"math/big"
	"math/bits"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

const (
	latentFusion        = int64(334_000)
	liquidCpNumerator   = int64(16_359)
	liquidCpDenominator = int64(4)
	iceCp               = int64(2050)
	referenceMK         = int64(273_150)
	interfaceMK         = int64(271_350)
)

func number(value int64) *big.Int { return big.NewInt(value) }
func sum(values ...*big.Int) *big.Int {
	result := new(big.Int)
	for _, value := range values {
		result.Add(result, value)
	}
	return result
}
func difference(a, b *big.Int) *big.Int { return new(big.Int).Sub(a, b) }
func negative(value *big.Int) *big.Int  { return new(big.Int).Neg(value) }
func multiply(a, b int64) *big.Int      { return new(big.Int).Mul(number(a), number(b)) }

// Decode the signed two's-complement words independently; never invoke the
// production WideJ codec or arithmetic while checking production evidence.
func joules(value model.WideJ) *big.Int {
	return auditwhole.Decode(value)
}

func setJoules(dst *big.Int, value model.WideJ) *big.Int {
	hi, lo := wetWordMagnitude(value)
	if hi == 0 {
		dst.SetUint64(lo)
	} else {
		words := dst.Bits()[:0]
		if bits.UintSize == 64 {
			words = append(words, big.Word(lo), big.Word(hi))
		} else {
			words = append(words, big.Word(uint32(lo)), big.Word(lo>>32), big.Word(uint32(hi)), big.Word(hi>>32))
		}
		dst.SetBits(words)
	}
	if value.High < 0 {
		dst.Neg(dst)
	}
	return dst
}

func wetWordMagnitude(value model.WideJ) (hi, lo uint64) {
	hi, lo = uint64(value.High), value.Low
	if value.High < 0 {
		var borrow uint64
		lo, borrow = bits.Sub64(0, lo, 0)
		hi, _ = bits.Sub64(0, hi, borrow)
	}
	return hi, lo
}

// Only used after the signed 128-bit storage check (or when the magnitude
// has exactly 128 bits). big.Int.Bits exposes the absolute value.
func wetBigMagnitude(value *big.Int) (hi, lo uint64) {
	words := value.Bits()
	if bits.UintSize == 64 {
		if len(words) != 0 {
			lo = uint64(words[0])
		}
		if len(words) > 1 {
			hi = uint64(words[1])
		}
		return hi, lo
	}
	for i := len(words) - 1; i >= 0; i-- {
		hi, lo = hi<<32|lo>>32, lo<<32|uint64(words[i])
	}
	return hi, lo
}

func wetSignedHeatFits(value *big.Int) bool {
	width := value.BitLen()
	if width <= 127 {
		return true
	}
	if width != 128 || value.Sign() >= 0 {
		return false
	}
	hi, lo := wetBigMagnitude(value)
	return hi == uint64(1)<<63 && lo == 0
}

// Given positive mass and negative sensible heat, the original exact
// absolute-temperature inequality is |J|*divisor < kg*capacity.
func wetPositiveAbsolute(kg int64, heatHi, heatLo, capacity, divisor uint64) bool {
	capHi, capLo := bits.Mul64(uint64(kg), capacity)
	middle, bottom := bits.Mul64(heatLo, divisor)
	top, high := bits.Mul64(heatHi, divisor)
	high, carry := bits.Add64(high, middle, 0)
	return top == 0 && carry == 0 && (high < capHi || high == capHi && bottom < capLo)
}

func same(name string, got, want *big.Int) error {
	if got.Cmp(want) != 0 {
		return fmt.Errorf("%s: got %s, want %s (residual %s)", name, got, want, difference(got, want))
	}
	return nil
}

type pools struct{ mass, heat [4]big.Int }

const (
	liquidPool = iota
	icePool
	snowPool
	icebergPool
)

var poolNames = [4]string{"liquid", "sea ice", "floating snow", "iceberg"}

func stockPools(stock wetstep.NodeStock) pools {
	var p pools
	for i, kg := range [4]int64{stock.Column.LiquidKg, stock.Column.IceKg, stock.FloatingSnowKg, stock.IcebergKg} {
		p.mass[i].SetInt64(kg)
	}
	for i, j := range [4]model.WideJ{stock.Column.LiquidSensibleJ, stock.Column.IceSensibleJ, stock.FloatingSnowSensibleJ, stock.IcebergSensibleJ} {
		setJoules(&p.heat[i], j)
	}
	return p
}

func postingPools(post wetstep.Posting) pools {
	var p pools
	mass, heat := wetPostingAmounts(post)
	for i, kg := range mass {
		p.mass[i].SetInt64(kg)
	}
	for i, j := range heat {
		setJoules(&p.heat[i], j)
	}
	return p
}

func (p *pools) add(delta *pools) {
	for i := range p.mass {
		p.mass[i].Add(&p.mass[i], &delta.mass[i])
		p.heat[i].Add(&p.heat[i], &delta.heat[i])
	}
}
func (p *pools) clone() pools {
	var result pools
	for i := range p.mass {
		result.mass[i].Set(&p.mass[i])
		result.heat[i].Set(&p.heat[i])
	}
	return result
}
func (p *pools) water() *big.Int { return sum(&p.mass[0], &p.mass[1], &p.mass[2], &p.mass[3]) }
func (p *pools) enthalpy() *big.Int {
	solid := sum(&p.mass[icePool], &p.mass[snowPool], &p.mass[icebergPool])
	phase := new(big.Int).Mul(solid, number(latentFusion))
	return difference(sum(&p.heat[0], &p.heat[1], &p.heat[2], &p.heat[3]), phase)
}

func comparePools(name string, got, want *pools) error {
	for i, pool := range poolNames {
		if got.mass[i].Cmp(&want.mass[i]) != 0 {
			return same(name+" "+pool+" kg", &got.mass[i], &want.mass[i])
		}
		if got.heat[i].Cmp(&want.heat[i]) != 0 {
			return same(name+" "+pool+" sensible J", &got.heat[i], &want.heat[i])
		}
	}
	return nil
}

func liquidAt(mass, temperatureMK int64) *big.Int {
	value := multiply(mass, liquidCpNumerator)
	value.Mul(value, number(temperatureMK-referenceMK))
	return value.Quo(value, number(liquidCpDenominator*1000))
}
func iceAt(mass, temperatureMK int64) *big.Int {
	value := multiply(mass, iceCp)
	value.Mul(value, number(temperatureMK-referenceMK))
	return value.Quo(value, number(1000))
}

func validatePools(support wetstep.Support, p *pools) error {
	for i := range poolNames {
		if err := validatePool(i, &p.mass[i], &p.heat[i]); err != nil {
			return err
		}
	}
	if p.mass[snowPool].Sign() > 0 && p.mass[icePool].Sign() == 0 {
		return fmt.Errorf("floating snow has no salt-ice support")
	}
	if support.Class == wetstep.UnderFixedShelf && (p.mass[icePool].Sign() != 0 || p.mass[snowPool].Sign() != 0 || p.mass[icebergPool].Sign() != 0) {
		return fmt.Errorf("floating material was posted under a fixed shelf")
	}
	return nil
}

func validatePool(i int, mass, heat *big.Int) error {
	pool := poolNames[i]
	if mass.Sign() < 0 || !mass.IsInt64() {
		return fmt.Errorf("%s has negative or unrepresentable mass", pool)
	}
	heatSign := heat.Sign()
	if !wetSignedHeatFits(heat) {
		return fmt.Errorf("%s sensible heat exceeds signed 128-bit storage", pool)
	}
	if mass.Sign() == 0 && heatSign != 0 {
		return fmt.Errorf("%s retains sensible energy without material", pool)
	}
	if i != liquidPool && heatSign > 0 {
		return fmt.Errorf("%s has positive cold sensible content", pool)
	}
	if heatSign < 0 {
		hi, lo := wetBigMagnitude(heat)
		capacity, divisor := uint64(iceCp*referenceMK), uint64(1000)
		if i == liquidPool {
			capacity, divisor = uint64(liquidCpNumerator*referenceMK), uint64(liquidCpDenominator*1000)
		}
		if !wetPositiveAbsolute(mass.Int64(), hi, lo, capacity, divisor) {
			return fmt.Errorf("%s has nonpositive absolute temperature", pool)
		}
	}
	return nil
}
