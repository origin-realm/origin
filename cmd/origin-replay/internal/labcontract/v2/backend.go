package v2

import (
	"context"
	"errors"
)

type Backend interface {
	Run(context.Context, Request) (Result, error)
}

type TaskKey struct {
	ExperimentID string `json:"experiment_id"`
	BatchID      string `json:"batch_id"`
	Role         Role   `json:"role"`
	PacketDigest Digest `json:"packet_digest"`
	Slot         string `json:"slot"`
}

func DeriveTaskID(key TaskKey) (Digest, error) {
	if !identifier.MatchString(key.ExperimentID) || !identifier.MatchString(key.BatchID) ||
		!identifier.MatchString(key.Slot) || !modelRole(key.Role) || !validDigest(key.PacketDigest) {
		return "", errors.New("task needs an experiment, batch, role, packet digest and slot")
	}
	return seal("origin.lab00/task/v2", key)
}

type Capabilities struct {
	Send       bool `json:"send"`
	Cancel     bool `json:"cancel"`
	Reconcile  bool `json:"reconcile"`
	Idempotent bool `json:"idempotent"`
}

type Request struct {
	Version       string        `json:"version"`
	TaskID        Digest        `json:"task_id"`
	Key           TaskKey       `json:"key"`
	QuestionID    Digest        `json:"question_id"`
	Model         Model         `json:"model"`
	Backend       BackendKind   `json:"backend"`
	Mode          Mode          `json:"mode"`
	Cost          CostClass     `json:"cost"`
	QuotaGroup    string        `json:"quota_group"`
	Input         ArtifactRef   `json:"input"`
	Capabilities  Capabilities  `json:"capabilities"`
	CapturePolicy CapturePolicy `json:"capture_policy"`
	Approval      *PaidApproval `json:"approval,omitempty"`
	Admission     *Admission    `json:"admission,omitempty"`
}

func (r Request) validateBinding() error {
	if r.Version != BackendVersion {
		return errors.New("unknown backend request version")
	}
	id, err := DeriveTaskID(r.Key)
	if err != nil {
		return err
	}
	if id != r.TaskID || !validDigest(r.QuestionID) || !validModel(r.Model) || !identifier.MatchString(r.QuotaGroup) {
		return errors.New("request must bind the task, a question, model and quota group")
	}
	switch r.Backend {
	case BackendCodexExec, BackendFreePool, BackendOfficialAPI:
	default:
		return errors.New("unknown backend")
	}
	if r.Mode != ModeDryRun && r.Mode != ModeExecute {
		return errors.New("unknown execution mode")
	}
	switch r.Cost {
	case CostFree, CostSubscription, CostPaid:
	default:
		return errors.New("unknown cost class")
	}
	if err := r.Input.Validate(); err != nil {
		return err
	}
	if r.Key.PacketDigest != r.Input.Digest {
		return errors.New("frozen task packet differs from request input")
	}
	if err := r.CapturePolicy.validate(); err != nil {
		return err
	}
	if r.Mode == ModeExecute && r.Cost == CostPaid {
		if r.Approval == nil || r.Approval.USDLimitMicros == 0 {
			return errors.New("paid execution needs a positive approved ceiling")
		}
		return errors.Join(r.Approval.Plan.Validate(), r.Approval.Attestation.Validate())
	}
	if r.Approval != nil {
		return errors.New("paid approval belongs only to paid execution")
	}
	return nil
}

func (r Request) Validate() error {
	if err := r.validateBinding(); err != nil {
		return err
	}
	if r.Mode == ModeDryRun {
		if r.Admission != nil {
			return errors.New("dry-run may not consume a lease or reservation")
		}
		return nil
	}
	if !r.Capabilities.Send || r.Admission == nil {
		return errors.New("execute requires enabled send capability and prior admission")
	}
	return r.Admission.validate(r)
}

// BindingDigest identifies the immutable task request across admitted sends.
func (r Request) BindingDigest() (Digest, error) {
	if err := r.validateBinding(); err != nil {
		return "", err
	}
	r.Admission = nil
	return seal("origin.lab00/binding/v2", r)
}

// Digest includes the actual send reservation and lease generation.
func (r Request) Digest() (Digest, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	return seal("origin.lab00/request/v2", r)
}

func DecodeRequest(data []byte) (Request, error) {
	r, err := canonical[Request](data)
	if err != nil {
		return Request{}, err
	}
	if err := r.Validate(); err != nil {
		return Request{}, err
	}
	return r, nil
}

type Disposition string

const (
	DispositionNotSent  Disposition = "not-sent"
	DispositionAccepted Disposition = "accepted"
	DispositionFailed   Disposition = "failed"
	DispositionUnknown  Disposition = "unknown"
)

type Settlement string

const (
	SettlementReleased Settlement = "released"
	SettlementSettled  Settlement = "settled"
	SettlementHeld     Settlement = "held"
)

type Result struct {
	Version           string       `json:"version"`
	RequestID         Digest       `json:"request_id"`
	TaskID            Digest       `json:"task_id"`
	SendID            Digest       `json:"send_id,omitempty"`
	ProviderRequestID string       `json:"provider_request_id,omitempty"`
	Disposition       Disposition  `json:"disposition"`
	Settlement        Settlement   `json:"settlement,omitempty"`
	Block             BlockReason  `json:"block,omitempty"`
	RetryAfterUTC     string       `json:"retry_after_utc,omitempty"`
	Output            *ArtifactRef `json:"output,omitempty"`
	ActualModel       *Model       `json:"actual_model,omitempty"`
	IdentityEvidence  *ArtifactRef `json:"identity_evidence,omitempty"`
	Usage             *Usage       `json:"usage,omitempty"`
	ChargedUSDMicros  *uint64      `json:"charged_usd_micros,omitempty"`
	Capture           *Capture     `json:"capture,omitempty"`
}

func (r Result) Validate(request Request) error {
	id, err := request.Digest()
	if err != nil {
		return err
	}
	if r.Version != BackendVersion || r.RequestID != id || r.TaskID != request.TaskID {
		return errors.New("result does not bind the admitted request")
	}
	if request.Mode == ModeDryRun {
		if r.Disposition != DispositionNotSent || r.SendID != "" || r.Settlement != "" ||
			r.Block != "" || r.RetryAfterUTC != "" || r.Capture != nil || r.providerObserved() {
			return errors.New("dry-run only acknowledges the unexecuted plan")
		}
		return nil
	}
	send, err := DeriveSendID(request.Admission.Reservation.Send)
	if err != nil || r.SendID != send {
		return errors.New("result does not bind the reserved send")
	}
	if r.Capture != nil {
		if err := r.Capture.validate(request); err != nil {
			return err
		}
	}
	if r.Disposition == DispositionNotSent {
		if !knownBlock(r.Block) || r.Settlement != SettlementReleased || r.RetryAfterUTC != "" || r.providerObserved() ||
			(r.Capture != nil && r.Capture.Response != nil) {
			return errors.New("not-sent result must release its reservation and omit response observations")
		}
		return nil
	}
	if r.Capture == nil || (r.Capture.Class != CaptureUnavailable && r.Capture.Request == nil) {
		return errors.New("attempted send needs truthful capture disposition and request evidence when available")
	}
	if err := r.validateObservations(); err != nil {
		return err
	}
	switch r.Disposition {
	case DispositionUnknown:
		if r.Settlement != SettlementHeld || r.Output != nil || !knownBlock(r.Block) {
			return errors.New("unknown send must hold its reservation and preserve the reason")
		}
	case DispositionFailed:
		if !settlementRetained(r.Settlement) || r.Output != nil || !knownBlock(r.Block) {
			return errors.New("failed send needs a reason and truthful settlement, without completed output")
		}
	case DispositionAccepted:
		if !settlementRetained(r.Settlement) || r.Block != "" || r.RetryAfterUTC != "" {
			return errors.New("accepted send needs a held or settled reservation")
		}
		if r.ProviderRequestID == "" && r.ActualModel == nil && r.Capture.Response == nil {
			return errors.New("accepted send requires an acknowledgement observation")
		}
		if r.Output != nil {
			if r.Capture.Response == nil || r.ActualModel == nil {
				return errors.New("completed output requires response evidence and actual identity")
			}
			return r.Output.Validate()
		}
	default:
		return errors.New("unknown send disposition")
	}
	return nil
}

func (r Result) providerObserved() bool {
	return r.ProviderRequestID != "" || r.Output != nil || r.ActualModel != nil || r.IdentityEvidence != nil ||
		r.Usage != nil || r.ChargedUSDMicros != nil
}

func (r Result) validateObservations() error {
	if r.ProviderRequestID != "" && !identityForm.MatchString(r.ProviderRequestID) {
		return errors.New("invalid provider request identifier")
	}
	if (r.ActualModel == nil) != (r.IdentityEvidence == nil) {
		return errors.New("actual model and its observation evidence belong together")
	}
	if r.ActualModel != nil {
		if !validModel(*r.ActualModel) {
			return errors.New("invalid observed model")
		}
		if err := r.IdentityEvidence.Validate(); err != nil {
			return err
		}
	}
	if r.Usage != nil && r.Usage.InputTokens == nil && r.Usage.OutputTokens == nil && r.Usage.TotalTokens == nil {
		return errors.New("unreported usage must stay absent")
	}
	if r.RetryAfterUTC != "" && !validUTC(r.RetryAfterUTC) {
		return errors.New("retry-after requires canonical UTC")
	}
	return nil
}

func settlementRetained(s Settlement) bool { return s == SettlementHeld || s == SettlementSettled }

func knownBlock(block BlockReason) bool {
	switch block {
	case BlockPolicy, BlockPermission, BlockTransport, BlockIdentity, BlockDecode, BlockTruncated, BlockInputDrift, BlockInterrupted:
		return true
	default:
		return false
	}
}

func DecodeResult(data []byte, request Request) (Result, error) {
	r, err := canonical[Result](data)
	if err != nil {
		return Result{}, err
	}
	if err := r.Validate(request); err != nil {
		return Result{}, err
	}
	return r, nil
}
