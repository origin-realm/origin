package v2

import "errors"

type SendKey struct {
	TaskID  Digest `json:"task_id"`
	Ordinal uint64 `json:"ordinal"`
}

func DeriveSendID(send SendKey) (Digest, error) {
	if !validDigest(send.TaskID) || send.Ordinal == 0 {
		return "", errors.New("send needs a task ID and positive ordinal")
	}
	return seal("origin.lab00/send/v2", send)
}

type Lease struct {
	ID         Digest `json:"id"`
	Owner      string `json:"owner"`
	Generation uint64 `json:"generation"`
	ExpiresUTC string `json:"expires_utc"`
}

type Budget struct {
	Requests          uint64 `json:"requests"`
	InputTokens       uint64 `json:"input_tokens"`
	OutputTokens      uint64 `json:"output_tokens"`
	CaptureBytes      uint64 `json:"capture_bytes"`
	USDMicros         uint64 `json:"usd_micros"`
	SubscriptionUnits uint64 `json:"subscription_units"`
}

type Limit struct {
	InFlight          uint64 `json:"in_flight"`
	RequestsPerMinute uint64 `json:"requests_per_minute"`
	TokensPerMinute   uint64 `json:"tokens_per_minute"`
}

type PolicyLimits struct {
	Global     Limit `json:"global"`
	Backend    Limit `json:"backend"`
	QuotaGroup Limit `json:"quota_group"`
	Model      Limit `json:"model"`
}

type Reservation struct {
	ID       Digest       `json:"id"`
	Send     SendKey      `json:"send"`
	Policy   ArtifactRef  `json:"policy"`
	Limits   PolicyLimits `json:"limits"`
	Reserved Budget       `json:"reserved"`
}

type RetryBasis string

const (
	RetryNotExecuted     RetryBasis = "not-executed"
	RetryExplicitFailure RetryBasis = "explicit-retryable-failure"
)

// RetryProof binds the next send to the latest retained receipt for its prior send.
// The scheduler checks the referenced receipt and authenticates the evidence.
type RetryProof struct {
	PriorSendID      Digest      `json:"prior_send_id"`
	PriorReceiptID   Digest      `json:"prior_receipt_id"`
	PriorDisposition Disposition `json:"prior_disposition"`
	Basis            RetryBasis  `json:"basis"`
	Evidence         ArtifactRef `json:"evidence"`
}

type Admission struct {
	Lease       Lease       `json:"lease"`
	Reservation Reservation `json:"reservation"`
	Retry       *RetryProof `json:"retry,omitempty"`
}

func (a Admission) validate(request Request) error {
	if !validDigest(a.Lease.ID) || !identifier.MatchString(a.Lease.Owner) || a.Lease.Generation == 0 || !validUTC(a.Lease.ExpiresUTC) {
		return errors.New("execution requires a bound lease with a positive generation and expiry")
	}
	r := a.Reservation
	if !validDigest(r.ID) || r.Send.TaskID != request.TaskID || r.Send.Ordinal == 0 {
		return errors.New("reservation does not bind this task and send")
	}
	if err := r.Policy.Validate(); err != nil {
		return err
	}
	budget := r.Reserved
	tokens := budget.InputTokens + budget.OutputTokens
	if budget.Requests != 1 || tokens < budget.InputTokens || tokens == 0 {
		return errors.New("one send must reserve one request and a bounded token budget")
	}
	for _, limit := range []Limit{r.Limits.Global, r.Limits.Backend, r.Limits.QuotaGroup, r.Limits.Model} {
		if limit.InFlight == 0 || limit.RequestsPerMinute < budget.Requests || limit.TokensPerMinute < tokens {
			return errors.New("reservation exceeds a scope's declared admission limit")
		}
	}
	if request.CapturePolicy.Class != CaptureUnavailable && budget.CaptureBytes == 0 {
		return errors.New("available capture must reserve storage bytes before sending")
	}
	if request.Cost == CostPaid {
		if budget.USDMicros == 0 || budget.USDMicros > request.Approval.USDLimitMicros {
			return errors.New("paid reserve must fit the authenticated plan ceiling")
		}
	} else if budget.USDMicros != 0 {
		return errors.New("free and subscription sends reserve no incremental money")
	}
	if (request.Cost == CostSubscription) != (budget.SubscriptionUnits != 0) {
		return errors.New("subscription sends require a measured quota reservation")
	}
	return a.validateRetry(request.QuestionID)
}

func (a Admission) validateRetry(questionID Digest) error {
	send := a.Reservation.Send
	if send.Ordinal == 1 {
		if a.Retry != nil {
			return errors.New("first send cannot have retry evidence")
		}
		return nil
	}
	prior, err := DeriveSendID(SendKey{TaskID: send.TaskID, Ordinal: send.Ordinal - 1})
	proof := a.Retry
	if err != nil || proof == nil || proof.PriorSendID != prior || !validDigest(proof.PriorReceiptID) ||
		proof.PriorReceiptID == prior || proof.PriorReceiptID == questionID {
		return errors.New("retry must bind the previous send and its distinct retained receipt")
	}
	switch proof.PriorDisposition {
	case DispositionNotSent, DispositionUnknown:
		if proof.Basis != RetryNotExecuted {
			return errors.New("unsent or unknown prior send requires explicit non-execution evidence")
		}
	case DispositionFailed:
		if proof.Basis != RetryNotExecuted && proof.Basis != RetryExplicitFailure {
			return errors.New("failed prior send requires definite retry evidence")
		}
	default:
		return errors.New("prior disposition does not permit retry")
	}
	return proof.Evidence.Validate()
}
