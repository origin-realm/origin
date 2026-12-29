package heat

import (
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/heat/dynamicsea"
	"github.com/origin-realm/origin/world/earth/heat/seaice"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

type wetCarrier uint8

const (
	wetLiquid wetCarrier = iota
	wetIce
	wetSnow
)

func (j *wetJournalV3) quoteJ(watts, area float64) (model.WideJ, error) {
	return model.WideJFromEnergy(amount(watts*(area/float64(j.area))*j.seconds, j.area), j.area)
}

func (j *wetJournalV3) flux(f seaice.Flux, area float64, evapKg, cost int64) (model.WideJ, error) {
	var wet big.Int
	for _, term := range [...]struct {
		watts       float64
		loss, toAir bool
		space       *model.Energy
		observeAir  *big.Int
	}{
		{f.AbsorbedShortwaveWM2, false, false, &j.seal.WetSW, nil},
		{(1 - airEmissivity) * f.OutgoingLongwaveWM2, true, false, &j.seal.WetLW, nil},
		{airEmissivity * f.OutgoingLongwaveWM2, true, true, nil, &j.airLW},
		{f.AbsorbedLongwaveWM2, false, true, nil, &j.airLW},
		{f.SensibleUpWM2, true, true, nil, &j.airBulk},
	} {
		x, err := j.quoteJ(term.watts, area)
		if err != nil {
			return model.WideJ{}, err
		}
		if term.space != nil {
			v, err := model.EnergyFromWideJ(x, j.area)
			if err != nil {
				return model.WideJ{}, err
			}
			*term.space, err = model.AddEnergy(*term.space, v, j.area)
			if err != nil {
				return model.WideJ{}, err
			}
		}
		v := x.BigInt()
		if term.loss {
			wet.Sub(&wet, v)
		} else {
			wet.Add(&wet, v)
			v.Neg(v)
		}
		if term.toAir {
			j.air.Add(&j.air, v)
			if j.observeExchange {
				term.observeAir.Add(term.observeAir, v)
			}
		}
	}
	// Energy that prepares vapor moves from its real surface to the air.
	// The material receipt below removes that same energy from Air sensible
	// as part of conversion to implicit vapor latent energy. The paid amount
	// is therefore never counted once in the skin and again in the budget.
	le := new(big.Int).Mul(big.NewInt(evapKg), big.NewInt(cost))
	wet.Sub(&wet, le)
	j.air.Add(&j.air, le)
	if j.observeExchange {
		j.airEvap.Add(&j.airEvap, le)
	}
	return model.WideJFromBig(&wet)
}

func (j *wetJournalV3) phase(c dynamicsea.Column, freezeKg, meltKg int64) error {
	next := j.seal.Closing
	next.Column = c
	if freezeKg == 0 && meltKg == 0 {
		return j.post(wetstep.HeatOnly, next)
	}
	if err := j.post(wetstep.PaidPhase, next); err != nil {
		return err
	}
	j.seal.FrozenKg += freezeKg
	j.seal.IceMeltKg += meltKg
	return nil
}

func (j *wetJournalV3) withdraw(kg int64, from wetCarrier) error {
	if kg == 0 {
		return nil
	}
	n := j.seal.Closing
	c := n.Column
	kind := wetstep.LiquidEvaporation
	if from == wetIce {
		kind = wetstep.IceSublimation
	}
	if from == wetSnow {
		kind = wetstep.SnowSublimation
		c = dynamicsea.Column{IceKg: n.FloatingSnowKg, IceSensibleJ: n.FloatingSnowSensibleJ}
	}
	w, err := dynamicsea.WithdrawVapor(c, kg, from != wetLiquid)
	if err != nil {
		return err
	}
	switch from {
	case wetLiquid:
		j.seal.Paid.LiquidKg += kg
		j.remaining.LiquidKg -= kg
		n.Column = w.State
	case wetIce:
		j.seal.Paid.IceKg += kg
		j.remaining.IceKg -= kg
		n.Column = w.State
	case wetSnow:
		j.seal.Paid.SnowKg += kg
		j.remaining.SnowKg -= kg
		n.FloatingSnowKg, n.FloatingSnowSensibleJ = w.State.IceKg, w.State.IceSensibleJ
	}
	if err := j.post(kind, n); err != nil {
		return err
	}
	if w.VaporKg > math.MaxInt64-j.seal.VaporKg {
		return fmt.Errorf("wet surface vapor receipts exceed representable mass")
	}
	j.seal.VaporKg += w.VaporKg
	j.air.Add(&j.air, w.OtherSensibleJ.BigInt())
	if j.observeExchange {
		j.airEvap.Add(&j.airEvap, w.OtherSensibleJ.BigInt())
	}
	return nil
}

func (j *wetJournalV3) storeResidual(q model.WideJ) error {
	if q == (model.WideJ{}) {
		return nil
	}
	n := j.seal.Closing
	if n.Column.LiquidKg > 0 {
		trial, err := model.AddWideJ(n.Column.LiquidSensibleJ, q)
		if err != nil {
			return err
		}
		n.Column.LiquidSensibleJ = trial
		if _, err := dynamicsea.Diagnose(n.Column); err == nil {
			return j.post(wetstep.HeatOnly, n)
		}
		// An exhausted contact can no longer realize the original basal
		// rate. Try the same finite phase conversion as open water.
		d, err := dynamicsea.ForceLiquidAndFreeze(j.seal.Closing.Column, q, seawaterFreezingMK, n.Column.LiquidKg)
		if err != nil {
			return err
		}
		return j.phase(d.State, d.FrozenKg, 0)
	}
	if q.High >= 0 && n.Column.IceKg > 0 {
		// An all-solid node first clears its real cold content before it
		// can melt, and cannot exceed 0°C sensible temperature.
		if n.FloatingSnowKg > 0 {
			return j.warmDrySolid(q, true)
		}
		return j.warmDrySolid(q, false)
	}
	if n.Column.IceKg > 0 {
		var stock = &n.Column.IceSensibleJ
		if n.FloatingSnowKg > 0 {
			stock = &n.FloatingSnowSensibleJ
		}
		var err error
		*stock, err = model.AddWideJ(*stock, q)
		if err != nil {
			return err
		}
		return j.post(wetstep.HeatOnly, n)
	}
	return j.refund(q)
}

func (j *wetJournalV3) warmDrySolid(q model.WideJ, snow bool) error {
	n := j.seal.Closing
	sensible := &n.Column.IceSensibleJ
	if snow {
		sensible = &n.FloatingSnowSensibleJ
	}
	heat := q.BigInt()
	cold := new(big.Int).Neg(sensible.BigInt())
	used := new(big.Int).Set(heat)
	if cold.Cmp(used) < 0 {
		used.Set(cold)
	}
	var err error
	*sensible, err = model.WideJFromBig(used.Add(used, sensible.BigInt()))
	if err != nil {
		return err
	}
	if err := j.post(wetstep.HeatOnly, n); err != nil {
		return err
	}
	if cold.Cmp(heat) >= 0 {
		return nil
	}
	grant, err := model.WideJFromBig(heat.Sub(heat, cold))
	if err != nil {
		return err
	}
	spent, err := j.topMelt(grant)
	if err != nil {
		return err
	}
	remain, err := model.WideJFromBig(heat.Sub(heat, spent.BigInt()))
	if err != nil || remain == (model.WideJ{}) {
		return err
	}
	if j.seal.Closing.Column.LiquidKg != 0 {
		return j.storeResidual(remain)
	}
	return j.refund(remain)
}

// An exhausted or all-solid sub-kilogram gain cannot be stored as liquid or
// above-melting solid. This explicit thermal return belongs to the finite
// dry atmosphere, not to space. It is reported, never accepted as phase heat.
func (j *wetJournalV3) refund(q model.WideJ) error {
	if q.High < 0 {
		return fmt.Errorf("wet surface exhaustion cannot fund the remaining outward flux")
	}
	return j.returnResidual(q)
}

func (j *wetJournalV3) returnResidual(q model.WideJ) error {
	var err error
	j.seal.PhaseQuantizationRefundJ, err = model.AddWideJ(j.seal.PhaseQuantizationRefundJ, q)
	if err != nil {
		return err
	}
	j.air.Add(&j.air, q.BigInt())
	return nil
}

func floatJoulesV3(q model.WideJ) float64 {
	joules, _ := new(big.Float).SetInt(q.BigInt()).Float64()
	return joules
}

func (j *wetJournalV3) post(kind wetstep.PostingKind, after wetstep.NodeStock) error {
	before := j.seal.Closing
	if before == after {
		return nil
	}
	if _, err := dynamicsea.Diagnose(after.Column); err != nil {
		return err
	}
	p := wetstep.Posting{ReceiptID: fmt.Sprintf("thermal:%d:%d", j.seal.Node, j.seq), Node: j.seal.Node, Kind: kind,
		LiquidKg: after.Column.LiquidKg - before.Column.LiquidKg, IceKg: after.Column.IceKg - before.Column.IceKg,
		FloatingSnowKg: after.FloatingSnowKg - before.FloatingSnowKg}
	var err error
	for _, v := range [...]struct {
		prior, next model.WideJ
		out         *model.WideJ
	}{
		{before.Column.LiquidSensibleJ, after.Column.LiquidSensibleJ, &p.LiquidSensibleJ},
		{before.Column.IceSensibleJ, after.Column.IceSensibleJ, &p.IceSensibleJ},
		{before.FloatingSnowSensibleJ, after.FloatingSnowSensibleJ, &p.FloatingSnowSensibleJ},
	} {
		*v.out, err = model.WideJFromBig(new(big.Int).Sub(v.next.BigInt(), v.prior.BigInt()))
		if err != nil {
			return err
		}
	}
	p.CounterpartHIntoNodeJ, err = model.WideJFromBig(new(big.Int).Sub(wetEnthalpyV3(after), wetEnthalpyV3(before)))
	if err != nil {
		return err
	}
	if j.simpleSnow {
		// Post the physical exchange once. This internal redistribution is
		// repeated by wetstep after the accepted posting, not another source.
		after, err = wetstep.RebalanceSimpleSnowFrom(j.support, before, after)
		if err != nil {
			return err
		}
	}
	j.seal.Posts = append(j.seal.Posts, p)
	j.seal.Closing = after
	j.seq++
	return nil
}

func wetEnthalpyV3(n wetstep.NodeStock) *big.Int {
	h := n.Column.LiquidSensibleJ.BigInt()
	h.Add(h, n.Column.IceSensibleJ.BigInt())
	h.Add(h, n.FloatingSnowSensibleJ.BigInt())
	h.Add(h, n.DetachedSnowSensibleJ.BigInt())
	solid := new(big.Int).Add(big.NewInt(n.Column.IceKg), big.NewInt(n.FloatingSnowKg))
	solid.Add(solid, big.NewInt(n.DetachedSnowKg))
	return h.Sub(h, solid.Mul(solid, big.NewInt(model.FusionJPerKg)))
}

func (j *wetJournalV3) check() error {
	a, z := j.seal.Opening, j.seal.Closing
	mass := big.NewInt(j.seal.VaporKg)
	for _, delta := range [...]int64{z.Column.LiquidKg - a.Column.LiquidKg, z.Column.IceKg - a.Column.IceKg,
		z.FloatingSnowKg - a.FloatingSnowKg, z.DetachedSnowKg - a.DetachedSnowKg} {
		mass.Add(mass, big.NewInt(delta))
	}
	if mass.Sign() != 0 {
		return fmt.Errorf("wet surface material ledger residual %s kg", mass)
	}
	sw, err := model.WideJFromEnergy(j.seal.WetSW, j.area)
	if err != nil {
		return err
	}
	lw, err := model.WideJFromEnergy(j.seal.WetLW, j.area)
	if err != nil {
		return err
	}
	net := new(big.Int).Sub(sw.BigInt(), lw.BigInt())
	got := new(big.Int).Sub(wetEnthalpyV3(j.seal.Closing), wetEnthalpyV3(j.seal.Opening))
	got.Add(got, &j.air)
	got.Add(got, new(big.Int).Mul(big.NewInt(j.seal.VaporKg), big.NewInt(model.VaporizationJPerKg)))
	if got.Cmp(net) != 0 {
		return fmt.Errorf("wet surface thermal ledger residual %s J", got.Sub(got, net))
	}
	return nil
}
