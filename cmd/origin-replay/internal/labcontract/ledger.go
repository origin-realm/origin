package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"
)

type RecordKind string

const (
	KindQuestion  RecordKind = "question"
	KindAttempt   RecordKind = "attempt"
	KindReview    RecordKind = "review"
	KindRederive  RecordKind = "rederive"
	KindCheck     RecordKind = "check"
	KindVerdict   RecordKind = "verdict"
	KindSignature RecordKind = "signature"
)

// Position binds a record into the append order of one batch shard.
type Position struct {
	BatchID  string `json:"batch_id"`
	ShardID  string `json:"shard_id"`
	Sequence uint64 `json:"sequence"`
	Previous Digest `json:"previous,omitempty"`
}

type Actor struct {
	Seat string `json:"seat"`
	Role Role   `json:"role"`
}

type Meta struct {
	Position Position `json:"position"`
	Actor    Actor    `json:"actor"`
	AtUTC    string   `json:"at_utc"`
}

func (meta Meta) validate() error {
	position := meta.Position
	if !identifier.MatchString(position.BatchID) || !identifier.MatchString(position.ShardID) || position.Sequence == 0 {
		return errors.New("position needs a batch, shard, and positive sequence")
	}
	if position.Sequence == 1 {
		if position.Previous != "" {
			return errors.New("first shard record cannot have a previous ID")
		}
	} else if err := position.Previous.validate(); err != nil {
		return fmt.Errorf("previous ID: %w", err)
	}
	if !identifier.MatchString(meta.Actor.Seat) {
		return errors.New("actor needs a stable seat identifier")
	}
	at, err := time.Parse(time.RFC3339Nano, meta.AtUTC)
	if err != nil || at.UTC().Format(time.RFC3339Nano) != meta.AtUTC {
		return errors.New("record time requires canonical RFC3339Nano UTC")
	}
	return nil
}

type RecordBody struct {
	Version string          `json:"version"`
	Meta    Meta            `json:"meta"`
	Kind    RecordKind      `json:"kind"`
	Payload json.RawMessage `json:"payload"`
}

// Record carries its immutable content ID alongside its body.
type Record struct {
	ID Digest `json:"id"`
	RecordBody
}

// Payload is a closed set. The seven concrete values are Question, Attempt,
// Review, Rederive, Check, Verdict, and Signature.
type Payload interface {
	kind() RecordKind
	validate(Meta) error
	dependencies() []Digest
}

func NewRecord(meta Meta, payload Payload) (Record, error) {
	switch payload.(type) {
	case Question, *Question, Attempt, *Attempt, Review, *Review, Rederive, *Rederive,
		Check, *Check, Verdict, *Verdict, Signature, *Signature:
	default:
		return Record{}, errors.New("expected a concrete ledger payload")
	}
	value := reflect.ValueOf(payload)
	if value.Kind() == reflect.Pointer && value.IsNil() {
		return Record{}, errors.New("record payload is required")
	}
	if err := meta.validate(); err != nil {
		return Record{}, err
	}
	if err := payload.validate(meta); err != nil {
		return Record{}, err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Record{}, err
	}
	body := RecordBody{Version: LedgerVersion, Meta: meta, Kind: payload.kind(), Payload: raw}
	id, err := body.digest()
	if err != nil {
		return Record{}, err
	}
	return Record{ID: id, RecordBody: body}, nil
}

func (body RecordBody) digest() (Digest, error) {
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	return domainDigest("origin.lab00/record/v1", raw), nil
}

func DecodeRecord(wire []byte) (Record, error) {
	entry, err := canonicalDecode[Record](wire)
	if err != nil {
		return Record{}, err
	}
	return entry, entry.Validate()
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

// PayloadValue validates the record and returns the owned, typed payload.
func (entry Record) PayloadValue() (Payload, error) {
	if entry.Version != LedgerVersion {
		return nil, errors.New("unknown ledger record version")
	}
	if err := entry.Meta.validate(); err != nil {
		return nil, err
	}
	payload, err := decodePayload(entry.Kind, entry.Payload)
	if err != nil {
		return nil, err
	}
	if err := payload.validate(entry.Meta); err != nil {
		return nil, fmt.Errorf("%s payload: %w", entry.Kind, err)
	}
	id, err := entry.RecordBody.digest()
	if err != nil {
		return nil, err
	}
	if id != entry.ID {
		return nil, errors.New("record ID does not match its body")
	}
	return payload, nil
}

// Dependencies returns the sorted, unique direct predecessor and semantic
// record links. An artifact digest never appears in this result.
func (entry Record) Dependencies() ([]Digest, error) {
	payload, err := entry.PayloadValue()
	if err != nil {
		return nil, err
	}
	refs := payload.dependencies()
	if previous := entry.Meta.Position.Previous; previous != "" {
		refs = append(refs, previous)
	}
	slices.Sort(refs)
	return slices.Compact(refs), nil
}

func decodePayload(kind RecordKind, raw []byte) (Payload, error) {
	switch kind {
	case KindQuestion:
		return canonicalDecode[Question](raw)
	case KindAttempt:
		return canonicalDecode[Attempt](raw)
	case KindReview:
		return canonicalDecode[Review](raw)
	case KindRederive:
		return canonicalDecode[Rederive](raw)
	case KindCheck:
		return canonicalDecode[Check](raw)
	case KindVerdict:
		return canonicalDecode[Verdict](raw)
	case KindSignature:
		return canonicalDecode[Signature](raw)
	default:
		return nil, errors.New("unknown ledger record kind")
	}
}
