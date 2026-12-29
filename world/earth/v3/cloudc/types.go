// Package cloudc composes a separate C candidate after one unchanged B day.
// It never publishes an archive or treats a cloud inventory offer as fallout.
package cloudc

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"math"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water/cloud"
)

const RetainFalloutPolicy = "inactive-retain-cloud/v1"

// LockedCloudCodeSHA256 identifies the three exact runtime source files,
// using the byte framing documented in cloud-source.lock.json.
const LockedCloudCodeSHA256 = "3dda721310b65eb6334b33fc125f04eae2cbedbfeb9c38d60787c65b0a0f7df9"

type Inventory struct{ LiquidKg, IceKg int64 }

type Identity struct {
	BPhysicsSHA256, BAtmosphereSHA256 string
	BPhysicalD0SHA256                 string
	ColumnsSHA256, CloudCodeSHA256    string
	WindowRecipeSHA256                string
	CloudRecipeID, FalloutPolicyID    string
}

// State adds two real persistent pools, never another dry mass or vapor proxy.
// The host must include Identity and every cloud word in the new C state hash.
type State struct {
	Identity Identity
	Core     v3.State
	Clouds   []Inventory
}

type BColumn struct {
	FixedPressurePa, DryMassKg float64
	Geometry                   cloud.ColumnGeometry
}

// BindColumns consumes the actual already-bound B transport mass and Jan total
// pressure. It derives neither a hydrostatic substitute nor a new PRW stock.
func BindColumns(layout model.Grid, mesh model.AirMesh, pressure []float64) ([]BColumn, error) {
	if len(layout.Cells) == 0 || len(mesh.Cells) != len(layout.Cells) || len(pressure) != len(layout.Cells) {
		return nil, fmt.Errorf("C compose: incomplete actual B column binding")
	}
	out := make([]BColumn, len(layout.Cells))
	for i, cell := range layout.Cells {
		if mesh.Cells[i].AreaM2 != cell.AreaM2 {
			return nil, fmt.Errorf("C compose: B mesh area differs at cell %d", i)
		}
		g, err := cloud.V3BGeometry(cell.AreaM2, pressure[i], mesh.Cells[i].MassKg)
		if err != nil {
			return nil, err
		}
		out[i] = BColumn{FixedPressurePa: pressure[i], DryMassKg: mesh.Cells[i].MassKg, Geometry: g}
	}
	return out, nil
}

func ColumnsSHA256(columns []BColumn) string {
	h := sha256.New()
	h.Write([]byte("ORIGIN-C-COLUMNS-FROM-BOUND-B/1\x00"))
	var word [8]byte
	put := func(n uint64) { binary.LittleEndian.PutUint64(word[:], n); h.Write(word[:]) }
	put(uint64(len(columns)))
	for _, c := range columns {
		put(uint64(c.Geometry.AreaM2))
		put(math.Float64bits(c.FixedPressurePa))
		put(math.Float64bits(c.DryMassKg))
		put(math.Float64bits(c.Geometry.SurfacePressurePa))
		put(math.Float64bits(c.Geometry.SensibleCapacityJm2K))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func NewBirth(b v3.State, identity Identity, columns []BColumn, actualBD0SHA string) (State, error) {
	if b.Day != 0 || len(b.Dry) != len(columns) || actualBD0SHA != identity.BPhysicalD0SHA256 {
		return State{}, fmt.Errorf("C compose: birth must be the same real B day zero")
	}
	if err := validateIdentity(identity, columns); err != nil {
		return State{}, err
	}
	return State{Identity: identity, Core: cloneCore(b), Clouds: make([]Inventory, len(b.Dry))}, nil
}

func validateIdentity(id Identity, columns []BColumn) error {
	for _, s := range []string{id.BPhysicsSHA256, id.BAtmosphereSHA256, id.BPhysicalD0SHA256, id.ColumnsSHA256, id.CloudCodeSHA256, id.WindowRecipeSHA256} {
		b, err := hex.DecodeString(s)
		if err != nil || len(b) != 32 || hex.EncodeToString(b) != s {
			return fmt.Errorf("C compose: missing/noncanonical immutable source pin")
		}
	}
	if id.ColumnsSHA256 != ColumnsSHA256(columns) || id.CloudCodeSHA256 != LockedCloudCodeSHA256 || id.CloudRecipeID != cloud.ProfileID || id.FalloutPolicyID != RetainFalloutPolicy {
		return fmt.Errorf("C compose: columns, cloud recipe or explicit retained-fallout identity differs")
	}
	return nil
}

func cloneCore(s v3.State) v3.State {
	s.Dry = slices.Clone(s.Dry)
	s.Wet.Nodes = slices.Clone(s.Wet.Nodes)
	s.Wet.PressureRemainderKg = slices.Clone(s.Wet.PressureRemainderKg)
	s.Runoff = slices.Clone(s.Runoff)
	s.Ice = slices.Clone(s.Ice)
	return s
}
