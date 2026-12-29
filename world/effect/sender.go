package effect

import (
	"context"
	"errors"
	"fmt"
	"sync"

	bridge "github.com/origin-realm/origin/bridge/v1"
)

type State string

const (
	Prepared    State = "prepared"
	HeldUnknown State = "unknown"
	Observed    State = "observed"
)

type Report struct {
	EffectID bridge.Digest
	State    State
	Decision Decision
	Receipt  *Receipt
}

type submission struct {
	binding Binding
	started bool
	receipt *Receipt
}

func (s submission) report(id bridge.Digest) Report {
	if s.receipt != nil {
		receipt := *s.receipt
		return Report{EffectID: id, State: Observed, Decision: receipt.Decision, Receipt: &receipt}
	}
	if s.started {
		return Report{EffectID: id, State: HeldUnknown, Decision: Unknown}
	}
	return Report{EffectID: id, State: Prepared, Decision: Unknown}
}

// Sender owns an outbox and issues at most one local call for each prepared
// operation. Everything after the started record, including a lost reply,
// requires receiver evidence to claim any externally observable outcome.
type Sender struct {
	log   *ownedLog
	view  *senderView
	byKey map[string]bridge.Digest
}

// The lock and map belong to the same shared view even if a caller copies a
// Sender value. Its lock is not held across a journal append.
type senderView struct {
	mu   sync.RWMutex
	byID map[bridge.Digest]submission
}

// CreateSender starts a new outbox at a previously unused path.
func CreateSender(path string) (*Sender, error) {
	return openSender(path, true)
}

// OpenSender recovers a prior outbox without initializing it.
func OpenSender(path string) (*Sender, error) {
	return openSender(path, false)
}

func openSender(path string, create bool) (*Sender, error) {
	s := &Sender{
		view:  &senderView{byID: make(map[bridge.Digest]submission)},
		byKey: make(map[string]bridge.Digest),
	}
	log, err := openLog(path, "sender", create, s.replay)
	if err != nil {
		return nil, err
	}
	s.log = log
	return s, nil
}

func (s *Sender) Close() error { return s.log.close() }

func (s *Sender) replay(e logEntry) error {
	current, found := s.view.byID[e.ID]
	switch e.Kind {
	case "prepared":
		if _, keyExists := s.byKey[e.Binding.OperationKey]; found || keyExists || e.Receipt != nil {
			return errors.New("duplicate or invalid preparation")
		}
		s.view.byID[e.ID] = submission{binding: e.Binding}
		s.byKey[e.Binding.OperationKey] = e.ID
	case "started":
		if !found || current.binding != e.Binding || current.started || e.Receipt != nil {
			return errors.New("invalid started transition")
		}
		current.started = true
		s.view.byID[e.ID] = current
	case "observed":
		if !found || current.binding != e.Binding || !current.started || current.receipt != nil ||
			e.Receipt == nil || !e.Receipt.matches(e.Binding, e.ID) {
			return errors.New("invalid observed transition")
		}
		current.receipt = e.Receipt
		s.view.byID[e.ID] = current
	default:
		return errors.New("unrecognized sender transition")
	}
	return nil
}

func (s *Sender) Prepare(ctx context.Context, binding Binding) (Report, error) {
	id, err := binding.ID()
	if err != nil {
		return Report{}, err
	}
	s.log.mu.Lock()
	defer s.log.mu.Unlock()
	if err := s.log.ready(ctx); err != nil {
		return Report{EffectID: id, State: HeldUnknown, Decision: Unknown}, err
	}
	if current, found := s.view.byID[id]; found {
		if current.binding != binding {
			return Report{}, ErrBinding
		}
		return current.report(id), nil
	}
	if _, found := s.byKey[binding.OperationKey]; found {
		return Report{}, ErrBinding
	}
	if err := checkBindingRecordSizes(binding, id); err != nil {
		return Report{}, err
	}
	if err := s.log.append(logEntry{Kind: "prepared", ID: id, Binding: binding}); err != nil {
		return Report{EffectID: id, State: HeldUnknown, Decision: Unknown}, err
	}
	current := submission{binding: binding}
	s.publish(id, current)
	s.byKey[binding.OperationKey] = id
	return current.report(id), nil
}

// Status reads the last committed submission without waiting for an
// in-progress append. An ambiguous append makes subsequent status reads fail
// until the journal is closed and recovered.
func (s *Sender) Status(ctx context.Context, id bridge.Digest) (Report, error) {
	s.view.mu.RLock()
	current, err := s.find(ctx, id)
	s.view.mu.RUnlock()
	if err != nil {
		return Report{EffectID: id, State: HeldUnknown, Decision: Unknown}, err
	}
	return current.report(id), nil
}

// Dispatch durably starts only a prepared operation. A repeated call returns
// existing state without invoking the port. The port must be the configured
// receiver for the scope in the binding.
func (s *Sender) Dispatch(ctx context.Context, id bridge.Digest, send Port) (Report, error) {
	if send == nil {
		return Report{}, errors.New("effect: dispatch port is required")
	}
	started, sendNow, err := s.start(ctx, id)
	if err != nil {
		return Report{EffectID: id, State: HeldUnknown, Decision: Unknown}, err
	}
	report := started.report(id)
	if !sendNow {
		return report, nil
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	resolution, err := send(ctx, started.binding)
	if err != nil {
		return report, errors.Join(ErrUnknown, err)
	}
	return s.observe(context.WithoutCancel(ctx), id, started, resolution)
}

// Recover can consult the configured receiver and remember its decision.
// A nil read port (or a lookup without a matching receipt) leaves a started
// attempt held. It never invokes the mutating dispatch port.
func (s *Sender) Recover(ctx context.Context, id bridge.Digest, lookup Port) (Report, error) {
	current, err := s.lookup(ctx, id)
	if err != nil {
		return Report{EffectID: id, State: HeldUnknown, Decision: Unknown}, err
	}
	report := current.report(id)
	if report.State != HeldUnknown || lookup == nil {
		return report, nil
	}
	resolution, err := lookup(ctx, current.binding)
	if err != nil {
		return report, errors.Join(ErrUnknown, err)
	}
	return s.observe(context.WithoutCancel(ctx), id, current, resolution)
}

func (s *Sender) lookup(ctx context.Context, id bridge.Digest) (submission, error) {
	s.log.mu.Lock()
	defer s.log.mu.Unlock()
	return s.find(ctx, id)
}

// find requires either log.mu (writers and recovery) or view.mu (status).
func (s *Sender) find(ctx context.Context, id bridge.Digest) (submission, error) {
	if err := s.log.ready(ctx); err != nil {
		return submission{}, err
	}
	current, found := s.view.byID[id]
	if !found {
		return submission{}, fmt.Errorf("%w: effect is not prepared", ErrBinding)
	}
	return current, nil
}

// publish requires log.mu and a successfully committed record. A submission
// is replaced, never mutated in place; its receipt is copied into reports.
func (s *Sender) publish(id bridge.Digest, current submission) {
	s.view.mu.Lock()
	s.view.byID[id] = current
	s.view.mu.Unlock()
}

func (s *Sender) start(ctx context.Context, id bridge.Digest) (submission, bool, error) {
	s.log.mu.Lock()
	defer s.log.mu.Unlock()
	current, err := s.find(ctx, id)
	if err != nil || current.started {
		return current, false, err
	}
	// Recheck on start so older prepared records also fail before
	// committing a start or entering the receiver.
	if err := checkBindingRecordSizes(current.binding, id); err != nil {
		return current, false, err
	}
	if err := s.log.append(logEntry{Kind: "started", ID: id, Binding: current.binding}); err != nil {
		return current, false, err
	}
	current.started = true
	s.publish(id, current)
	return current, true, nil
}

func (s *Sender) observe(ctx context.Context, id bridge.Digest, started submission, result Resolution) (Report, error) {
	held := Report{EffectID: id, State: HeldUnknown, Decision: Unknown}
	if result.Receipt == nil && (result.Decision == Unknown || result.Decision == Conflict) {
		held.Decision = result.Decision
		return held, nil
	}
	if result.Receipt == nil || result.Decision != result.Receipt.Decision ||
		!result.Receipt.matches(started.binding, id) {
		return held, ErrBinding
	}
	receipt := *result.Receipt
	s.log.mu.Lock()
	defer s.log.mu.Unlock()
	current, err := s.find(ctx, id)
	if err != nil {
		return held, err
	}
	if current.receipt != nil {
		if *current.receipt != receipt {
			return held, ErrBinding
		}
		return current.report(id), nil
	}
	if err := s.log.append(logEntry{Kind: "observed", ID: id, Binding: current.binding, Receipt: &receipt}); err != nil {
		return held, err
	}
	current.receipt = &receipt
	s.publish(id, current)
	return current.report(id), nil
}
