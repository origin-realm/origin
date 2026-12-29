package v2

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"

	v1 "github.com/origin-realm/origin/cmd/origin-replay/internal/labcontract"
)

type Position = v1.Position
type Actor = v1.Actor
type RecordKind = v1.RecordKind
type Question = v1.Question
type Review = v1.Review
type Rederive = v1.Rederive
type Check = v1.Check
type Verdict = v1.Verdict
type Signature = v1.Signature
type Outcome = v1.Outcome
type CheckMethod = v1.CheckMethod
type CheckStatus = v1.CheckStatus
type Authority = v1.Authority
type SignatureDecision = v1.SignatureDecision

const (
	KindQuestion            = v1.KindQuestion
	KindAttempt             = v1.KindAttempt
	KindReview              = v1.KindReview
	KindRederive            = v1.KindRederive
	KindCheck               = v1.KindCheck
	KindVerdict             = v1.KindVerdict
	KindSignature           = v1.KindSignature
	CheckQuote              = v1.CheckQuote
	CheckPath               = v1.CheckPath
	CheckArithmetic         = v1.CheckArithmetic
	CheckDate               = v1.CheckDate
	CheckTest               = v1.CheckTest
	CheckLean               = v1.CheckLean
	CheckBodyPatternAbsence = v1.CheckBodyPatternAbsence
	CheckPassed             = v1.CheckPassed
	CheckFailed             = v1.CheckFailed
	CheckBlocked            = v1.CheckBlocked
	OutcomeAgree            = v1.OutcomeAgree
	OutcomePartial          = v1.OutcomePartial
	OutcomeConflict         = v1.OutcomeConflict
	OutcomeSourceMissing    = v1.OutcomeSourceMissing
	OutcomeUnresolved       = v1.OutcomeUnresolved
	AuthorityMachine        = v1.AuthorityMachine
	AuthorityCrossModel     = v1.AuthorityCrossModel
	AuthorityOwner          = v1.AuthorityOwner
	SignatureAccept         = v1.SignatureAccept
	SignatureDecline        = v1.SignatureDecline
)

// Attempt retains one admitted send's receipt, or one unexecuted dry-run plan.
type Attempt struct {
	Request        Request         `json:"request"`
	Result         Result          `json:"result"`
	Reconciliation *Reconciliation `json:"reconciliation,omitempty"`
}

// Reconciliation appends evidence about a retained send without editing its receipt.
type Reconciliation struct {
	PriorReceiptID Digest      `json:"prior_receipt_id"`
	Evidence       ArtifactRef `json:"evidence"`
}

type Meta struct {
	ExperimentID string   `json:"experiment_id"`
	Position     Position `json:"position"`
	Actor        Actor    `json:"actor"`
	AtUTC        string   `json:"at_utc"`
}

// Payload is one of Question, Attempt, Review, Rederive, Check, Verdict or Signature.
type Payload = any

type RecordBody struct {
	Version string          `json:"version"`
	Meta    Meta            `json:"meta"`
	Kind    RecordKind      `json:"kind"`
	Parents []Digest        `json:"parents"`
	Payload json.RawMessage `json:"payload"`
}

type Record struct {
	ID Digest `json:"id"`
	RecordBody
}

func NewRecord(meta Meta, parents []Digest, payload Payload) (Record, error) {
	kind, err := payloadKind(payload)
	if err != nil {
		return Record{}, err
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return Record{}, err
	}
	orderedParents := append([]Digest{}, parents...)
	slices.Sort(orderedParents)
	body := RecordBody{Version: LedgerVersion, Meta: meta, Kind: kind, Parents: orderedParents, Payload: data}
	id, err := seal("origin.lab00/record/v2", body)
	if err != nil {
		return Record{}, err
	}
	entry := Record{ID: id, RecordBody: body}
	if err := entry.Validate(); err != nil {
		return Record{}, err
	}
	return entry, nil
}

func DecodeRecord(wire []byte) (Record, error) {
	entry, err := canonical[Record](wire)
	if err != nil {
		return Record{}, err
	}
	if err := entry.Validate(); err != nil {
		return Record{}, err
	}
	return entry, nil
}

func (entry Record) Validate() error {
	_, err := entry.PayloadValue()
	return err
}

func (entry Record) CanonicalBytes() ([]byte, error) {
	if err := entry.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(entry)
}

func (entry Record) PayloadValue() (Payload, error) {
	if entry.Version != LedgerVersion {
		return nil, errors.New("unknown v2 ledger version")
	}
	meta := entry.Meta
	position := meta.Position
	if !identifier.MatchString(meta.ExperimentID) || !identifier.MatchString(position.BatchID) || !identifier.MatchString(position.ShardID) ||
		position.Sequence == 0 || !identifier.MatchString(meta.Actor.Seat) || !validUTC(meta.AtUTC) {
		return nil, errors.New("record requires experiment, batch, shard, sequence, actor and UTC time")
	}
	if (position.Sequence == 1 && position.Previous != "") || (position.Sequence > 1 && !validDigest(position.Previous)) {
		return nil, errors.New("record has an invalid shard predecessor")
	}
	if entry.Parents == nil {
		return nil, errors.New("causal parents must be an explicit array")
	}
	for i, parent := range entry.Parents {
		if !validDigest(parent) || (i != 0 && entry.Parents[i-1] >= parent) {
			return nil, errors.New("causal parents must be valid, unique and sorted")
		}
	}
	payload, err := decodePayload(entry.Kind, entry.Payload)
	if err != nil {
		return nil, err
	}
	needed, err := semanticLinks(meta, payload)
	if err != nil {
		return nil, err
	}
	for _, id := range needed {
		if _, present := slices.BinarySearch(entry.Parents, id); !present {
			return nil, errors.New("semantic reference is missing from causal parents")
		}
	}
	id, err := seal("origin.lab00/record/v2", entry.RecordBody)
	if err != nil {
		return nil, err
	}
	if id != entry.ID {
		return nil, errors.New("record does not bind its body")
	}
	return payload, nil
}

func (entry Record) Dependencies() ([]Digest, error) {
	if err := entry.Validate(); err != nil {
		return nil, err
	}
	deps := slices.Clone(entry.Parents)
	if previous := entry.Meta.Position.Previous; previous != "" {
		deps = append(deps, previous)
		slices.Sort(deps)
	}
	return slices.Compact(deps), nil
}

func semanticLinks(meta Meta, payload Payload) ([]Digest, error) {
	if attempt, ok := payload.(Attempt); ok {
		key := attempt.Request.Key
		if key.ExperimentID != meta.ExperimentID || key.BatchID != meta.Position.BatchID || key.Role != meta.Actor.Role {
			return nil, errors.New("attempt does not bind this experiment, batch and role")
		}
		if err := attempt.Result.Validate(attempt.Request); err != nil {
			return nil, err
		}
		refs := []Digest{attempt.Request.QuestionID}
		if a := attempt.Request.Admission; a != nil && a.Retry != nil {
			refs = append(refs, a.Retry.PriorReceiptID)
		}
		if rc := attempt.Reconciliation; rc != nil {
			if attempt.Request.Mode != ModeExecute || !validDigest(rc.PriorReceiptID) {
				return nil, errors.New("reconciliation must name a prior receipt for an admitted send")
			}
			if err := rc.Evidence.Validate(); err != nil {
				return nil, err
			}
			refs = append(refs, rc.PriorReceiptID)
		}
		return refs, nil
	}
	if question, ok := payload.(Question); ok && question.ExperimentID != meta.ExperimentID {
		return nil, errors.New("question belongs to another experiment")
	}
	// The six unchanged payloads retain v1's local shape rules. A synthetic
	// first position here isolates semantic dependencies from the shard link.
	v1Meta := v1.Meta{Position: meta.Position, Actor: meta.Actor, AtUTC: meta.AtUTC}
	v1Meta.Position.Sequence, v1Meta.Position.Previous = 1, ""
	shape, err := v1.NewRecord(v1Meta, payload.(v1.Payload))
	if err != nil {
		return nil, err
	}
	return shape.Dependencies()
}

func payloadKind(payload Payload) (RecordKind, error) {
	v := reflect.ValueOf(payload)
	if payload == nil || (v.Kind() == reflect.Pointer && v.IsNil()) {
		return "", errors.New("record payload is required")
	}
	switch payload.(type) {
	case Question, *Question:
		return KindQuestion, nil
	case Attempt, *Attempt:
		return KindAttempt, nil
	case Review, *Review:
		return KindReview, nil
	case Rederive, *Rederive:
		return KindRederive, nil
	case Check, *Check:
		return KindCheck, nil
	case Verdict, *Verdict:
		return KindVerdict, nil
	case Signature, *Signature:
		return KindSignature, nil
	default:
		return "", errors.New("unknown ledger payload")
	}
}

func decodePayload(kind RecordKind, wire []byte) (Payload, error) {
	switch kind {
	case KindQuestion:
		return canonical[Question](wire)
	case KindAttempt:
		return canonical[Attempt](wire)
	case KindReview:
		return canonical[Review](wire)
	case KindRederive:
		return canonical[Rederive](wire)
	case KindCheck:
		return canonical[Check](wire)
	case KindVerdict:
		return canonical[Verdict](wire)
	case KindSignature:
		return canonical[Signature](wire)
	default:
		return nil, errors.New("unknown record kind")
	}
}
