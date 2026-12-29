// Package cloudfallout is a separate finite old-cloud landing transaction.
// It is not an update/migration of C-held and never issues a native ACK.
package cloudfallout

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/v3/cloudc"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

const LandingPolicy = "bare-only-same-phase-area-prefix-no-extra-candidate-atomic/v1"
const LockedFalloutCodeSHA256 = "e252c0a70f115862072870b72864d4df8f11710922c15ef835ecacca11c7bf6e"

type Identity struct {
	BareExtraLiquid                                                                      bool            `json:",omitempty"`
	BareExtraIce                                                                         bool            `json:",omitempty"`
	GroundedExtraLiquid                                                                  bool            `json:",omitempty"`
	GroundedExtraIce                                                                     bool            `json:",omitempty"`
	ExtraPolicyID                                                                        string          `json:"extra_policy_id,omitempty"`
	PostAdjustment                                                                       cloudc.Identity // same B birth/column/window; post-adjustment always retains
	FalloutRecipeID, FalloutCodeSHA256, SitesSHA256, LandingPolicyID, ReceiverCodeSHA256 string
	Enabled                                                                              bool
	WetExtraLiquid, WetExtraIce, ShelfExtraLiquid, ShelfExtraIce                         bool
}

type State struct {
	Identity Identity
	Core     v3.State
	Clouds   []cloudc.Inventory
	Carry    []cloud.FalloutCarryV3 // numerical fractional progress, never extra physical water
}

type Binding struct {
	Layout  model.Grid
	Columns []cloudc.BColumn
	Sites   []v3.SurfaceSite // exact immutable B physical sites, in original order
}

// Seam is the real original B source-E + atmospheric transport result BEFORE
// ordinary P/dew/frost. An already completed B/C day cannot be rewound here.
type Seam struct {
	OpeningCut, BeforePSHA256 string
	Core                      v3.State
	Requests                  []water.WaterV3Requests // integrated once with original raw rates/carries
	Prepared                  v3.Prepared             // original source-E receipt, never overwritten by cloud receipts
	Air                       model.AirTransfer       // original transport result, never rerun
}

type SiteOffer struct {
	Site                              v3.SurfaceSite
	SiteID                            string
	Original                          model.WaterV2Demand
	ScheduledLiquidKg, ScheduledIceKg int64 // disjoint area-prefix shares, not acceptance
	LiquidCeilingKg, IceCeilingKg     int64 // additionally bounded by same-site Rain/Snow
}

type ResidualSite struct {
	Site                       v3.SurfaceSite
	SiteID                     string
	Original                   model.WaterV2Demand
	Vapor                      model.WaterV2Demand // actual same-phase credit removed; dew unchanged, E already paid
	RainCreditKg, SnowCreditKg int64
}

type LandingReceipt struct {
	OpeningCut, ScheduleID, SiteID, ReceiptID string
	Site                                      v3.SurfaceSite
	AcceptedLiquidKg, AcceptedIceKg           int64
	Before                                    water.DryStateV3
	Applied                                   water.DrySettledV3 // actual water.SettleDryV3 result, not a source quote
	PhaseIntoReceiverJ                        model.WideJ
	BlockedReason                             string
}

type CellFallTrace struct {
	Opening  cloud.FalloutOpeningV3
	Schedule cloud.FalloutScheduleV3
	Offers   []SiteOffer
	Landings []LandingReceipt
	Receipt  cloud.ScheduledFalloutReceiptV3
	Settled  cloud.FalloutSettlementV3
}

// Plan/Applied seal the actual source/receiver computations. Their exports
// return copies; callers cannot mint a positive receiver by setting a boolean.
type Plan struct {
	valid   bool
	binding Binding
	opening State
	seam    Seam
	plans   []cloud.FalloutPlanV3
	traces  []CellFallTrace
}

type Applied struct {
	valid    bool
	plan     Plan
	core     v3.State
	cells    []CellFallTrace
	residual []ResidualSite
	runoff   []runoff.RunoffInput
}

type OrdinaryInput struct {
	OpeningCut, BeforePSHA256 string
	TargetDay                 int64
	Core                      v3.State // real bare update already present, ordinary P starts here
	Requests                  []ResidualSite
	RawRequests               []water.WaterV3Requests // original carries must still be committed once
	CloudRunoff               []runoff.RunoffInput    // merge with ordinary same-origin runoff BEFORE TerrainIntake
}

func SitesSHA256(sites []v3.SurfaceSite) string {
	body, _ := json.Marshal(sites)
	h := sha256.New()
	h.Write([]byte("ORIGIN-C-FALLOUT-B-SITES/1\x00"))
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}

func NewBirth(b v3.State, id Identity, binding Binding, actualBD0SHA string) (State, error) {
	held, err := cloudc.NewBirth(b, id.PostAdjustment, binding.Columns, actualBD0SHA)
	if err != nil {
		return State{}, err
	}
	if err := validateIdentity(id, binding); err != nil {
		return State{}, err
	}
	return State{Identity: id, Core: held.Core, Clouds: held.Clouds, Carry: make([]cloud.FalloutCarryV3, len(b.Dry))}, nil
}

func validateIdentity(id Identity, b Binding) error {
	if id.FalloutRecipeID != cloud.FalloutRecipeV3 || id.FalloutCodeSHA256 != LockedFalloutCodeSHA256 || id.SitesSHA256 != SitesSHA256(b.Sites) || (id.LandingPolicyID != LandingPolicy && !isFullLandingPolicy(id.LandingPolicyID)) ||
		id.PostAdjustment.ColumnsSHA256 != cloudc.ColumnsSHA256(b.Columns) || id.PostAdjustment.CloudCodeSHA256 != cloudc.LockedCloudCodeSHA256 || id.PostAdjustment.CloudRecipeID != cloud.ProfileID ||
		id.PostAdjustment.FalloutPolicyID != cloudc.RetainFalloutPolicy || id.PostAdjustment.WindowRecipeSHA256 != cloudc.CWindowRecipeSHA256() {
		return fmt.Errorf("C fallout: changed same-B/C source, finite recipe, site order or explicit landing identity")
	}
	if id.LandingPolicyID == FullLandingPolicy && id.ReceiverCodeSHA256 != LockedReceiverCodeSHA256 {
		return fmt.Errorf("C fallout: changed actual receiver implementation bytes")
	}
	if id.LandingPolicyID == GroundedLandingPolicy && id.ReceiverCodeSHA256 != GroundedReceiverCodeSHA256 {
		return fmt.Errorf("C grounded: changed actual grounded receiver source bytes")
	}
	if id.LandingPolicyID == MaterialLandingPolicy {
		if id.ExtraPolicyID != cloudlanding.StableExtraPolicyV1 || id.ReceiverCodeSHA256 != MaterialReceiverCodeSHA256 {
			return fmt.Errorf("C material receiving: wrong source/extra policy identity")
		}
	} else if id.BareExtraLiquid || id.BareExtraIce || id.GroundedExtraLiquid || id.GroundedExtraIce || id.ExtraPolicyID != "" {
		return fmt.Errorf("C material receiving: legacy identity cannot inherit new phase permissions")
	}
	if id.LandingPolicyID == LandingPolicy && (id.WetExtraLiquid || id.WetExtraIce || id.ShelfExtraLiquid || id.ShelfExtraIce) {
		return fmt.Errorf("C fallout: legacy bare fragment cannot enable extra receiving")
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
func cloneBinding(b Binding) Binding {
	b.Layout.Cells = slices.Clone(b.Layout.Cells)
	b.Columns = slices.Clone(b.Columns)
	b.Sites = slices.Clone(b.Sites)
	return b
}
