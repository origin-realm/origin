// Package diagnostics provides bounded local observations without world authority.
// Its records are neither canonical world history nor Host acknowledgements.
package diagnostics

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	Version           uint16 = 1
	MaxSubscriptions         = 32
	MaxBufferCapacity        = 256
	MaxIdentityBytes         = 128
)

var (
	ErrDisabled           = errors.New("diagnostics disabled")
	ErrHubClosed          = errors.New("diagnostics hub shut down")
	ErrSubscriptionClosed = errors.New("diagnostics subscription closed")
	ErrSubscriptionLimit  = errors.New("diagnostics subscription limit reached")
	ErrSequenceExhausted  = errors.New("diagnostics local sequence exhausted")
)

type RunID string
type PhaseID string
type RequestID string
type SelfID string
type PrayerID string

// Identity carries aliases of existing operational identities, never new protocol fields.
type Identity struct {
	RunID           RunID     `json:"run_id,omitempty"`
	PhaseID         PhaseID   `json:"phase_id,omitempty"`
	RequestID       RequestID `json:"request_id,omitempty"`
	SelfID          SelfID    `json:"self_id,omitempty"`
	PrayerID        PrayerID  `json:"prayer_id,omitempty"`
	AttemptRevision uint64    `json:"attempt_revision,omitempty"`
}

type Kind uint8

const (
	OperationStarted Kind = iota + 1
	OperationFinished
	RunHeld
	RunResumed
	RunRevoked
	WorkerStarted
	WorkerStopped
	WorkerAccounting
)

type Operation uint8

const (
	OperationNone Operation = iota
	OperationPhase
	OperationCopy
	OperationSerialization
	OperationValidation
	OperationAppendSync
	OperationProvider
	OperationAdvisory
	OperationWorld
	OperationMemory
	OperationInspection
)

type Outcome uint8

const (
	OutcomeNone Outcome = iota
	OutcomeCompleted
	OutcomeFailed
	OutcomeCancelled
	OutcomeUnknown
	OutcomeRefused
	OutcomeLimit
)

// Event contains immutable scalar values only. Duration, Count and Bytes are
// observations; they do not establish effect disposition or committed state.
type Event struct {
	Kind      Kind          `json:"kind"`
	Operation Operation     `json:"operation"`
	Outcome   Outcome       `json:"outcome"`
	Identity  Identity      `json:"identity"`
	Duration  time.Duration `json:"duration_ns,omitempty"`
	Count     uint64        `json:"count,omitempty"`
	Bytes     uint64        `json:"bytes,omitempty"`
}

type Record struct {
	Version    uint16    `json:"version"`
	Sequence   uint64    `json:"sequence"`
	RecordedAt time.Time `json:"recorded_at"`
	Event      Event     `json:"event"`
}

type HubConfig struct {
	Version          uint16
	Enabled          bool
	MaxSubscriptions int
	BufferCapacity   int
}

type PublishResult struct {
	Sequence  uint64 `json:"sequence"`
	Delivered int    `json:"delivered"`
	Dropped   int    `json:"dropped"`
	Disabled  bool   `json:"disabled"`
}

type HubStatus struct {
	Version           uint16 `json:"version"`
	Disabled          bool   `json:"disabled"`
	Closed            bool   `json:"closed"`
	SequenceExhausted bool   `json:"sequence_exhausted"`
	Subscriptions     int    `json:"subscriptions"`
	MaxSubscriptions  int    `json:"max_subscriptions"`
	BufferCapacity    int    `json:"buffer_capacity"`
	Sequence          uint64 `json:"sequence"`
	Published         uint64 `json:"published"`
	Delivered         uint64 `json:"delivered"`
	Dropped           uint64 `json:"dropped"`
	CountersSaturated bool   `json:"counters_saturated"`
}

type SubscriptionStatus struct {
	Version           uint16 `json:"version"`
	Disabled          bool   `json:"disabled"`
	Closed            bool   `json:"closed"`
	Shutdown          bool   `json:"shutdown"`
	Capacity          int    `json:"capacity"`
	Buffered          int    `json:"buffered"`
	Delivered         uint64 `json:"delivered"`
	Dropped           uint64 `json:"dropped"`
	CountersSaturated bool   `json:"counters_saturated"`
}

// Hub invokes no consumer code. All sends are nonblocking, and every operation
// under mu is bounded by validated capacity. Concurrent close cannot race a send.
// Construct Hubs with NewHub; a Hub must not be copied after first use.
type Hub struct {
	mu                sync.Mutex
	config            HubConfig
	subscriptions     map[*Subscription]struct{}
	changed           chan struct{}
	closed            bool
	sequenceExhausted bool
	sequence          uint64
	published         uint64
	delivered         uint64
	dropped           uint64
	countersSaturated bool
}

// Subscription owns no producer capability. Call Close when no longer consuming.
// Its queue can still be drained after Close or Hub.Close. Do not copy it.
type Subscription struct {
	hub               *Hub
	records           chan Record
	closed            bool
	delivered         uint64
	dropped           uint64
	countersSaturated bool
}

func NewHub(config HubConfig) (*Hub, error) {
	if config.Version != Version {
		return nil, fmt.Errorf("diagnostics version %d is unsupported", config.Version)
	}
	if config.MaxSubscriptions < 1 || config.MaxSubscriptions > MaxSubscriptions || config.BufferCapacity < 1 || config.BufferCapacity > MaxBufferCapacity {
		return nil, errors.New("diagnostics capacities are outside fixed bounds")
	}
	return &Hub{config: config, subscriptions: make(map[*Subscription]struct{}), changed: make(chan struct{})}, nil
}

func (hub *Hub) Subscribe() (*Subscription, error) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.closed {
		return nil, ErrHubClosed
	}
	if len(hub.subscriptions) >= hub.config.MaxSubscriptions {
		return nil, ErrSubscriptionLimit
	}
	subscription := &Subscription{hub: hub, records: make(chan Record, hub.config.BufferCapacity)}
	hub.subscriptions[subscription] = struct{}{}
	return subscription, nil
}

func (hub *Hub) Publish(event Event) (PublishResult, error) {
	if err := validateEvent(event); err != nil {
		return PublishResult{}, err
	}
	// Clone small substrings so a queued identity cannot retain a large caller buffer.
	event.Identity = cloneIdentity(event.Identity)
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.closed {
		return PublishResult{}, ErrHubClosed
	}
	if hub.sequenceExhausted {
		return PublishResult{Disabled: true}, ErrSequenceExhausted
	}
	if !hub.config.Enabled {
		return PublishResult{Disabled: true}, nil
	}
	if hub.sequence == ^uint64(0) {
		hub.sequenceExhausted = true
		hub.config.Enabled = false
		hub.signalChange()
		return PublishResult{Disabled: true}, ErrSequenceExhausted
	}
	hub.sequence++
	saturatingIncrement(&hub.published, &hub.countersSaturated)
	record := Record{Version: Version, Sequence: hub.sequence, RecordedAt: time.Now(), Event: event}
	result := PublishResult{Sequence: record.Sequence}
	for subscription := range hub.subscriptions {
		select {
		case subscription.records <- record:
			result.Delivered++
			saturatingIncrement(&subscription.delivered, &subscription.countersSaturated)
			saturatingIncrement(&hub.delivered, &hub.countersSaturated)
		default:
			result.Dropped++
			saturatingIncrement(&subscription.dropped, &subscription.countersSaturated)
			saturatingIncrement(&hub.dropped, &hub.countersSaturated)
		}
	}
	return result, nil
}

func (hub *Hub) SetEnabled(enabled bool) error {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.closed {
		return ErrHubClosed
	}
	if enabled && hub.sequenceExhausted {
		return ErrSequenceExhausted
	}
	if hub.config.Enabled != enabled {
		hub.config.Enabled = enabled
		hub.signalChange()
	}
	return nil
}

func (hub *Hub) Status() HubStatus {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return HubStatus{Version: Version, Disabled: !hub.config.Enabled, Closed: hub.closed,
		SequenceExhausted: hub.sequenceExhausted, Subscriptions: len(hub.subscriptions),
		MaxSubscriptions: hub.config.MaxSubscriptions, BufferCapacity: hub.config.BufferCapacity,
		Sequence: hub.sequence, Published: hub.published, Delivered: hub.delivered,
		Dropped: hub.dropped, CountersSaturated: hub.countersSaturated}
}

func (hub *Hub) Close() {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if hub.closed {
		return
	}
	hub.closed = true
	for subscription := range hub.subscriptions {
		subscription.closed = true
		close(subscription.records)
		delete(hub.subscriptions, subscription)
	}
	hub.signalChange()
}

// Records returns a receive-only queue. Consumers that need immediate disable
// notification should use Receive; channel consumers inspect Status themselves.
func (subscription *Subscription) Records() <-chan Record { return subscription.records }

// Receive drains buffered records before reporting close or disable. Disabling
// wakes blocked Receive calls without destroying queued records. Context
// cancellation wins when already observed; simultaneous delivery may win a race.
func (subscription *Subscription) Receive(ctx context.Context) (Record, error) {
	if ctx == nil {
		return Record{}, errors.New("diagnostics receive requires a context")
	}
	for {
		if err := ctx.Err(); err != nil {
			return Record{}, err
		}
		hub := subscription.hub
		hub.mu.Lock()
		select {
		case record, ok := <-subscription.records:
			hub.mu.Unlock()
			if ok {
				return record, nil
			}
			return Record{}, subscription.closedError()
		default:
		}
		changed := hub.changed
		var err error
		switch {
		case hub.closed:
			err = ErrHubClosed
		case subscription.closed:
			err = ErrSubscriptionClosed
		case !hub.config.Enabled:
			err = ErrDisabled
		}
		hub.mu.Unlock()
		if err != nil {
			return Record{}, err
		}
		select {
		case record, ok := <-subscription.records:
			if !ok {
				return Record{}, subscription.closedError()
			}
			return record, nil
		case <-changed:
		case <-ctx.Done():
			return Record{}, ctx.Err()
		}
	}
}

func (subscription *Subscription) Status() SubscriptionStatus {
	hub := subscription.hub
	hub.mu.Lock()
	defer hub.mu.Unlock()
	return SubscriptionStatus{Version: Version, Disabled: !hub.config.Enabled,
		Closed: subscription.closed, Shutdown: hub.closed, Capacity: cap(subscription.records),
		Buffered: len(subscription.records), Delivered: subscription.delivered,
		Dropped: subscription.dropped, CountersSaturated: subscription.countersSaturated}
}

func (subscription *Subscription) Close() {
	hub := subscription.hub
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if subscription.closed {
		return
	}
	subscription.closed = true
	delete(hub.subscriptions, subscription)
	close(subscription.records)
}

func (subscription *Subscription) closedError() error {
	subscription.hub.mu.Lock()
	defer subscription.hub.mu.Unlock()
	if subscription.hub.closed {
		return ErrHubClosed
	}
	return ErrSubscriptionClosed
}

func (hub *Hub) signalChange() {
	close(hub.changed)
	hub.changed = make(chan struct{})
}

func validateEvent(event Event) error {
	if event.Kind < OperationStarted || event.Kind > WorkerAccounting || event.Operation > OperationInspection || event.Outcome > OutcomeLimit || event.Duration < 0 {
		return errors.New("invalid diagnostics event enums or duration")
	}
	identities := [...]string{string(event.Identity.RunID), string(event.Identity.PhaseID), string(event.Identity.RequestID), string(event.Identity.SelfID), string(event.Identity.PrayerID)}
	for _, identity := range identities {
		if len(identity) > MaxIdentityBytes || !utf8.ValidString(identity) {
			return errors.New("diagnostics identity exceeds byte bound or is not UTF-8")
		}
	}
	return nil
}

func cloneIdentity(identity Identity) Identity {
	identity.RunID = RunID(strings.Clone(string(identity.RunID)))
	identity.PhaseID = PhaseID(strings.Clone(string(identity.PhaseID)))
	identity.RequestID = RequestID(strings.Clone(string(identity.RequestID)))
	identity.SelfID = SelfID(strings.Clone(string(identity.SelfID)))
	identity.PrayerID = PrayerID(strings.Clone(string(identity.PrayerID)))
	return identity
}

func saturatingIncrement(value *uint64, saturated *bool) {
	if *value == ^uint64(0) {
		*saturated = true
		return
	}
	*value++
}
