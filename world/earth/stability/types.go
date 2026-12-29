// Package stability observes committed V2 days. It never drives a world or
// grants native authority; its report is a bounded, independently recomputable
// diagnostic of the fixed 21-year engineering gate.
package stability

import (
	"io"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth/model"
)

// ExtraPool declares an additional modeled water or carbon inventory. Its
// applicability area is fixed at construction, not selected from the result.
type ExtraPool struct {
	Name           string
	Kind           string // "water" or "carbon"
	AreaM2         []int64
	Initial        []int64
	LatentJPerKg   int64 // water's phase-reference enthalpy; zero for liquid
	DiagnosticOnly bool
}

type Physics struct {
	CO2MilliPPM, CH4PPB, N2OPPB int32
	EccentricityMillionths      int32
	ObliquityMilliDeg           int32
	PerihelionMinus180MilliDeg  int32
	EquinoxDayOfYear            int
	CO2ResponseEvidenceSHA256   string
}

type Config struct {
	RunID               string
	SourceSHA256        string
	WorldHash           string
	ProgramRevision     string
	Scenario            string
	VerifyCO2Evidence   func(EvidenceBinding) error
	VerifyFixedGeometry func(FixedGeometryBinding) error
	VerifyDynamicIce    func(IceEvidenceBinding) error
	InitialAnchor       chronos.PrefixAnchor
	SeaIceDensityKgM3   float64
	ExtraPools          []ExtraPool
	Physics             Physics
	// Proof receives one compact JSON record per committed day. It is not
	// a second world ledger and contains no daily cell field arrays.
	Proof io.Writer
}

// Day is an after-ACK view. The caller supplies the actual independent daily
// audit and source selection, not a residual inferred from changed inventory.
// Missing SeaIceCoverPPM or Drivers is recorded as unavailable, not as zero.
type Day struct {
	RunID               string
	Receipt             model.DayReceipt
	Anchor              chronos.PrefixAnchor
	Before, After       []model.CellState
	BeforeIce, AfterIce []model.V2IceState
	Trace               []model.V2CellTrace
	AirFaces            []model.FaceTransfer
	SeaFaces            []model.SeaFaceTransfer
	Drivers             []model.V2Drivers
	SeaIceCoverPPM      []int32
	DynamicIce          []IceGeometry
	ExtraPools          map[string][]int64
	Audit               model.Budget
}

// IceGeometry is physical marine ice, excluding overlying snow and iceberg
// mass. Area is an exact rational square-metre quantity, not truncated ppm.
type IceGeometry struct {
	AreaM2Numerator, AreaM2Denominator string
	IceMassKg                          int64
	SnowMassKg                         int64
}

type Check struct {
	Name          string  `json:"name"`
	Unit          string  `json:"unit"`
	Scope         string  `json:"scope"`
	Value         float64 `json:"value"`
	Limit         float64 `json:"limit"`
	Relation      string  `json:"relation"` // "at-most", "at-least", or "equal"
	Passed        bool    `json:"passed"`
	Year          int     `json:"year,omitempty"`
	PreviousYear  int     `json:"previous_year,omitempty"`
	Month         int     `json:"month,omitempty"`
	Day           int     `json:"day,omitempty"`
	Row           int     `json:"row,omitempty"`
	Col           int     `json:"col,omitempty"`
	Band          int     `json:"five_degree_band,omitempty"`
	Detail        string  `json:"detail,omitempty"`
	RequestedKg   string  `json:"requested_kg,omitempty"`
	PaidKg        string  `json:"paid_kg,omitempty"`
	FractionExact string  `json:"fraction_exact,omitempty"`
}

type Report struct {
	Schema            string               `json:"schema"`
	Status            string               `json:"status"` // incomplete, failed, or passed
	RunID             string               `json:"run_id"`
	SourceSHA256      string               `json:"source_sha256"`
	WorldHash         string               `json:"world_hash"`
	ProgramRevision   string               `json:"program_revision"`
	StateFamily       string               `json:"state_family"`
	Physics           Physics              `json:"physics"`
	SeaIceDensityKgM3 float64              `json:"sea_ice_density_kg_m3"`
	CommittedDays     int                  `json:"committed_days"`
	CompleteYears     int                  `json:"complete_years"`
	FirstCheckDay     int                  `json:"first_check_day"`
	FinalAnchor       chronos.PrefixAnchor `json:"final_anchor"`
	EvidenceSHA256    string               `json:"evidence_sha256"`
	Checks            []Check              `json:"checks"`
	Unavailable       []string             `json:"unavailable"`
	PairYears         []int                `json:"pair_years"`
	TrendYears        []int                `json:"trend_years"`
	Note              string               `json:"note"`
}

type exactDaily struct {
	Complete      bool   `json:"complete"`
	WaterOpening  string `json:"water_opening_kg"`
	WaterClosing  string `json:"water_closing_kg"`
	HeatOpening   string `json:"heat_opening_j"`
	HeatClosing   string `json:"heat_closing_j"`
	AbsorbedSW    string `json:"absorbed_sw_j"`
	OutgoingLW    string `json:"outgoing_lw_j"`
	WaterResidual string `json:"water_residual_kg"`
	HeatResidual  string `json:"heat_residual_j"`
}

type dailyProof struct {
	Day         int                  `json:"day"`
	StateSHA256 string               `json:"state_sha256"`
	Anchor      chronos.PrefixAnchor `json:"anchor"`
	Exact       exactDaily           `json:"exact"`
	PriorSHA256 string               `json:"prior_proof_sha256"`
}

// EvidenceBinding must be resolved by the independent local witness verifier.
type EvidenceBinding struct {
	SHA256, ProgramRevision, SourceSHA256, WorldHash string
	Physics                                          Physics
}

// These callbacks must check independently decoded source material or an
// independently reproducible physical partition. Caller-provided numbers by
// themselves are not evidence of fixed masks or pure marine ice geometry.
type FixedGeometryBinding struct {
	SourceSHA256, WorldHash, ProgramRevision string
	Grid                                     model.Grid
}

type IceEvidenceBinding struct {
	SourceSHA256, WorldHash, ProgramRevision string
	Day                                      int
	StateSHA256                              string
	Anchor                                   chronos.PrefixAnchor
	DensityKgM3                              float64
	Geometry                                 []IceGeometry
}
