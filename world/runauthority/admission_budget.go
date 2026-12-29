package runauthority

import (
	"errors"
	"fmt"

	bridge "github.com/origin-realm/origin/bridge/v1"
)

// AdmissionBudget is opt-in for new births. Each principal has a separate
// pending-byte limit on its canonical requests across all unsettled moments.
// MaxRefusedPerPrincipal optionally limits retained keys refused before any
// work was admitted; zero leaves those refused keys uncapped.
type AdmissionBudget struct {
	MaxRequestBytes          uint32 `json:"max_request_bytes"`
	PerPrincipalPendingBytes uint64 `json:"per_principal_pending_bytes"`
	MaxRefusedPerPrincipal   uint32 `json:"max_refused_per_principal,omitempty"`
}

// ErrAdmissionBudget is the cause of a pre-admission conflict when the scoped
// budget has no capacity. No budget-denied request is recorded.
var ErrAdmissionBudget = errors.New("run authority: admission budget exhausted")

func (budget AdmissionBudget) validate() error {
	if budget.MaxRequestBytes == 0 || budget.MaxRequestBytes > maxControlRecord || budget.PerPrincipalPendingBytes == 0 {
		return fmt.Errorf("run authority: admission budget requires a positive pending limit and request limit no larger than %d bytes", maxControlRecord)
	}
	return nil
}

type admissionCharge struct {
	Principal string `json:"principal"`
	// Keep the exact canonical request through the enclosing JSON encoder's
	// string escaping. It binds the byte charge to the scoped receipt digest.
	Request string `json:"request"`
}

type admissionUsage struct {
	pending uint64
	refused uint32
}

func (state *controlState) initializeBudget(birth *runBirth) error {
	if birth.Budget == nil {
		return nil
	}
	if err := birth.Budget.validate(); err != nil {
		return err
	}
	value, err := bridge.UnmarshalRequest(birth.Request)
	request, ok := value.(bridge.OpenRunRequest)
	if err != nil || !ok || birth.Principal == "" {
		return errors.New("run authority: admission budget lacks an exact run birth")
	}
	state.budgetRun = openRunRef(request.WorldID, birth.Principal, request.Key)
	state.admissionUsage = make(map[string]admissionUsage)
	return nil
}

func (state *controlState) checkAdmissionBudget(principal string, size uint64, eligible bool) error {
	budget := state.birth.Budget
	usage := state.admissionUsage[principal]
	if size > uint64(budget.MaxRequestBytes) ||
		(eligible && size > budget.PerPrincipalPendingBytes-usage.pending) ||
		(!eligible && budget.MaxRefusedPerPrincipal != 0 && usage.refused == budget.MaxRefusedPerPrincipal) {
		return &bridge.Refusal{Code: bridge.CodeConflict, Cause: ErrAdmissionBudget}
	}
	return nil
}

func (state *controlState) prepareAdmissionCharge(principal string, input bridge.Admission, eligible bool) (*admissionCharge, error) {
	if state.birth.Budget == nil {
		return nil, nil
	}
	raw, err := bridge.MarshalRequest(input)
	if err != nil {
		return nil, err
	}
	if err := state.checkAdmissionBudget(principal, uint64(len(raw)), eligible); err != nil {
		return nil, err
	}
	return &admissionCharge{Principal: principal, Request: string(raw)}, nil
}

// verifyAdmissionCharge checks the admission's own canonical request and
// principal against the authority's recorded receipt before charging it.
func (state *controlState) verifyAdmissionCharge(item *storedAdmission, accepted admissionRecord) error {
	charge := item.Charge
	if state.birth.Budget == nil {
		if charge != nil {
			return errors.New("run authority: charge on a birth without an admission budget")
		}
		return nil
	}
	if charge == nil {
		return errors.New("run authority: budgeted admission lacks its source")
	}
	size := uint64(len(charge.Request))
	if err := state.checkAdmissionBudget(charge.Principal, size, item.Eligible); err != nil {
		return err
	}
	value, err := bridge.UnmarshalRequest([]byte(charge.Request))
	input, ok := value.(bridge.Admission)
	expectedStatus := bridge.AdmissionRefused
	if item.Eligible {
		expectedStatus = bridge.AdmissionAdmitted
	}
	receipt := accepted.Receipt
	if err != nil || !ok || input.Run != state.budgetRun || input.Target != bridge.NewCounter(item.Moment) ||
		receipt.Run != input.Run || receipt.Target != input.Target || receipt.ID != item.ID || receipt.Status != expectedStatus ||
		item.Eligible != (accepted.Prayer != nil) ||
		item.ID != admissionIdentity(input.Run, charge.Principal, input.Key) {
		return errors.New("run authority: admission charge does not match its scoped receipt")
	}
	raw, err := bridge.MarshalRequest(input)
	if err != nil || string(raw) != charge.Request {
		return errors.New("run authority: admission charge is not the canonical request")
	}
	digest, err := bridge.AdmissionDigest(charge.Principal, input)
	if err != nil || digest != receipt.RequestDigest {
		return errors.New("run authority: admission charge does not match the request digest")
	}
	return nil
}

func (state *controlState) addAdmissionCharge(item *storedAdmission) {
	charge := item.Charge
	if charge == nil {
		return
	}
	usage := state.admissionUsage[charge.Principal]
	if item.Eligible {
		usage.pending += uint64(len(charge.Request))
	} else {
		if state.birth.Budget.MaxRefusedPerPrincipal == 0 {
			return
		}
		usage.refused++
	}
	state.admissionUsage[charge.Principal] = usage
}

func (state *controlState) releaseAdmissionCharges(ids []string) {
	if state.birth.Budget == nil {
		return
	}
	// IDs come from the verified, unique eligible batch for one moment.
	// The reducer removes that batch on the same transition, exactly once.
	for _, id := range ids {
		charge := state.admissions[id].Charge
		usage := state.admissionUsage[charge.Principal]
		usage.pending -= uint64(len(charge.Request))
		if usage == (admissionUsage{}) {
			delete(state.admissionUsage, charge.Principal)
		} else {
			state.admissionUsage[charge.Principal] = usage
		}
	}
}
