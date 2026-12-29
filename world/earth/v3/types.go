package v3

import (
	"github.com/origin-realm/origin/world/earth/heat"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
	"github.com/origin-realm/origin/world/earth/water"
	"github.com/origin-realm/origin/world/earth/water/runoff"
)

// DryHeat deliberately has no marine field. Wet liquid, salt ice, floating
// snow and icebergs have exactly one owner: State.Wet's supported nodes.
type DryHeat struct {
	Air, Land, FixedIce model.Energy
}

func (h DryHeat) Model() model.HeatState {
	return model.HeatState{Air: h.Air, Land: h.Land, Ice: h.FixedIce}
}

type DryCell struct {
	Heat    DryHeat
	VaporKg int64
	Water   water.DryStateV3
	Flora   model.FloraState
}

type State struct {
	Day                             int64
	RunoffSHA256, IceSupportsSHA256 string
	Dry                             []DryCell
	Wet                             wetstep.State
	Runoff                          []runoff.Liquid
	Ice                             []water.IceSupportStockV3
}

type RunoffSite struct {
	SurfaceID, Cell int
}

// Prepared is a quote against the pristine cut. Dry.VaporKg remains at its
// opening value; Compute adds only the typed actually paid evaporation below.
// Surface.Dry already includes wet sensible counterparts, which are not added
// to Air a second time. No preview in this type authorizes publication.
type Prepared struct {
	Dry          []DryCell
	Requests     []water.WaterV3Requests
	BareDemand   []model.WaterV2Demand // witnessed physical site share, not a second request
	Surface      []heat.SurfaceResultV3
	FixedHeat    []heat.FixedIceHeatV3
	DryEvap      []water.DryPreparedV3
	RunoffDemand []runoff.EvaporationDemand
	IceEvap      []water.IceSupportPreparedV3
	LocalPosts   []wetstep.Posting
}

// Planned holds real source parcels reserved after actual vapor transport.
// LocalPosts are appended after Prepared.LocalPosts, never reordered. Dry
// condensation is paid only by FinalizeDry against the final wet receipts.
type BareDeposition struct {
	RainKg, DewLiquidKg int64
	Snowfall, Frost     water.IceSupportParcel
}

type CondensationPlan struct {
	Cell           int
	Offers         []water.WaterV3SiteDemand
	ConfirmedLocal []water.WaterV3SiteDemand
	WetDeposits    []WetDeposit
}

// WetDeposit is an all-or-none group of already quoted wet postings. Its
// confirmed phase demand is paid only when every exact final receipt accepts.
type WetDeposit struct {
	SiteID     int
	ReceiptIDs []string
	Paid       model.WaterV2Demand
	AirHeatJ   model.WideJ
}

type CondensationReceipt struct {
	Cell              int
	Offers, Confirmed []water.WaterV3SiteDemand
	RemainingVaporKg  int64
	Paid              model.WaterV2Demand
}

type DryFinalization struct {
	Cells        []DryCell
	Temperature  []model.Temperatures
	Water        []water.DrySettledV3
	BareDeposits []BareDeposition
	Condensation []CondensationReceipt
	Flora        []model.FloraDay
}

type Planned struct {
	WetPosts      []wetstep.Posting
	TerrainInputs []runoff.RunoffInput
	Condensation  []CondensationPlan
	DryAfterLocal []DryCell
	DrySettled    []water.DrySettledV3
	BareDeposits  []BareDeposition
	FixedHeat     []heat.FixedIceHeatV3
	Phases        []wetstep.PhaseWindow
	RunoffIn      []runoff.Liquid
	IceForcing    []water.IceSupportForcingV3
	IcePrior      []water.IceSupportStockV3 `json:"cloud_fallout_ice_prior,omitempty"` // optional exact pre-ordinary material receiver
}

type Trace struct {
	OpeningCut        string
	RunoffOpeningEvap []runoff.EvaporationReceipt
	LocalQuote        wetstep.SourceQuote
	SubmittedPosts    []wetstep.Posting
	Prepared          Prepared
	Air               model.AirTransfer
	Plan              Planned
	Wet               wetstep.Result
	Runoff            runoff.SpillResult
	Ice               []water.IceSupportResultV3
	FinalTemperature  []model.Temperatures
	FinalDry          DryFinalization
}

type DayResult struct {
	State  State
	Budget model.Budget
	Trace  Trace
}

// WetEngine is directly implemented by *wetstep.Solver. QuoteSources is
// uncommittable. Step must receive the pristine wet state once for this day.
type WetEngine interface {
	QuoteSources(wetstep.State, []wetstep.Posting) (wetstep.SourceQuote, error)
	Step(wetstep.State, []wetstep.Posting, []wetstep.PhaseWindow, int64) (wetstep.Result, error)
}

// Operators are pinned physical adapters, not fallbacks. The composer owns
// quote/final-receipt matching, upstream resolves, the common day and atomic
// candidate boundary. Missing dry/ice bindings are an error, never a dry pass.
type Operators struct {
	openingPrepare func(model.Grid, State, []model.Forcing, []model.V2Drivers, []water.WaterV3Requests, *[]runoff.EvaporationReceipt) (Prepared, error)
	OpeningCut     string
	Wet            WetEngine
	WetSupports    []wetstep.Support
	RunoffSites    []RunoffSite
	IceSupports    []water.IceSupport
	Prepare        func(model.Grid, State, []model.Forcing, []model.V2Drivers, []water.WaterV3Requests) (Prepared, error)
	Air            func([]model.Energy, []int64) (model.AirTransfer, error)
	PlanAfterAir   func(model.Grid, State, Prepared, model.AirTransfer, []model.Forcing, []model.V2Drivers) (Planned, error)
	OfferRunoff    func(string, []runoff.Liquid, []runoff.Liquid, []runoff.EvaporationDemand) (*runoff.MarineOffer, error)
	FinalizeDry    func(model.Grid, State, Prepared, model.AirTransfer, Planned, wetstep.Result, runoff.SpillResult, []water.IceSupportResultV3, []model.Forcing, []model.V2Drivers) (DryFinalization, error)
	Audit          func(model.Grid, State, State, []model.Forcing, []model.V2Drivers, Trace) (model.Budget, error)
}
