// Package nextgate is a streaming diagnostic for the next source-bound
// identity. It does not drive physics, publish worlds or migrate old 03.
package nextgate

import (
	"math/big"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/flora"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/native"
)

type Kind string

const (
	Water       Kind = "water-kg"
	Carbon      Kind = "carbon-kgC"
	Heat        Kind = "sensible-J"
	Temperature Kind = "temperature-K"
)

// Field fixes one physical owner and its applicability before observation.
// Water and carbon raw words are whole kg; Heat is whole J. A temperature
// either uses actual producer mK, or aliases a final H field with a frozen
// exact Scale. Alias fields never add that H to inventory a second time.
type Field struct {
	ID, Role, Owner, Source string
	SupportClass            string // wet-class/1, /2, /3; never merge certified/unknown/shelf.
	Kind                    Kind
	AreaM2                  []int64
	Scale                   []*big.Rat // K/raw for temperature; water/carbon scales are fixed here.
	Alias                   string
	MassPartner             string // material-carrying sensible/cold store's actual water field ID.
	LatentJPerKg            int64
	Cold                    bool
	Available               bool
	UnavailableReason       string
}

type CarryKind string

const (
	UnsignedRate   CarryKind = "unsigned-1e9th-kg"
	SignedRate     CarryKind = "signed-1e9th-kg"
	DyadicPlan     CarryKind = "dyadic-subkg-plan"
	BoundFace      CarryKind = "bound-face-numerical-carry"
	BoundedInteger CarryKind = "bounded-integer-numerical-carry"
)

// Numerical carries are persistent numerical state, not extra water or
// latent enthalpy. The typed native/audit adapter must validate source rate
// integration or its actual recurrence; canonical spelling alone is not it.
type CarrySpec struct {
	ID, Source  string
	Kind        CarryKind
	Count       int
	Denominator int64
	Available   bool
}
type Carry struct {
	Integer      int64
	NumeratorHex string
	Shift        uint16
	FloatBits    uint64
}

type Plan struct {
	Grid                                                                   model.Grid
	AionID, RunID, WorldHash, SourceSHA256, ProgramRevision, PhysicsSHA256 string
	Initial                                                                model.DayReceipt
	InitialAnchor                                                          chronos.PrefixAnchor
	Fields                                                                 []Field
	Carries                                                                []CarrySpec
	Capabilities                                                           map[string]string // nonempty recipe/source identity, not a truth claim.
	ClimatePR                                                              []int32           // 12*n original monthly total PR, 1e-9 kg/m2/s; never simulated rain.
	OpenSeaAreaM2                                                          []int64
	PureIceDensityBits                                                     uint64 // independently bound physical density, not optical 900.
	WetNodes                                                               map[string]NodeSupport
	RetentionAreaByClass                                                   map[string][]int64 // fixed shore/basin footprint, not a guessed water extent.
	ArrayBudgetBytes                                                       int64              // explicit host limit for owned bounded arrays, not a peak-RSS promise.
	AirColumns                                                             []AirBinding
	HorizonDays                                                            int    // the immutable native archive limit, not this invocation's target.
	TerrainMode                                                            string // actual d4-source-graph is supported; Global is not presumed.
	Metadata                                                               []MetaSpec
}
type MetaSpec struct {
	ID, Source string
	Count      int
}

type NodeSupport struct {
	Cell        int
	AreaM2      int64
	SourceClass string
}

// View is an ephemeral projection of the actual final typed state. The host
// must not construct it from seven visual fields or post-B/pre-C values.
// Known is optional per field; false means missing, never a zero sample.
type View struct {
	Values  map[string][]model.WideJ
	Known   map[string][]bool
	Carries map[string][]Carry
	Meta    map[string][]uint64 // true codec words, never an extra physical inventory.
}

type Day struct {
	Receipt                                                            model.DayReceipt
	Anchor                                                             chronos.PrefixAnchor
	Before, After                                                      View
	Audit                                                              model.Budget
	AbsorbedSWJ, OutgoingLWJ                                           model.WideJ // gross, independently bound to actual trace.
	AssimilationKgC, AutotrophicRespirationKgC, DetritusRespirationKgC model.WideJ
	ExternalWaterInKg, ExternalWaterOutKg                              model.WideJ
	// CheckActual closes over the same typed before/after/trace. It must
	// check their real state codec, every physical/carry field, raw forcing,
	// real source/face/receiving payments and independent v3audit result.
	// A missing callback is unavailable, never certification by a zero string.
	CheckActual func() error
	Process     *ProcessDay
	Probes      []ProbeSample
	Limits      *LimitDay           // already compacted by the native same-trace reducer.
	CO2         []flora.CO2DayInput // actual D1 plant calls; not film temperatures
}

type Bindings struct {
	CheckPlan    func(Plan) error // independently decoded supports, props and pins.
	CheckInitial func(View, model.DayReceipt) error
}

type Check struct {
	Name, Unit, Scope, Detail                      string
	Passed                                         bool
	Value, Limit                                   float64
	Year, PreviousYear, Month, Day, Row, Col, Band int
	CommittedDay                                   int
}

type Report struct {
	PlantCO2                                                                                   *CO2Proof `json:"plant_co2,omitempty"`
	Schema, Status, RunID, WorldHash, SourceSHA256, ProgramRevision, PhysicsSHA256, PlanSHA256 string
	Days, CompleteYears                                                                        int
	Sealed                                                                                     bool
	FinalAnchor                                                                                chronos.PrefixAnchor
	NativeHead                                                                                 chronos.PrefixAnchor
	CutoffStateSHA256                                                                          string
	WindowFirstDay, WindowLastDay                                                              int
	WindowStartAnchor, WindowEndAnchor                                                         chronos.PrefixAnchor
	Checks                                                                                     []Check
	Unavailable                                                                                []string
	UnavailableDiagnostics                                                                     []string
	ProbeMonths                                                                                []ProbeMonth
	WaterMonths                                                                                []WaterMonth
	Limits                                                                                     []LimitSummary
	Note                                                                                       string
}

type Sequence = native.History

// These are roles, not guessed state fields. A class may be independently
// proven absent by CheckPlan, but a missing decoder cannot invent that fact.
var requiredRoles = []string{
	"vapor", "cloud-liquid", "cloud-ice", "soil-liquid", "bare-snow",
	"grounded-snow", "shelf-snow", "grounded-smb", "shelf-smb",
	"wet-liquid", "pure-salt-ice", "supported-floating-snow", "detached-floating-snow", "iceberg", "retained-liquid",
	"live-carbon", "detritus-carbon", "air-sensible", "land-sensible", "fixed-ice-sensible",
	"wet-liquid-sensible", "pure-salt-ice-cold", "supported-floating-snow-cold", "detached-floating-snow-cold", "iceberg-cold",
	"bare-snow-cold", "grounded-snow-cold", "shelf-snow-cold", "grounded-smb-cold", "shelf-smb-cold", "retained-liquid-sensible",
	"air-temperature", "land-temperature", "fixed-ice-temperature", "mixed-layer-temperature-proxy",
}

var requiredCapabilities = []string{
	"complete-native-state-codec", "all-numerical-carries", "independent-per-pool-daily-audit",
	"actual-source-forcing-and-face-audit", "fixed-physical-supports", "final-C-air-H-and-bound-capacity",
	"pure-salt-ice-mass-and-actual-area", "physiological-CO2-witness", "actual-process-and-demand-trace",
	"compact-constraint-day-source",
	"fixed-nonleap-365-day-forcing-calendar",
}

func RequiredRoles() []string        { return append([]string(nil), requiredRoles...) }
func RequiredCapabilities() []string { return append([]string(nil), requiredCapabilities...) }
