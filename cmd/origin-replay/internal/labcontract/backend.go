package contract

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
)

// Backend is the common port for the local runner, free pool, and official API.
// Each call handles one task attempt and returns its durable result envelope.
type Backend interface {
	Run(context.Context, Request) (Result, error)
}

type Role string

const (
	RoleAuthor    Role = "author"
	RoleWorker    Role = "worker"
	RoleReviewer  Role = "reviewer"
	RoleRederiver Role = "rederiver"
	RoleJudge     Role = "judge"
	RoleMachine   Role = "machine"
	RoleOwner     Role = "owner"
)

func (role Role) canCallModel() bool {
	switch role {
	case RoleAuthor, RoleWorker, RoleReviewer, RoleRederiver, RoleJudge:
		return true
	default:
		return false
	}
}

// Model is used for both requested and independently observed identities.
// The provider names the model namespace, even when a relay transports it.
type Model struct {
	Provider string `json:"provider"`
	ID       string `json:"id"`
}

func (model Model) validate() error {
	if !identifier.MatchString(model.Provider) || !modelID.MatchString(model.ID) {
		return errors.New("model requires a provider namespace and model ID")
	}
	return nil
}

type TaskKey struct {
	BatchID    string `json:"batch_id"`
	QuestionID Digest `json:"question_id"`
	Role       Role   `json:"role"`
	Model      Model  `json:"model"`
	Attempt    uint64 `json:"attempt"`
}

// DeriveTaskID binds one logical model attempt to its frozen question and role.
func DeriveTaskID(key TaskKey) (Digest, error) {
	if !identifier.MatchString(key.BatchID) || key.Attempt == 0 || !key.Role.canCallModel() {
		return "", errors.New("task key needs a batch, model role, and positive attempt")
	}
	if err := key.QuestionID.validate(); err != nil {
		return "", fmt.Errorf("question ID: %w", err)
	}
	if err := key.Model.validate(); err != nil {
		return "", err
	}
	body, err := json.Marshal(key)
	if err != nil {
		return "", err
	}
	return domainDigest("origin.lab00/task/v1", body), nil
}

type BackendKind string

const (
	BackendCodexExec   BackendKind = "codex-exec"
	BackendFreePool    BackendKind = "free-pool"
	BackendOfficialAPI BackendKind = "official-api"
)

type Mode string

const (
	ModeDryRun  Mode = "dry-run"
	ModeExecute Mode = "execute"
)

type CostClass string

const (
	CostFree         CostClass = "free"
	CostSubscription CostClass = "subscription"
	CostPaid         CostClass = "paid"
)

// PaidApproval references the externally verified plan and owner attestation.
type PaidApproval struct {
	Plan           ArtifactRef `json:"plan"`
	Attestation    ArtifactRef `json:"attestation"`
	USDLimitMicros uint64      `json:"usd_limit_micros"`
}

type Request struct {
	Version  string        `json:"version"`
	TaskID   Digest        `json:"task_id"`
	Key      TaskKey       `json:"key"`
	Backend  BackendKind   `json:"backend"`
	Mode     Mode          `json:"mode"`
	Cost     CostClass     `json:"cost"`
	Input    ArtifactRef   `json:"input"`
	Approval *PaidApproval `json:"approval,omitempty"`
}

func (r Request) Validate() error {
	if r.Version != BackendVersion {
		return errors.New("unknown backend request version")
	}
	id, err := DeriveTaskID(r.Key)
	if err != nil {
		return err
	}
	if id != r.TaskID {
		return errors.New("request task ID does not match task key")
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
		return fmt.Errorf("request input: %w", err)
	}
	if r.Mode == ModeExecute && r.Cost == CostPaid {
		if r.Approval == nil || r.Approval.USDLimitMicros == 0 {
			return errors.New("paid execution needs a bounded approval")
		}
		return validateArtifacts(r.Approval.Plan, r.Approval.Attestation)
	}
	if r.Approval != nil {
		return errors.New("approval belongs only to paid execution")
	}
	return nil
}

// Digest binds the entire validated request, including the input and route.
func (r Request) Digest() (Digest, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	body, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return domainDigest("origin.lab00/request/v1", body), nil
}

func DecodeRequest(body []byte) (Request, error) {
	r, err := canonicalDecode[Request](body)
	if err != nil {
		return Request{}, err
	}
	return r, r.Validate()
}

type ResultState string

const (
	ResultDryRun    ResultState = "dry-run"
	ResultCompleted ResultState = "completed"
	ResultBlocked   ResultState = "blocked"
)

type DispatchState string

const (
	DispatchNotEntered DispatchState = "not-entered"
	DispatchEntered    DispatchState = "entered"
	DispatchUnknown    DispatchState = "unknown"
)

type BlockReason string

const (
	BlockPolicy      BlockReason = "policy"
	BlockPermission  BlockReason = "permission"
	BlockTransport   BlockReason = "transport"
	BlockIdentity    BlockReason = "identity"
	BlockDecode      BlockReason = "decode"
	BlockTruncated   BlockReason = "truncated"
	BlockInputDrift  BlockReason = "input-drift"
	BlockInterrupted BlockReason = "interrupted"
)

// Usage preserves observed integer counts. A nil field means unreported.
type Usage struct {
	InputTokens  *uint64 `json:"input_tokens,omitempty"`
	OutputTokens *uint64 `json:"output_tokens,omitempty"`
	TotalTokens  *uint64 `json:"total_tokens,omitempty"`
}

// Capture references request and response bytes with authentication removed.
// A missing response can represent an interrupted or unacknowledged attempt.
type Capture struct {
	Request  ArtifactRef  `json:"request"`
	Response *ArtifactRef `json:"response,omitempty"`
}

type Result struct {
	Version          string        `json:"version"`
	RequestID        Digest        `json:"request_id"`
	TaskID           Digest        `json:"task_id"`
	State            ResultState   `json:"state"`
	Dispatch         DispatchState `json:"dispatch"`
	Block            BlockReason   `json:"block,omitempty"`
	Output           *ArtifactRef  `json:"output,omitempty"`
	ActualModel      *Model        `json:"actual_model,omitempty"`
	Usage            *Usage        `json:"usage,omitempty"`
	ChargedUSDMicros *uint64       `json:"charged_usd_micros,omitempty"`
	Capture          *Capture      `json:"capture,omitempty"`
}

func (r Result) Validate(request Request) error {
	requestID, err := request.Digest()
	if err != nil {
		return err
	}
	if r.Version != BackendVersion || r.RequestID != requestID || r.TaskID != request.TaskID {
		return errors.New("result does not bind the validated request")
	}
	if request.Mode == ModeDryRun {
		if r.State != ResultDryRun || r.Dispatch != DispatchNotEntered || r.Block != "" ||
			r.Output != nil || r.ActualModel != nil || r.Usage != nil || r.ChargedUSDMicros != nil || r.Capture != nil {
			return errors.New("dry-run result must contain only a plan acknowledgement")
		}
		return nil
	}
	if err := r.validateDispatch(); err != nil {
		return err
	}
	switch r.State {
	case ResultCompleted:
		if r.Block != "" || r.Dispatch != DispatchEntered || r.Output == nil || r.ActualModel == nil || r.Capture.Response == nil {
			return errors.New("completed result needs output, actual model, and captured response")
		}
		return r.Output.Validate()
	case ResultBlocked:
		if r.Output != nil {
			return errors.New("blocked result cannot claim a completed output")
		}
		switch r.Block {
		case BlockPolicy, BlockPermission, BlockTransport, BlockIdentity, BlockDecode, BlockTruncated, BlockInputDrift, BlockInterrupted:
			return nil
		default:
			return errors.New("blocked result needs a known reason")
		}
	default:
		return errors.New("execute result must be completed or blocked")
	}
}

func (r Result) validateDispatch() error {
	switch r.Dispatch {
	case DispatchEntered, DispatchUnknown:
		if r.Capture == nil {
			return errors.New("entered or uncertain dispatch needs the captured request")
		}
	case DispatchNotEntered:
	default:
		return errors.New("unknown dispatch state")
	}
	var response *ArtifactRef
	if r.Capture != nil {
		if err := r.Capture.Request.Validate(); err != nil {
			return err
		}
		response = r.Capture.Response
	}
	if response != nil {
		if r.Dispatch != DispatchEntered {
			return errors.New("captured response requires a known entered dispatch")
		}
		if err := response.Validate(); err != nil {
			return err
		}
	}
	if response == nil && (r.ActualModel != nil || r.Usage != nil) {
		return errors.New("actual model and usage require captured response evidence")
	}
	if r.Dispatch == DispatchNotEntered && r.ChargedUSDMicros != nil {
		return errors.New("not-entered dispatch cannot carry observed charge")
	}
	if r.ActualModel != nil {
		if err := r.ActualModel.validate(); err != nil {
			return err
		}
	}
	if r.Usage != nil && r.Usage.InputTokens == nil && r.Usage.OutputTokens == nil && r.Usage.TotalTokens == nil {
		return errors.New("empty usage must be omitted")
	}
	return nil
}

func DecodeResult(body []byte, request Request) (Result, error) {
	r, err := canonicalDecode[Result](body)
	if err != nil {
		return Result{}, err
	}
	return r, r.Validate(request)
}
