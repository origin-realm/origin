package dyn

import (
	"errors"
	"math"

	"github.com/origin-realm/origin/world/earth/weather/dyn/internal/drymass"
)

// A live run is not limited to one request's step count. Keep its wet arithmetic
// within the denominator size already implied by a maximum one-shot request.
const transportSessionCarryBits = TransportMaxSteps * drymass.CarryGrowthBitsPerStep

// TransportSession keeps one live prescribed-transport ledger. Give it one
// ordered stream of complete steps; do not copy it or call it concurrently.
// It settles prescribed transport, not weather. Checkpoint exports a closed
// step boundary; the caller decides where and when to persist it.
type TransportSession struct {
	ledger        *drymass.Ledger
	nx, ny, cells int
	wet           bool
}

// TransportInventory is the last committed inventory of a live session.
// VaporRemainder is a display approximation, not an independent water stock
// or resumable state. Rounding evidence is returned by the particular Step.
type TransportInventory struct {
	DryKG, VaporKG []int64
	TotalDryKG     string
	TotalVaporKG   string
	VaporRemainder []float64
	Steps          uint64
}

// NewTransportSession opens a run from its original geometry and stocks. Pass
// no Steps in opening; supply each step with Step or StepWithPaymentSubdivisions.
// To resume without replay, use Checkpoint and ResumeTransportCheckpoint.
// To replay instead, retain the original opening and ordered payment schedules.
func NewTransportSession(opening TransportRequest) (*TransportSession, error) {
	if len(opening.Steps) != 0 {
		return nil, errors.New("transport session: supply opening inputs only, then call Step")
	}
	if err := validateTransportOpening(opening); err != nil {
		return nil, err
	}
	ledger, err := openTransportLedger(opening)
	if err != nil {
		return nil, err
	}
	return &TransportSession{
		ledger: ledger, nx: opening.NX, ny: opening.NY,
		cells: opening.NX * opening.NY * len(opening.LayerPa), wet: opening.VaporKG != nil,
	}, nil
}

// Step commits one 450- or 900-second segment under the same face and payment
// rules as SettleTransport. An invalid step, a failed payment, or an exact
// carry that cannot fit the budget leaves the committed inventory, carry and
// step count unchanged. Previously committed steps are not rolled back.
func (s *TransportSession) Step(step TransportStep) (TransportRounding, error) {
	return s.step(step, 1)
}

// StepWithPaymentSubdivisions commits one 450- or 900-second segment with 1, 2,
// 4, or 8 payments per 150 seconds. Passing 1 is identical to Step. Each face
// still rounds once for the whole segment, and its cumulative dry payments at
// each 150-second boundary are unchanged. Each finer payment debits its
// opening stocks before crediting any receipts. A later payment can use
// those receipts, so a subdivided schedule can settle a flow Step rejects.
//
// Finer payments can change the discrete vapor mixing result. The same exact
// carry and carry budget apply. A failure leaves the previous step committed,
// and a success counts as one step, not one per payment. Retain the chosen
// subdivision for each segment when replaying: ResumeTransportBatch only
// replays the ordinary Step schedule.
func (s *TransportSession) StepWithPaymentSubdivisions(step TransportStep, subdivisions int) (TransportRounding, error) {
	return s.step(step, subdivisions)
}

func (s *TransportSession) step(step TransportStep, subdivisions int) (TransportRounding, error) {
	if err := s.ready(); err != nil {
		return TransportRounding{}, err
	}
	if s.ledger.Checks() == math.MaxUint64 {
		return TransportRounding{}, errors.New("transport session: step count overflows uint64")
	}
	if err := validateTransportStep(step, s.nx, s.ny, s.cells); err != nil {
		return TransportRounding{}, err
	}
	rounded, err := s.ledger.StepWithSubdividedRoundingReport(
		float64(step.Seconds), step.X, step.Y, step.W, subdivisions, transportSessionCarryBits,
	)
	if err != nil {
		return TransportRounding{}, err
	}
	return TransportRounding{X: rounded[0], Y: rounded[1], W: rounded[2]}, nil
}

// Inventory returns independent copies of the current stocks and diagnostics.
// It does not retain an earlier inventory or the original input steps.
func (s *TransportSession) Inventory() (TransportInventory, error) {
	if err := s.ready(); err != nil {
		return TransportInventory{}, err
	}
	inventory := TransportInventory{
		DryKG: s.ledger.Stocks(), TotalDryKG: s.ledger.TotalKG(), Steps: s.ledger.Checks(),
	}
	if s.wet {
		inventory.VaporKG = make([]int64, s.cells)
		inventory.VaporRemainder = make([]float64, s.cells)
		s.ledger.Vapor(inventory.VaporKG, inventory.VaporRemainder)
		inventory.TotalVaporKG = transportTotalKG(inventory.VaporKG)
	}
	return inventory, nil
}

func (s *TransportSession) ready() error {
	if s == nil || s.ledger == nil {
		return errors.New("transport session: use NewTransportSession before settling")
	}
	return nil
}
