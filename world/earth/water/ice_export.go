package water

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
)

// SMBRelaxationDays is a fixed-mask climate closure, not the age at which snow
// turns into glacier ice or the travel time of a glacier. Its ten-year scale
// follows the mass-and-energy compensation discussed in section 4.1.1 of
// https://gmd.copernicus.org/articles/18/8333/2025/ .
// The earth clock currently has a 365-day year.
const SMBRelaxationDays int64 = 10 * 365

// IceStock is a freshwater solid inventory. Sensible is its nonpositive cold
// sensible energy relative to solid water at 273.15 K, normalized by the area
// supplied to each operation. Its phase energy is derived, not stored twice:
//
//	total enthalpy = Sensible - model.FusionJPerKg * MassKg.
//
// This is distinct from the fixed ice mask, the fixed surface's active thermal
// layer, and dynamically formed sea ice. The clock owns the stock's support
// domain, source/receiver identity and persistence; these helpers own no state.
type IceStock struct {
	MassKg   int64
	Sensible model.Energy
}

// SplitIceStock withdraws whole kilograms and the corresponding fraction of
// cold energy. The parcel's joules truncate toward zero; the source retains
// every undistributed joule. The last parcel receives the complete remainder.
// Moving this solid parcel does not release or consume latent heat.
func SplitIceStock(stock IceStock, takeKg, areaM2 int64) (remaining, parcel IceStock, err error) {
	if err := validateIceStock(stock, areaM2); err != nil {
		return IceStock{}, IceStock{}, err
	}
	if takeKg < 0 || takeKg > stock.MassKg {
		return IceStock{}, IceStock{}, fmt.Errorf("water: solid withdrawal exceeds available mass")
	}
	if takeKg == 0 {
		return stock, IceStock{}, nil
	}
	if takeKg == stock.MassKg {
		return IceStock{}, stock, nil
	}
	whole := iceJoules(stock.Sensible, areaM2)
	taken := new(big.Int).Mul(whole, big.NewInt(takeKg))
	taken.Quo(taken, big.NewInt(stock.MassKg))
	retained := new(big.Int).Sub(whole, taken)
	parcelEnergy, err := iceEnergy(taken, areaM2)
	if err != nil {
		return IceStock{}, IceStock{}, err
	}
	remainingEnergy, err := iceEnergy(retained, areaM2)
	if err != nil {
		return IceStock{}, IceStock{}, err
	}
	return IceStock{MassKg: stock.MassKg - takeKg, Sensible: remainingEnergy},
		IceStock{MassKg: takeKg, Sensible: parcelEnergy}, nil
}

// RebaseIceStock changes only the normalization area, not the parcel's mass or
// its whole-cell joules. It is required before adding a parcel to a receiver
// with another area. A failed conversion returns no partial result.
func RebaseIceStock(stock IceStock, sourceAreaM2, targetAreaM2 int64) (IceStock, error) {
	if err := validateIceStock(stock, sourceAreaM2); err != nil {
		return IceStock{}, err
	}
	if targetAreaM2 <= 0 {
		return IceStock{}, fmt.Errorf("water: nonpositive solid receiver area")
	}
	energy, err := iceEnergy(iceJoules(stock.Sensible, sourceAreaM2), targetAreaM2)
	if err != nil {
		return IceStock{}, err
	}
	return IceStock{MassKg: stock.MassKg, Sensible: energy}, nil
}

// RelaxIceStock exports only an already admitted fixed-mask SMB inventory.
// Annually diagnosing net accumulation and admitting it to this stock are
// separate clock operations; this function never manufactures it from a mask.
//
// Each connected day requests (MassKg + dayRemainder) / 3650 kg. The remainder
// has denominator 3650 and must be persisted. It is a fractional rate carry,
// not another water reservoir. A disconnected source exports nothing and does
// not advance that carry. An empty stock has no future fractional claim.
func RelaxIceStock(stock IceStock, dayRemainder int64, connected bool, areaM2 int64) (remaining, discharged IceStock, nextRemainder int64, err error) {
	if err := validateIceStock(stock, areaM2); err != nil {
		return IceStock{}, IceStock{}, 0, err
	}
	if dayRemainder < 0 || dayRemainder >= SMBRelaxationDays {
		return IceStock{}, IceStock{}, 0, fmt.Errorf("water: noncanonical solid discharge remainder")
	}
	if stock.MassKg == 0 {
		return stock, IceStock{}, 0, nil
	}
	if !connected {
		return stock, IceStock{}, dayRemainder, nil
	}
	// Dividing before adding the carry avoids overflow near MaxInt64 kg.
	dischargeKg := stock.MassKg / SMBRelaxationDays
	carry := stock.MassKg%SMBRelaxationDays + dayRemainder
	dischargeKg += carry / SMBRelaxationDays
	nextRemainder = carry % SMBRelaxationDays
	remaining, discharged, err = SplitIceStock(stock, dischargeKg, areaM2)
	if remaining.MassKg == 0 {
		nextRemainder = 0
	}
	return remaining, discharged, nextRemainder, err
}

// WarmPhaseIceStock spends granted heat on the parcel's cold content and a
// positive phase energy exactly once. Use FusionJPerKg for melting into liquid
// at 273.15 K, or FusionJPerKg+VaporizationJPerKg for sublimation into reference
// vapor. It chooses the greatest affordable whole-kilogram withdrawal using
// the same proportional-joule rule as SplitIceStock. Unaffordable solid remains
// in its stock; there is no instant melt or negative heat borrowing.
//
// spent is a positive debit for the caller's heat donor. consumed describes
// the removed solid parcel for audit; it must not be added as a second solid
// or cold-energy source at the destination. Subsequent warming of the new
// liquid/vapor, or salt mixing, is the receiver's separate operation.
func WarmPhaseIceStock(stock IceStock, availableHeat model.Energy, phaseFactorJPerKg, areaM2 int64) (remaining, consumed IceStock, spent model.Energy, err error) {
	if err := validateIceStock(stock, areaM2); err != nil {
		return IceStock{}, IceStock{}, model.Energy{}, err
	}
	if err := validateIceEnergy(availableHeat, areaM2); err != nil {
		return IceStock{}, IceStock{}, model.Energy{}, err
	}
	available := iceJoules(availableHeat, areaM2)
	if available.Sign() < 0 || phaseFactorJPerKg <= 0 {
		return IceStock{}, IceStock{}, model.Energy{}, fmt.Errorf("water: solid phase change needs a nonnegative heat grant and positive phase energy")
	}
	if stock.MassKg == 0 || available.Sign() == 0 {
		return stock, IceStock{}, model.Energy{}, nil
	}
	cold := iceJoules(stock.Sensible, areaM2)
	cold.Neg(cold)
	mass := big.NewInt(stock.MassKg)
	totalCost := new(big.Int).Mul(mass, big.NewInt(phaseFactorJPerKg))
	totalCost.Add(totalCost, cold)
	// For k kg the exact rounded cost is floor(totalCost*k/M). Thus
	// floor(totalCost*k/M) <= A iff totalCost*k < (A+1)*M.
	// The strict inequality becomes an integer minus one, giving the exact
	// greatest affordable k without a floating division or iterative search.
	limit := new(big.Int).Add(available, big.NewInt(1))
	limit.Mul(limit, mass)
	limit.Sub(limit, big.NewInt(1))
	limit.Quo(limit, totalCost)
	takeKg := stock.MassKg
	if limit.Cmp(mass) < 0 {
		takeKg = limit.Int64()
	}
	remaining, consumed, err = SplitIceStock(stock, takeKg, areaM2)
	if err != nil {
		return IceStock{}, IceStock{}, model.Energy{}, err
	}
	cost := new(big.Int).Mul(totalCost, big.NewInt(takeKg))
	cost.Quo(cost, mass)
	spent, err = iceEnergy(cost, areaM2)
	return remaining, consumed, spent, err
}

func validateIceStock(stock IceStock, areaM2 int64) error {
	if err := validateIceEnergy(stock.Sensible, areaM2); err != nil {
		return err
	}
	if stock.MassKg < 0 || stock.Sensible.Jm2 > 0 ||
		(stock.Sensible.Jm2 == 0 && stock.Sensible.RemJ > 0) {
		return fmt.Errorf("water: invalid solid mass or positive cold energy")
	}
	if stock.MassKg == 0 && stock.Sensible != (model.Energy{}) {
		return fmt.Errorf("water: empty solid stock retains cold energy")
	}
	return nil
}

func validateIceEnergy(energy model.Energy, areaM2 int64) error {
	if areaM2 <= 0 || energy.RemJ < 0 || energy.RemJ >= areaM2 {
		return fmt.Errorf("water: noncanonical solid energy or area")
	}
	return nil
}

func iceJoules(energy model.Energy, areaM2 int64) *big.Int {
	result := new(big.Int).Mul(big.NewInt(energy.Jm2), big.NewInt(areaM2))
	return result.Add(result, big.NewInt(energy.RemJ))
}

func iceEnergy(joules *big.Int, areaM2 int64) (model.Energy, error) {
	quotient, remainder := new(big.Int), new(big.Int)
	quotient.DivMod(joules, big.NewInt(areaM2), remainder)
	if !quotient.IsInt64() {
		return model.Energy{}, fmt.Errorf("water: solid energy exceeds receiver representation")
	}
	return model.Energy{Jm2: quotient.Int64(), RemJ: remainder.Int64()}, nil
}
