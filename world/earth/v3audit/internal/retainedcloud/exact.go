package retainedcloud

import (
	"fmt"
	"math/big"

	"github.com/origin-realm/origin/world/earth/internal/auditwhole"
	"github.com/origin-realm/origin/world/earth/model"
)

const VaporJ = int64(2_500_000)
const FusionJ = int64(334_000)

func i(v int64) *big.Int      { return big.NewInt(v) }
func mul(a, b int64) *big.Int { return new(big.Int).Mul(i(a), i(b)) }
func add(v ...*big.Int) *big.Int {
	r := new(big.Int)
	for _, x := range v {
		r.Add(r, x)
	}
	return r
}
func sub(a, b *big.Int) *big.Int { return new(big.Int).Sub(a, b) }

// Whole checks and decodes a normalized heat/remainder pair.
func Whole(e model.Energy, area int64) (*big.Int, error) {
	return auditwhole.Energy(e, area)
}

// WholeUnchecked decodes a heat pair that has already been validated.
func WholeUnchecked(e model.Energy, area int64) *big.Int {
	return auditwhole.EnergyUnchecked(e, area)
}
func eq(name string, got, want *big.Int) error {
	if got.Cmp(want) != 0 {
		return fmt.Errorf("C independent audit %s: got %s want %s residual %s", name, got, want, sub(got, want))
	}
	return nil
}
