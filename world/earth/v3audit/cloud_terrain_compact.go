package v3audit

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

var errCloudTerrainNeedsWide = errors.New("cloud terrain intermediate needs the original wide audit")

// One private column first holds independently reconstructed local intake.
// After checking every traced input, it becomes opening stock plus intake.
// The ordinary path stores one int64 mass and a signed two-word heat value
// per source; unusual intermediates repeat the same audit at full precision.
type cloudTerrainLedger struct {
	compact []runoff.Liquid
	exact   []terrainLiquid
}

func newCompactCloudTerrain(n int) cloudTerrainLedger {
	return cloudTerrainLedger{compact: make([]runoff.Liquid, n)}
}

func newExactCloudTerrain(n int) cloudTerrainLedger {
	return cloudTerrainLedger{exact: make([]terrainLiquid, n)}
}

func (l cloudTerrainLedger) apply(i int, p runoff.Liquid, subtract bool) bool {
	if l.compact == nil {
		if subtract {
			l.exact[i].subtractParcel(p)
		} else {
			l.exact[i].addParcel(p)
		}
		return true
	}
	current := l.compact[i]
	if p == (runoff.Liquid{}) {
		return true
	}
	if !subtract && current == (runoff.Liquid{}) {
		l.compact[i] = p
		return true
	}
	var kg int64
	var ok bool
	if subtract {
		kg, ok = terrainCompactSubtract(current.Kg, p.Kg)
	} else {
		kg, ok = terrainCompactAdd(current.Kg, p.Kg)
	}
	if !ok {
		return false
	}
	j, ok := terrainCompactHeat(current.SensibleJ, p.SensibleJ, subtract)
	if !ok {
		return false
	}
	l.compact[i] = runoff.Liquid{Kg: kg, SensibleJ: j}
	return true
}

func (l cloudTerrainLedger) matches(i int, p runoff.Liquid) bool {
	if l.compact != nil {
		return l.compact[i] == p
	}
	return l.exact[i].matches(p)
}

func (l cloudTerrainLedger) mismatch(i int, name string, p runoff.Liquid) error {
	if l.compact != nil {
		return terrainCompactMismatch(name, p, l.compact[i])
	}
	return l.exact[i].mismatch(name, p)
}

func (l cloudTerrainLedger) excess(i int, capacity int64) (int64, bool) {
	if l.compact == nil {
		var kg big.Int
		kg.Sub(&l.exact[i].mass, big.NewInt(capacity))
		if kg.Sign() <= 0 {
			return 0, true
		}
		if !kg.IsInt64() {
			return 0, false
		}
		return kg.Int64(), true
	}
	kg, ok := terrainCompactSubtract(l.compact[i].Kg, capacity)
	return max(0, kg), ok
}

func (l cloudTerrainLedger) transfer(i int, kg int64) (runoff.Liquid, error) {
	if l.compact == nil {
		s := &l.exact[i]
		j := new(big.Int).Quo(new(big.Int).Mul(&s.sensible, number(kg)), &s.mass)
		words, err := encodeWords(j)
		if err != nil {
			return runoff.Liquid{}, fmt.Errorf("V3 audit encode exact joules: %w", err)
		}
		return runoff.Liquid{Kg: kg, SensibleJ: words}, nil
	}
	s := l.compact[i]
	j, ok := terrainCompactParcel(s.SensibleJ, kg, s.Kg)
	if !ok {
		return runoff.Liquid{}, errCloudTerrainNeedsWide
	}
	return runoff.Liquid{Kg: kg, SensibleJ: j}, nil
}

func (l cloudTerrainLedger) distribute(parcel runoff.Liquid, parts []originPart) error {
	if l.compact == nil {
		return l.distributeExact(parcel, parts)
	}
	var total, through, previous int64
	for _, p := range parts {
		var ok bool
		total, ok = terrainCompactAdd(total, p.area)
		if !ok || p.area <= 0 {
			return errCloudTerrainNeedsWide
		}
	}
	remaining := parcel
	for _, p := range parts {
		through += p.area // each area is positive and the sum was checked
		prefix, ok := terrainCompactShare(parcel.Kg, through, total)
		if !ok {
			return errCloudTerrainNeedsWide
		}
		kg := prefix - previous // successive nonnegative area prefixes
		previous = prefix
		if kg == 0 {
			continue
		}
		// Split the remaining heat in remaining mass order, not a fresh
		// proportion of the opening heat. The last part takes the residue,
		// including the last signed joule after Quo toward zero.
		j := remaining.SensibleJ
		if j != (model.WideJ{}) && kg != remaining.Kg {
			j, ok = terrainCompactParcel(j, kg, remaining.Kg)
			if !ok {
				return errCloudTerrainNeedsWide
			}
		}
		if !l.apply(p.index, runoff.Liquid{Kg: kg, SensibleJ: j}, false) {
			return errCloudTerrainNeedsWide
		}
		remaining.Kg -= kg
		remaining.SensibleJ, ok = terrainCompactHeat(remaining.SensibleJ, j, true)
		if !ok {
			return errCloudTerrainNeedsWide
		}
	}
	if remaining != (runoff.Liquid{}) {
		return errors.New("V3 audit: same-origin terrain intake lost exact parcel remainder")
	}
	return nil
}

func (l cloudTerrainLedger) distributeExact(parcel runoff.Liquid, parts []originPart) error {
	var total, through, previous int64
	for _, p := range parts {
		total += p.area
	}
	remainingMass := parcel.Kg
	remainingJ := joules(parcel.SensibleJ)
	for _, p := range parts {
		through += p.area
		prefix, err := share(parcel.Kg, through, total)
		if err != nil {
			return fmt.Errorf("V3 audit divide cumulative mass: %w", err)
		}
		kg := prefix - previous
		previous = prefix
		if kg == 0 {
			continue
		}
		j := new(big.Int).Quo(new(big.Int).Mul(remainingJ, number(kg)), number(remainingMass))
		s := &l.exact[p.index]
		s.mass.Add(&s.mass, number(kg))
		s.sensible.Add(&s.sensible, j)
		remainingJ.Sub(remainingJ, j)
		remainingMass -= kg
	}
	if remainingMass != 0 || remainingJ.Sign() != 0 {
		return errors.New("V3 audit: same-origin terrain intake lost exact parcel remainder")
	}
	return nil
}
