package dynamicsea

import (
	"fmt"

	"github.com/origin-realm/origin/world/earth/model"
)

// UnsupportedSnowMelt accounts for an internal liquid-to-snow transfer.
// UsedJ is already debited from State.LiquidSensibleJ; it is not an external
// heat receipt. The separate salt-ice stock is never consumed by this transfer.
type UnsupportedSnowMelt struct {
	State     Column
	SnowKg    int64
	SnowColdJ model.WideJ
	MeltedKg  int64
	UsedJ     model.WideJ
}

// MeltUnsupportedSnow pays the cold content and latent heat of old unsupported
// snow from liquid sensible heat above 0°C. The caller authorizes same-node
// contact and heat exactly once. Unsupported mass alone does not authorize
// contact, liquid withdrawal, or any refreezing. An unpaid fraction remains
// solid, and unused heat stays in its original liquid bank.
func MeltUnsupportedSnow(c Column, snowKg int64, snowColdJ, sameNodeGrantJ model.WideJ) (UnsupportedSnowMelt, error) {
	if snowKg < 0 || snowColdJ.High >= 0 && snowColdJ != (model.WideJ{}) ||
		snowKg == 0 && snowColdJ != (model.WideJ{}) || sameNodeGrantJ.High < 0 {
		return UnsupportedSnowMelt{}, fmt.Errorf("dynamic sea: invalid unsupported snow or same-node grant")
	}
	if _, err := Diagnose(c); err != nil {
		return UnsupportedSnowMelt{}, err
	}
	unchanged := UnsupportedSnowMelt{State: c, SnowKg: snowKg, SnowColdJ: snowColdJ}
	if snowKg == 0 || c.LiquidKg == 0 || c.LiquidSensibleJ.High < 0 ||
		c.LiquidSensibleJ == (model.WideJ{}) || sameNodeGrantJ == (model.WideJ{}) {
		return unchanged, nil
	}
	grant := sameNodeGrantJ
	if bank := c.LiquidSensibleJ; grant.BigInt().Cmp(bank.BigInt()) > 0 {
		grant = bank
	}
	// Reuse the 0°C phase-interface arithmetic using the separately tracked
	// snow as its solid donor. The real salt ice never enters this view.
	snowDonor := Column{LiquidKg: c.LiquidKg, LiquidSensibleJ: c.LiquidSensibleJ,
		IceKg: snowKg, IceSensibleJ: snowColdJ}
	melt, err := MeltWithSurfaceHeat(snowDonor, grant, snowKg, ReferenceMK)
	if err != nil {
		return UnsupportedSnowMelt{}, err
	}
	debit, err := model.NegateWideJ(melt.UsedJ)
	if err != nil {
		return UnsupportedSnowMelt{}, err
	}
	c.LiquidSensibleJ, err = model.AddWideJ(melt.State.LiquidSensibleJ, debit)
	if err != nil {
		return UnsupportedSnowMelt{}, err
	}
	c.LiquidKg = melt.State.LiquidKg
	return UnsupportedSnowMelt{State: c, SnowKg: melt.State.IceKg, SnowColdJ: melt.State.IceSensibleJ,
		MeltedKg: melt.PhaseKg, UsedJ: melt.UsedJ}, nil
}
