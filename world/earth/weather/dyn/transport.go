package dyn

import (
	"errors"
	"fmt"
	"math"
	"math/big"

	"github.com/origin-realm/origin/world/earth/weather/dyn/internal/drymass"
)

const (
	TransportMaxCells = 4096
	TransportMaxSteps = 64
)

// TransportRequest describes a bounded grid indexed longitude fastest, then
// south to north, then bottom to top. Dry mass starts at area * thickness / g
// rounded to even kilograms, using g = 9.81 m/s² (not EarthDryV1).
// ActualLayerPa optionally overrides the thickness per cell. A nil VaporKG disables donor-cell vapor transport.
type TransportRequest struct {
	NX, NY        int
	RowAreaM2     []float64
	LayerPa       []float64
	ActualLayerPa []float64
	VaporKG       []int64
	Steps         []TransportStep
}

// TransportStep supplies mass fluxes for one 450- or 900-second segment.
// X and Y (Pa m²/s) enter from west and south; W (Pa/s) points down from
// the indexed layer. Longitude wraps. South-polar Y and surface W slots
// must be zero. Northern and top boundaries are implicit and closed.
type TransportStep struct {
	Seconds int
	X, Y, W []float64
}

// TransportRounding lists cell indices for active, nonzero inputs whose face
// transfer rounded to zero kg. The report uses the committed plan, not a rerun.
type TransportRounding struct {
	X, Y, W []int
}

// TransportResult is the final inventory of a wholly successful request.
// Per-cell kilograms are integers; totals are exact decimal kilograms.
// VaporRemainder approximates the exact fractional payment carry for display
// only; it is neither extra vapor nor a state to use for continuing settlement.
// Use NewTransportSession to retain committed transport state across steps.
// Wet result fields are empty for a dry-only request.
type TransportResult struct {
	DryKG, VaporKG []int64
	TotalDryKG     string
	TotalVaporKG   string
	VaporRemainder []float64
	Steps          uint64
	RoundedToZero  []TransportRounding
}

// SettleTransport executes prescribed face transports; it does not compute
// weather or change its input slices. On any failure, no partial result is
// returned. Initial stocks must round to positive dry kg, and wet settlement
// rejects exhaustion of any dry cell at any payment. All a payment's outgoing
// faces draw from opening stock, never from that payment's incoming receipts.
func SettleTransport(req TransportRequest) (TransportResult, error) {
	if err := validateTransport(req); err != nil {
		return TransportResult{}, err
	}
	ledger, err := openTransportLedger(req)
	if err != nil {
		return TransportResult{}, err
	}
	answer := TransportResult{RoundedToZero: make([]TransportRounding, 0, len(req.Steps))}
	for i, step := range req.Steps {
		rounded, err := ledger.StepWithRoundingReport(float64(step.Seconds), step.X, step.Y, step.W)
		if err != nil {
			return TransportResult{}, fmt.Errorf("step %d: %w", i+1, err)
		}
		answer.RoundedToZero = append(answer.RoundedToZero, TransportRounding{
			X: rounded[0], Y: rounded[1], W: rounded[2],
		})
	}
	answer.Steps = ledger.Checks()
	answer.DryKG = ledger.Stocks()
	answer.TotalDryKG = ledger.TotalKG()
	if req.VaporKG != nil {
		answer.VaporKG = make([]int64, len(req.VaporKG))
		answer.VaporRemainder = make([]float64, len(req.VaporKG))
		ledger.Vapor(answer.VaporKG, answer.VaporRemainder)
		answer.TotalVaporKG = transportTotalKG(answer.VaporKG)
		if answer.TotalVaporKG != transportTotalKG(req.VaporKG) {
			return TransportResult{}, errors.New("vapor stock was not conserved")
		}
	}
	return answer, nil
}

func openTransportLedger(req TransportRequest) (*drymass.Ledger, error) {
	var ledger *drymass.Ledger
	var err error
	if req.ActualLayerPa == nil {
		ledger, err = drymass.New(req.NX, req.NY, req.LayerPa, req.RowAreaM2)
	} else {
		ledger, err = drymass.NewColumns(req.NX, req.NY, req.LayerPa, req.RowAreaM2, req.ActualLayerPa)
	}
	if err != nil {
		return nil, err
	}
	for cell, kg := range ledger.Stocks() {
		if kg == 0 {
			return nil, fmt.Errorf("initial dry stock in cell %d rounds to zero kg", cell)
		}
	}
	if req.VaporKG != nil {
		if err := ledger.SetVapor(req.VaporKG); err != nil {
			return nil, err
		}
	}
	return ledger, nil
}

func validateTransportOpening(req TransportRequest) error {
	nz := len(req.LayerPa)
	// Divide before multiplying to also be safe on 32-bit hosts.
	if req.NX < 1 || req.NY < 1 || nz < 1 || req.NX > TransportMaxCells/req.NY/nz {
		return fmt.Errorf("grid must have positive dimensions and at most %d cells", TransportMaxCells)
	}
	cells := req.NX * req.NY * nz
	for _, field := range []struct {
		name string
		data []float64
		want int
	}{
		{"row_area_m2", req.RowAreaM2, req.NY},
		{"layer_pa", req.LayerPa, nz},
		{"actual_layer_pa", req.ActualLayerPa, cells},
	} {
		if field.name == "actual_layer_pa" && field.data == nil {
			continue
		}
		if len(field.data) != field.want {
			return fmt.Errorf("%s: got %d entries, want %d", field.name, len(field.data), field.want)
		}
		for i, value := range field.data {
			if !(value > 0) || math.IsInf(value, 0) {
				return fmt.Errorf("%s[%d]: must be positive and finite", field.name, i)
			}
		}
	}
	if req.VaporKG != nil && len(req.VaporKG) != cells {
		return fmt.Errorf("vapor_kg: got %d entries, want %d", len(req.VaporKG), cells)
	}
	return nil
}

func validateTransport(req TransportRequest) error {
	if err := validateTransportOpening(req); err != nil {
		return err
	}
	cells := req.NX * req.NY * len(req.LayerPa)
	if len(req.Steps) == 0 {
		return errors.New("steps: at least one step required")
	}
	if len(req.Steps) > TransportMaxSteps {
		return fmt.Errorf("steps: more than %d entries", TransportMaxSteps)
	}
	for i, step := range req.Steps {
		if err := validateTransportStep(step, req.NX, req.NY, cells); err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
	}
	return nil
}

func validateTransportStep(step TransportStep, nx, ny, cells int) error {
	if step.Seconds != 450 && step.Seconds != 900 {
		return errors.New("seconds: want 450 or 900")
	}
	for _, axis := range []struct {
		name string
		flux []float64
	}{{"x", step.X}, {"y", step.Y}, {"w", step.W}} {
		if len(axis.flux) != cells {
			return fmt.Errorf("%s: got %d entries, want %d", axis.name, len(axis.flux), cells)
		}
		for cell, value := range axis.flux {
			if math.IsNaN(value) || math.IsInf(value, 0) {
				return fmt.Errorf("%s[%d]: nonfinite flux", axis.name, cell)
			}
		}
	}
	for cell := range step.X {
		if nx == 1 && step.X[cell] != 0 {
			return fmt.Errorf("x[%d]: a one-longitude grid has only self-faces", cell)
		}
		if cell/nx%ny == 0 && step.Y[cell] != 0 {
			return fmt.Errorf("y[%d]: south polar face must be zero", cell)
		}
		if cell < nx*ny && step.W[cell] != 0 {
			return fmt.Errorf("w[%d]: surface-pressure slot must be zero; not a mass transfer", cell)
		}
	}
	return nil
}

func transportTotalKG(kg []int64) string {
	var total, cell big.Int
	for _, mass := range kg {
		total.Add(&total, cell.SetInt64(mass))
	}
	return total.String()
}
