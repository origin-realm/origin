package kernel

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/proto/spec"
)

// SubmissionChannel is the ordered phase's front door for resident
// submissions. It holds a bounded queue, answers every request
// exactly once, and records its refusals locally — the ledger hears only
// what the ordered phase adjudicates. Nothing a submitter claims is taken
// on the submitter's authority: schema, standing, and the generation
// baseline are all judged here or by the phase itself.
type SubmissionChannel struct {
	runtime  *Runtime
	lookup   func(string) (*spec.SubmissionEnvelope, bool)
	queued   []queuedSubmission
	next     uint64
	rejected []SubmissionRejection
}

type queuedSubmission struct {
	serial  uint64
	request *submissionRequest
}

// Bindings and queues are guarded by the runtime seal, so a new door on the
// same runtime cannot enqueue a request already waiting at another door.
type submissionRequest struct {
	id      string
	moment  spec.WorldMoment
	encoded []byte
	prayer  spec.Prayer
	queued  bool
	handed  bool
}

// SubmissionRejection is the channel's local record of a refused
// submission — diagnostics, never history.
type SubmissionRejection struct {
	Serial    uint64 `json:"serial"`
	RequestID string `json:"request_id"`
	Reason    string `json:"reason"`
}

// SubmissionAnswer is what the door says to one envelope.
type SubmissionAnswer struct {
	// Serial is the monotonic number the channel assigned this envelope.
	Serial uint64
	// State speaks the covenant's proposal vocabulary: pending while
	// queued, inscribed when the answering event stands.
	State string
	// PrayerID is the prayer the envelope carries; on a repeated request
	// it names the prayer the earlier submission carried.
	PrayerID spec.PrayerID
	// Decision is granted or denied once inscribed. Reason names the granting
	// law or carries the denial reason verbatim. Pending receipts omit both.
	Decision string `json:",omitempty"`
	Reason   string `json:",omitempty"`
}

// submissionQueueLimit is the channel's hard bound. It is not declared by
// any aion; a world whose door is flooded answers the flood with
// exhaustion, and the queue's size is the runtime's own business.
const submissionQueueLimit = 64

// ErrSubmissionQueueExhausted refuses a submission the full queue cannot
// hold.
var ErrSubmissionQueueExhausted = errors.New("kernel: the submission queue is full; the world hears no more this moment")

// NewSubmissionChannel mounts one door on one runtime.
func NewSubmissionChannel(runtime *Runtime) *SubmissionChannel {
	return &SubmissionChannel{runtime: runtime}
}

// NewSubmissionChannelWithSavedProposals mounts a door for a trusted host that
// already persists original proposals. Lookup reports the original envelope and
// whether its queue receipt was saved, or nil to use the journal's normal store.
// It runs under the runtime seal and must not call back into the runtime.
func NewSubmissionChannelWithSavedProposals(runtime *Runtime, lookup func(string) (*spec.SubmissionEnvelope, bool)) *SubmissionChannel {
	return &SubmissionChannel{runtime: runtime, lookup: lookup}
}

// Submit receives one envelope. A repeated request answers with its
// recorded state; a submission whose expected moment is not the world's
// next is refused — the world moved while the submitter was thinking; a
// malformed prayer is refused before anything is queued; a full queue
// answers with exhaustion. Every refusal is recorded locally, never on
// the ledger.
func (c *SubmissionChannel) Submit(envelope spec.SubmissionEnvelope) (SubmissionAnswer, error) {
	runtime := c.runtime
	runtime.seal.Lock()
	defer runtime.seal.Unlock()

	c.next++
	serial := c.next
	if envelope.Version != spec.SubmissionEnvelopeV1 {
		c.reject(serial, envelope.RequestID, "version")
		return SubmissionAnswer{}, fmt.Errorf("kernel: submission speaks envelope version %q", envelope.Version)
	}
	if envelope.RequestID == "" || !requestIdentitySafe(envelope.RequestID) {
		c.reject(serial, envelope.RequestID, "request-identity")
		return SubmissionAnswer{}, fmt.Errorf("kernel: submission request identity %q is not safe", envelope.RequestID)
	}

	request := runtime.submissionRequests[envelope.RequestID]
	var path string
	var saved []byte
	acknowledged := request != nil
	if request != nil {
		saved = request.encoded
	} else {
		var err error
		saved, acknowledged, path, err = c.savedEnvelope(envelope.RequestID)
		if err != nil {
			return SubmissionAnswer{}, err
		}
	}
	encoded, encodeErr := json.Marshal(envelope)
	if saved != nil {
		if encodeErr != nil || !bytes.Equal(saved, encoded) {
			c.reject(serial, envelope.RequestID, "request-conflict")
			return SubmissionAnswer{}, fmt.Errorf("kernel: submission request %q already used with different content", envelope.RequestID)
		}
		if request == nil {
			var err error
			request, err = c.decode(serial, envelope, encoded)
			if err != nil {
				return SubmissionAnswer{}, err
			}
		}
		if acknowledged {
			answer, err := c.recordedAnswer(serial, request)
			if err != nil || answer.State != "" {
				return answer, err
			}
		}
		if request.queued {
			return SubmissionAnswer{Serial: serial, State: "pending", PrayerID: request.prayer.IntentID}, nil
		}
	}

	moment, err := runtime.nextMomentLocked()
	if err != nil {
		return SubmissionAnswer{}, err
	}
	if envelope.ExpectedMoment != moment {
		c.reject(serial, envelope.RequestID, "out-of-moment")
		return SubmissionAnswer{}, fmt.Errorf("kernel: submission expects moment %d where %d is next",
			envelope.ExpectedMoment, moment)
	}
	if request != nil && request.handed {
		// The ordered phase owns the first delivery. A lost door reply in
		// this gap must not put a second copy into the same moment.
		return SubmissionAnswer{Serial: serial, State: "pending", PrayerID: request.prayer.IntentID}, nil
	}

	if request == nil {
		request, err = c.decode(serial, envelope, encoded)
		if err != nil {
			return SubmissionAnswer{}, err
		}
		if encodeErr != nil {
			return SubmissionAnswer{}, encodeErr
		}
	}
	if len(c.queued) >= submissionQueueLimit {
		c.reject(serial, envelope.RequestID, "exhausted")
		return SubmissionAnswer{}, ErrSubmissionQueueExhausted
	}

	if saved == nil {
		if err := saveSubmission(path, encoded); err != nil {
			return SubmissionAnswer{}, err
		}
	}
	if runtime.submissionRequests == nil {
		runtime.submissionRequests = make(map[string]*submissionRequest)
	}
	runtime.submissionRequests[request.id] = request
	request.queued = true
	c.queued = append(c.queued, queuedSubmission{serial: serial, request: request})
	return SubmissionAnswer{Serial: serial, State: "pending", PrayerID: request.prayer.IntentID}, nil
}

func (c *SubmissionChannel) savedEnvelope(requestID string) ([]byte, bool, string, error) {
	if c.lookup != nil {
		if proposal, acknowledged := c.lookup(requestID); proposal != nil {
			encoded, err := json.Marshal(proposal)
			return encoded, acknowledged, "", err
		}
	}
	path := c.runtime.submissionPath(requestID)
	encoded, err := readSubmission(path)
	return encoded, encoded != nil, path, err
}

func (c *SubmissionChannel) decode(serial uint64, envelope spec.SubmissionEnvelope, encoded []byte) (*submissionRequest, error) {
	var prayer spec.Prayer
	if err := spec.RefuseNonScalarJSON(envelope.Prayer); err != nil {
		c.reject(serial, envelope.RequestID, "malformed")
		return nil, fmt.Errorf("kernel: submission prayer cannot be read: %w", err)
	}
	if err := json.Unmarshal(envelope.Prayer, &prayer); err != nil {
		c.reject(serial, envelope.RequestID, "malformed")
		return nil, fmt.Errorf("kernel: submission prayer cannot be read: %w", err)
	}
	if err := prayer.Sanctify(); err != nil {
		c.reject(serial, envelope.RequestID, "malformed")
		return nil, fmt.Errorf("kernel: submission prayer is not lawful: %w", err)
	}
	return &submissionRequest{id: envelope.RequestID, moment: envelope.ExpectedMoment, encoded: encoded, prayer: prayer}, nil
}

func (c *SubmissionChannel) recordedAnswer(serial uint64, request *submissionRequest) (SubmissionAnswer, error) {
	prayer := request.prayer
	if prayer.RequestedAt != request.moment {
		return SubmissionAnswer{}, nil
	}
	k := c.runtime.kernel
	eventID := k.adjudicationEvent(prayer.IntentID)
	if eventID == "" {
		return SubmissionAnswer{}, nil
	}
	deed, found := k.stone.CarvedDeed(eventID)
	var echo struct {
		Prayer spec.Prayer `json:"prayer"`
		Law    string      `json:"law_id"`
		Reason string      `json:"reason"`
	}
	if !found || deed.Event.RunID != c.runtime.run || json.Unmarshal(deed.Event.Payload, &echo) != nil {
		return SubmissionAnswer{}, fmt.Errorf("kernel: submission prayer %q has no matching adjudication", prayer.IntentID)
	}
	original, originalErr := spec.CanonicalBytes(prayer)
	recorded, recordedErr := spec.CanonicalBytes(echo.Prayer)
	if originalErr != nil || recordedErr != nil || !bytes.Equal(original, recorded) {
		return SubmissionAnswer{}, fmt.Errorf("kernel: submission prayer %q was adjudicated with different content", prayer.IntentID)
	}
	reason := echo.Reason
	if deed.Event.Type == "granted" {
		reason = echo.Law
	}
	return SubmissionAnswer{Serial: serial, State: "inscribed", PrayerID: prayer.IntentID, Decision: deed.Event.Type, Reason: reason}, nil
}

// Drain answers the prayers queued for one moment, in the order they
// arrived, and hands each over exactly once — a delivered prayer leaves
// the queue, so a second drain finds it gone and the queue's capacity
// returns. A queued submission whose expected moment has passed is
// refused locally — the world moved — and never reaches the phase.
// Returned prayers are owned; caller mutation cannot change a retained retry.
func (c *SubmissionChannel) Drain(moment spec.WorldMoment) []spec.Prayer {
	c.runtime.seal.Lock()
	defer c.runtime.seal.Unlock()

	prayers := make([]spec.Prayer, 0, len(c.queued))
	for _, queued := range c.queued {
		queued.request.queued = false
		if queued.request.moment != moment {
			c.reject(queued.serial, queued.request.id, "out-of-moment")
			continue
		}
		queued.request.handed = true
		prayers = append(prayers, queued.request.prayer.Clone())
	}
	clear(c.queued)
	c.queued = c.queued[:0]
	return prayers
}

// Rejections answers the channel's local refusal record.
func (c *SubmissionChannel) Rejections() []SubmissionRejection {
	c.runtime.seal.Lock()
	defer c.runtime.seal.Unlock()
	return append([]SubmissionRejection(nil), c.rejected...)
}

func (c *SubmissionChannel) reject(serial uint64, requestID, reason string) {
	c.rejected = append(c.rejected, SubmissionRejection{
		Serial: serial, RequestID: requestID, Reason: reason,
	})
}
