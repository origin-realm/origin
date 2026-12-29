package retainedcloud

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"sync"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

const boundSource = "B native air guard intersected with C saturation domain; model limits, not observations or external heat"

// WindowRecipe returns the pinned recipe identity for the retained phase.
func WindowRecipe() string {
	recipe := fmt.Sprintf("origin-c-post-b-air-window/v1;continuous-B-guard-mK=%d..%d;cloud=%s;fit-K=[%d,%d);Cp=%.17g;absolute-H;inward-whole-J-and-native-T;internal-phase-only", 173150, 338150, cloud.ProfileID, cloud.MinSupportedAirK, cloud.MaxSupportedAirK, 1004.0)
	h := sha256.Sum256([]byte(recipe))
	return hex.EncodeToString(h[:])
}

// Encode normalizes whole joules for a known positive cell area.
func Encode(j *big.Int, area int64) (model.Energy, error) {
	return auditwhole.EncodeEnergy(j, area)
}

type boundKey struct {
	area     int64
	capacity uint64
}
type heatBounds struct{ low, high model.Energy }

var boundCache sync.Map // source-only immutable geometry; no evolving world quantity is cached

func expectedBounds(g cloud.ColumnGeometry) (heatBounds, error) {
	key := boundKey{g.AreaM2, math.Float64bits(g.SensibleCapacityJm2K)}
	if cached, ok := boundCache.Load(key); ok {
		return cached.(heatBounds), nil
	}
	if g.AreaM2 <= 0 || !PositiveFinite(g.SensibleCapacityJm2K) {
		return heatBounds{}, fmt.Errorf("C independent audit: missing actual B thermal capacity")
	}
	capacity := new(big.Rat).SetFloat64(g.SensibleCapacityJm2K)
	capacity.Mul(capacity, new(big.Rat).SetInt64(g.AreaM2))
	ceil := func(mk int64) *big.Int {
		x := new(big.Rat).Mul(capacity, big.NewRat(mk, 1000))
		q, r := new(big.Int), new(big.Int)
		q.QuoRem(x.Num(), x.Denom(), r)
		if r.Sign() != 0 {
			q.Add(q, i(1))
		}
		return q
	}
	lowerMK := int64(max(173150, 1000*cloud.MinSupportedAirK))
	upperMK := int64(min(338150, 1000*cloud.MaxSupportedAirK))
	baseLow := ceil(lowerMK)
	baseHigh := sub(ceil(upperMK), i(1))
	if baseLow.Cmp(baseHigh) > 0 {
		return heatBounds{}, fmt.Errorf("C independent audit: no admissible exact heat interval")
	}
	temp := func(j *big.Int) (float64, error) {
		e, err := Encode(j, g.AreaM2)
		if err != nil {
			return 0, err
		}
		return AirK(g, e), nil
	}
	lowerT, upperT := float64(lowerMK)/1000, float64(upperMK)/1000
	last, err := temp(baseHigh)
	if err != nil || last < lowerT {
		return heatBounds{}, fmt.Errorf("C independent audit: B decoder cannot reach lower admissible bound")
	}
	first, err := temp(baseLow)
	if err != nil || first >= upperT {
		return heatBounds{}, fmt.Errorf("C independent audit: B decoder cannot reach upper admissible bound")
	}
	lo, hi := new(big.Int).Set(baseLow), new(big.Int).Set(baseHigh)
	for lo.Cmp(hi) < 0 {
		mid := new(big.Int).Rsh(add(lo, hi), 1)
		t, err := temp(mid)
		if err != nil {
			return heatBounds{}, err
		}
		if t >= lowerT {
			hi.Set(mid)
		} else {
			lo.Add(mid, i(1))
		}
	}
	low := new(big.Int).Set(lo)
	lo.Set(baseLow)
	hi.Set(baseHigh)
	for lo.Cmp(hi) < 0 {
		mid := new(big.Int).Rsh(add(lo, hi, i(1)), 1)
		t, err := temp(mid)
		if err != nil {
			return heatBounds{}, err
		}
		if t < upperT {
			lo.Set(mid)
		} else {
			hi.Sub(mid, i(1))
		}
	}
	if low.Cmp(lo) > 0 {
		return heatBounds{}, fmt.Errorf("C independent audit: no decoded whole-J thermal interval")
	}
	lowE, err := Encode(low, g.AreaM2)
	if err != nil {
		return heatBounds{}, err
	}
	highE, err := Encode(lo, g.AreaM2)
	if err != nil {
		return heatBounds{}, err
	}
	result := heatBounds{low: lowE, high: highE}
	actual, _ := boundCache.LoadOrStore(key, result)
	return actual.(heatBounds), nil
}

func checkWindow(area int64, cut, coreSHA, recipe string, c cloudc.CellTrace, warm, cool, delta *big.Int) error {
	w := c.WindowWitness
	if w.OpeningCut != cut || w.CoreStateSHA256 != coreSHA || w.Cell != c.Cell || w.SettledAir != c.Before.Sensible || w.WindowRecipeSHA256 != recipe || w.BoundSource != boundSource {
		return fmt.Errorf("remaining window borrowed another actual B source/cell/heat/cut")
	}
	bounds, err := expectedBounds(c.Column.Geometry)
	if err != nil {
		return err
	}
	h := WholeUnchecked(c.Before.Sensible, area)
	low, high := WholeUnchecked(bounds.low, area), WholeUnchecked(bounds.high, area)
	available := h.Cmp(low) >= 0 && h.Cmp(high) <= 0
	if w.Available != available {
		return fmt.Errorf("remaining window availability differs from B/fit source intersection")
	}
	warming, cooling := new(big.Int), new(big.Int)
	if available {
		if w.UnavailableReason != "" || w.LowerAirH != bounds.low || w.UpperAirH != bounds.high {
			return fmt.Errorf("actual private B heat bounds were widened/replaced")
		}
		warming.Sub(high, h)
		cooling.Sub(h, low)
	} else if w.UnavailableReason == "" || w.LowerAirH != (model.Energy{}) || w.UpperAirH != (model.Energy{}) {
		return fmt.Errorf("unavailable window hid bounds or omitted a reason")
	}
	for _, v := range []struct {
		name string
		got  model.Energy
		want *big.Int
	}{{"warming window", c.Window.Warming, warming}, {"cooling window", c.Window.Cooling, cooling}, {"remaining warming", c.RemainingWindow.Warming, sub(warming, delta)}, {"remaining cooling", c.RemainingWindow.Cooling, add(cooling, delta)}} {
		j, err := Whole(v.got, area)
		if err != nil {
			return err
		}
		if j.Sign() < 0 {
			return fmt.Errorf("negative %s", v.name)
		}
		if err := eq(v.name, j, v.want); err != nil {
			return err
		}
	}
	if warm.Cmp(warming) > 0 || cool.Cmp(cooling) > 0 {
		return fmt.Errorf("cloud phase spent a second/absent copy of ordinary E/P headroom")
	}
	return nil
}

func offerSHA(cut string, c cloudc.CellTrace) string {
	h := sha256.New()
	h.Write([]byte("ORIGIN-CLOUD-V3-PAID-OFFER\x00" + cloud.ProfileID + "\x00"))
	var b [8]byte
	put := func(v uint64) { binary.LittleEndian.PutUint64(b[:], v); h.Write(b[:]) }
	put(uint64(len(cut)))
	h.Write([]byte(cut))
	g := c.Column.Geometry
	put(uint64(g.AreaM2))
	put(math.Float64bits(g.SurfacePressurePa))
	put(math.Float64bits(g.SensibleCapacityJm2K))
	for _, s := range []cloud.ColumnState{c.Before, c.Adjustment.State} {
		for _, v := range []int64{s.VaporKg, s.LiquidCloudKg, s.IceCloudKg, s.Sensible.Jm2, s.Sensible.RemJ} {
			put(uint64(v))
		}
	}
	for _, e := range []model.Energy{c.Window.Warming, c.Window.Cooling} {
		put(uint64(e.Jm2))
		put(uint64(e.RemJ))
	}
	return hex.EncodeToString(h.Sum(nil))
}
