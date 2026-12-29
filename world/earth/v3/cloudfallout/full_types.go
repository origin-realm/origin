package cloudfallout

import (
	"fmt"
	"math/big"
	"strings"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/v3"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/cloud"
	"github.com/origin-realm/origin/world/earth/water/cloudlanding"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

const StateScheme = "origin.earth.cloud-fallout/1"
const FullLandingPolicy = "bare-wet-shelf-same-phase-area-prefix-explicit-extra-final-exact/v2"
const LockedReceiverCodeSHA256 = "362c68bdb98ca266dff95ab630229fb487ec609dd9df6e3c3e362f67b7b50e26"

type FullBinding struct {
	Base            Binding
	Wet             v3.WetEngine // same actual solver instance for local preview and one final step
	WetSupports     []wetstep.Support
	IceSupports     []water.IceSupport
	Terrain         cloudlanding.ShelfTerrain
	DryCapacity     cloudlanding.DryCapacity
	VerifyWet       func(wetstep.State, []wetstep.Posting, []wetstep.PhaseWindow, wetstep.Result) error
	VerifyWetSimple func(wetstep.State, []wetstep.Posting, []wetstep.PhaseWindow, []wetstep.SimpleContactGrant, wetstep.Result) error
}

type AuditFull func(model.Grid, State, DayResult) (model.Budget, error)

type DayResult struct {
	State  State
	Budget model.Budget
	Trace  FullTrace
}

type FullTrace struct {
	OpeningCut, BeforePSHA256 string
	Forcing                   []model.Forcing
	Drivers                   []model.V2Drivers
	OriginalSeam              Seam
	Core                      v3.Trace // original E/air and ordinary residual-P trace, not a whole-B receipt
	CoreState                 v3.State // ordinary source-settled core before held post-adjustment
	CoreStateSHA256           string
	Cells                     []PostCellTrace
	FinalTemperature          []model.Temperatures
	SitePayments              []SitePaymentTrace
	Receivers                 FullReceiverTrace
}

type FullReceiverTrace struct {
	MaterialBare                              []MaterialBareTrace          `json:"material_bare,omitempty"`
	Grounded                                  []GroundedReceiverTrace      `json:"grounded,omitempty"`
	WetMode                                   string                       `json:"wet_mode,omitempty"`
	SimpleContacts                            []wetstep.SimpleContactGrant `json:"simple_contacts,omitempty"`
	OpeningWet                                wetstep.State
	LocalQuote                                wetstep.SourceQuote
	Prefix                                    []wetstep.Posting
	PrefixPreview                             wetstep.SourceQuote
	Submitted                                 []wetstep.Posting
	PhaseWindows                              []wetstep.PhaseWindow
	FinalWet                                  wetstep.Result
	Wet                                       []WetReceiverTrace
	Shelf                                     []ShelfReceiverTrace
	BareConsumed                              map[int]water.DryStateV3
	FixedConsumed                             map[int]water.IceSupportStockV3
	CloudRunoff, OrdinaryRunoff, MergedRunoff []runoffInputPublic
}

// Alias keeps the true original origin/parcel type; this is not another store.
type runoffInputPublic = runoff.RunoffInput

type WetReceiverTrace struct {
	Offer                                                                      cloudlanding.Offer
	Node                                                                       int
	Support                                                                    wetstep.Support
	PostEStock                                                                 wetstep.NodeStock
	Posts                                                                      []wetstep.Posting
	ReservedMeltJ, RemainingWarmJ, PlannedOrdinarySnowCostJ, OrdinarySnowCostJ model.WideJ
	SharedWindow                                                               bool
	Preview, Actual                                                            cloudlanding.WetResult
}

type ShelfReceiverTrace struct {
	Offer           cloudlanding.Offer
	Support         water.IceSupport
	PostEStock      water.IceSupportStockV3
	Application     cloudlanding.ShelfApplication
	Preview, Actual cloudlanding.ShelfResult
	Consumed        water.IceSupportStockV3
	Receipts        []cloudlanding.ShelfReceipt
}

func NewFullBirth(b v3.State, id Identity, cfg FullBinding, actualBD0SHA string) (State, error) {
	if !isFullLandingPolicy(id.LandingPolicyID) || cfg.Wet == nil || !hasBoundWetVerifier(cfg, b.Wet.Scheme) {
		return State{}, fmt.Errorf("C fallout: full birth needs real receiver/source/state verification binding")
	}
	return NewBirth(b, id, cfg.Base, actualBD0SHA)
}

// ValidateCarry rejects noncanonical persistence; it does not normalize state
// or turn sub-kg progress into material. Zero is exclusively empty hex/shift0.
func ValidateCarry(c cloud.FalloutCarryV3) error {
	for _, f := range []cloud.DyadicFractionV3{c.Liquid, c.Ice} {
		if f.NumeratorHex == "" && f.Shift == 0 {
			continue
		}
		n, ok := new(big.Int).SetString(f.NumeratorHex, 16)
		if !ok || n.Sign() <= 0 || f.Shift == 0 || f.Shift > 1074 || n.Bit(0) != 1 || n.BitLen() > int(f.Shift) || n.Text(16) != f.NumeratorHex || strings.HasPrefix(f.NumeratorHex, "0") {
			return fmt.Errorf("C fallout: noncanonical dyadic carry")
		}
	}
	return nil
}

type SitePaymentTrace struct {
	SiteID                                                          string
	Cell                                                            int
	Original, VaporResidual, VaporPaid, VaporUnmet                  model.WaterV2Demand
	CloudRainCreditKg, CloudSnowCreditKg, ExtraLiquidKg, ExtraIceKg int64
}
