package dynamicsea

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/free_surface"
)

// VaporExchange is a material-and-energy pair for actual local payment, not
// a humidity request or a flux closure. VaporKg is positive leaving the sea
// and carries the existing implicit Lv per kg. OtherSensibleJ is the exact
// sensible counterpart to credit/debit ONCE to the physical payer/receiver
// (for example air). This module does not invent or fund that reservoir.
type VaporExchange struct {
	State          Column
	VaporKg        int64
	OtherSensibleJ model.WideJ
}

// WithdrawVapor removes a paid mass and its share of actual liquid/ice
// sensible heat. An empty last parcel takes all its sensible energy. The
// atmosphere (or another explicitly funded thermal boundary) must pay the
// returned enthalpy upgrade before the caller accepts the transfer.
func WithdrawVapor(c Column, kilograms int64, fromIce bool) (VaporExchange, error) {
	if _, err := Diagnose(c); err != nil {
		return VaporExchange{}, err
	}
	mass, sensible := &c.LiquidKg, &c.LiquidSensibleJ
	if fromIce {
		mass, sensible = &c.IceKg, &c.IceSensibleJ
	}
	if kilograms < 0 || kilograms > *mass {
		return VaporExchange{}, fmt.Errorf("dynamic sea: vapor withdrawal exceeds the opening material stock")
	}
	if kilograms == 0 {
		return VaporExchange{State: c}, nil
	}
	removed := sensible.BigInt()
	removed.Mul(removed, big.NewInt(kilograms))
	removed.Quo(removed, big.NewInt(*mass))
	remaining, err := model.WideJFromBig(new(big.Int).Sub(sensible.BigInt(), removed))
	if err != nil {
		return VaporExchange{}, err
	}
	*mass -= kilograms
	*sensible = remaining
	credit := new(big.Int).Sub(removed, vaporEnthalpy(kilograms))
	if fromIce {
		credit.Sub(credit, latentJ(kilograms))
	}
	return vaporResult(c, kilograms, credit)
}

// DepositVapor receives a paid parcel as rain/dew or snow/frost at the given
// arrival temperature, not as a 0 K mass with no sensible heat. At the
// previous vapor donor, vapor enthalpy falls with the transferred mass and
// the exact remainder becomes sensible heat.
func DepositVapor(c Column, kilograms, temperatureMK int64, asIce bool) (VaporExchange, error) {
	if _, err := Diagnose(c); err != nil {
		return VaporExchange{}, err
	}
	if kilograms < 0 || temperatureMK <= 0 {
		return VaporExchange{}, fmt.Errorf("dynamic sea: invalid vapor deposit mass or absolute temperature")
	}
	if kilograms == 0 {
		return VaporExchange{State: c}, nil
	}
	mass, sensible := &c.LiquidKg, &c.LiquidSensibleJ
	var incoming model.WideJ
	var err error
	if asIce {
		mass, sensible = &c.IceKg, &c.IceSensibleJ
		incoming, err = IceSensibleAtMK(kilograms, temperatureMK)
	} else {
		incoming, err = freesurface.SensibleAtTemperature(kilograms, temperatureMK)
	}
	if err != nil {
		return VaporExchange{}, err
	}
	if kilograms > math.MaxInt64-*mass {
		return VaporExchange{}, fmt.Errorf("dynamic sea: deposited mass exceeds stock representation")
	}
	*sensible, err = model.AddWideJ(*sensible, incoming)
	if err != nil {
		return VaporExchange{}, err
	}
	*mass += kilograms
	credit := new(big.Int).Sub(vaporEnthalpy(kilograms), incoming.BigInt())
	if asIce {
		credit.Add(credit, latentJ(kilograms))
	}
	return vaporResult(c, -kilograms, credit)
}

func vaporEnthalpy(kilograms int64) *big.Int {
	return new(big.Int).Mul(big.NewInt(kilograms), big.NewInt(model.VaporizationJPerKg))
}

func vaporResult(c Column, kg int64, other *big.Int) (VaporExchange, error) {
	if _, err := Diagnose(c); err != nil {
		return VaporExchange{}, err
	}
	transfer, err := model.WideJFromBig(other)
	if err != nil {
		return VaporExchange{}, err
	}
	return VaporExchange{State: c, VaporKg: kg, OtherSensibleJ: transfer}, nil
}
