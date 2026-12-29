// Package effect records outbound attempts and resolves them using evidence
// supplied by the receiver that owns the effect.
//
// One sender and one receiver each retain their own journal across writer
// epochs. Use the same stable operation key and original attempt on recovery.
// The authority that selects a port is responsible for authenticating the
// receiver for the binding's scope and pinning its identity before dispatch.
// A matched receipt does not authenticate its transport.
package effect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"unicode/utf8"

	bridge "github.com/origin-realm/origin/bridge/v1"
)

var (
	ErrOwned   = errors.New("effect: journal is owned")
	ErrClosed  = errors.New("effect: journal is closed")
	ErrUnknown = errors.New("effect: outcome is unknown")
	ErrBinding = errors.New("effect: binding does not match")
)

// Binding names one logical operation and one original attempt. A receiver's
// operation keys must be stable across caller restarts and writer epochs.
type Binding struct {
	Scope         string        `json:"scope"`
	Run           string        `json:"run"`
	Attempt       string        `json:"attempt"`
	OperationKey  string        `json:"operation_key"`
	RequestDigest bridge.Digest `json:"request_digest"`
	ReceiverID    bridge.Digest `json:"receiver_id"`
}

func (b Binding) ID() (bridge.Digest, error) {
	if b.OperationKey == "" || !utf8.ValidString(b.OperationKey) {
		return "", fmt.Errorf("%w: invalid operation key", ErrBinding)
	}
	if err := b.ReceiverID.Validate(); err != nil {
		return "", fmt.Errorf("%w: invalid receiver identity", ErrBinding)
	}
	id, err := bridge.EffectID(b.Scope, b.Run, b.Attempt, string(b.RequestDigest))
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrBinding, err)
	}
	return id, nil
}

type Decision string

const (
	Commit   Decision = "commit"
	Void     Decision = "void"
	Conflict Decision = "conflict"
	Unknown  Decision = "unknown"
)

// Receipt binds a final receiver decision to the complete original request.
// A conflict or unknown answer carries no receipt.
type Receipt struct {
	Binding  Binding       `json:"binding"`
	EffectID bridge.Digest `json:"effect_id"`
	Decision Decision      `json:"decision"`
}

// Digest commits to the Go JSON encoding of this fixed receipt schema under
// the origin.effect.receipt/2 domain, for private run-controller evidence.
func (r Receipt) Digest() bridge.Digest {
	raw, _ := json.Marshal(r)
	return bridge.DomainDigest("origin.effect.receipt/2\n", raw)
}

type Resolution struct {
	Decision Decision
	Receipt  *Receipt
}

// Port is an authority-configured transport for one receiver. Dispatch uses a
// mutating port once. Recover uses a separately configured read-only port.
type Port func(context.Context, Binding) (Resolution, error)

// Receiver is a local receipt-backed receiver: the committed log record is
// itself the effect. An adapter for a separate side effect must perform its
// own transaction that binds the effect and the receiver receipt.
type Receiver struct {
	log     *ownedLog
	byKey   map[string]Receipt
	seenIDs map[bridge.Digest]struct{}
}

// CreateReceiver starts a new receiver journal at a previously unused path.
func CreateReceiver(path string) (*Receiver, error) {
	return openReceiver(path, true)
}

// OpenReceiver recovers a prior receiver journal without initializing it.
func OpenReceiver(path string) (*Receiver, error) {
	return openReceiver(path, false)
}

func openReceiver(path string, create bool) (*Receiver, error) {
	r := &Receiver{byKey: make(map[string]Receipt), seenIDs: make(map[bridge.Digest]struct{})}
	log, err := openLog(path, "receiver", create, r.replay)
	if err != nil {
		return nil, err
	}
	r.log = log
	return r, nil
}

func (r *Receiver) Close() error { return r.log.close() }

// Identity returns the stable identity created with this receiver journal.
func (r *Receiver) Identity() bridge.Digest { return r.log.receiverID }

func (r *Receiver) replay(entry logEntry) error {
	if entry.Kind != "decision" || entry.Receipt == nil {
		return errors.New("expected a receiver decision")
	}
	if r.priorDecision(entry.Binding, entry.ID).Decision != Unknown || !entry.Receipt.matches(entry.Binding, entry.ID) {
		return errors.New("invalid or duplicate receiver decision")
	}
	r.retain(*entry.Receipt)
	return nil
}

func (r Receipt) matches(binding Binding, id bridge.Digest) bool {
	return r.Binding == binding && r.EffectID == id && (r.Decision == Commit || r.Decision == Void)
}

func (r Receipt) resolution() Resolution {
	return Resolution{Decision: r.Decision, Receipt: &r}
}

// Decide atomically commits or voids a key. A repeat of the same decision
// reuses the receipt. Another binding or final decision conflicts.
func (r *Receiver) Decide(ctx context.Context, binding Binding, decision Decision) (Resolution, error) {
	id, err := binding.ID()
	if err != nil {
		return unresolved(), err
	}
	if decision != Commit && decision != Void {
		return unresolved(), errors.New("effect: decision must be commit or void")
	}
	r.log.mu.Lock()
	defer r.log.mu.Unlock()
	if err := r.log.ready(ctx); err != nil {
		return unresolved(), err
	}
	if binding.ReceiverID != r.Identity() {
		return Resolution{Decision: Conflict}, nil
	}
	if previous := r.priorDecision(binding, id); previous.Decision != Unknown {
		if previous.Decision != decision {
			return Resolution{Decision: Conflict}, nil
		}
		return previous, nil
	}
	if err := checkBindingRecordSizes(binding, id); err != nil {
		return unresolved(), err
	}
	receipt := Receipt{Binding: binding, EffectID: id, Decision: decision}
	if err := r.log.append(logEntry{Kind: "decision", Binding: binding, ID: id, Receipt: &receipt}); err != nil {
		return unresolved(), err
	}
	r.retain(receipt)
	return receipt.resolution(), nil
}

// Lookup is read-only. An absent decision cannot establish that another
// process or receiver never saw the request.
func (r *Receiver) Lookup(ctx context.Context, binding Binding) (Resolution, error) {
	id, err := binding.ID()
	if err != nil {
		return unresolved(), err
	}
	r.log.mu.Lock()
	defer r.log.mu.Unlock()
	if err := r.log.ready(ctx); err != nil {
		return unresolved(), err
	}
	if binding.ReceiverID != r.Identity() {
		return Resolution{Decision: Conflict}, nil
	}
	return r.priorDecision(binding, id), nil
}

func (r *Receiver) priorDecision(binding Binding, id bridge.Digest) Resolution {
	if previous, exists := r.byKey[binding.OperationKey]; exists {
		if previous.Binding != binding {
			return Resolution{Decision: Conflict}
		}
		return previous.resolution()
	}
	if _, exists := r.seenIDs[id]; exists {
		return Resolution{Decision: Conflict}
	}
	return unresolved()
}

func (r *Receiver) retain(receipt Receipt) {
	r.byKey[receipt.Binding.OperationKey] = receipt
	r.seenIDs[receipt.EffectID] = struct{}{}
}

func unresolved() Resolution { return Resolution{Decision: Unknown} }
