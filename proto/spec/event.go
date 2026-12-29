package spec

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// IntentOrigin names the only five ways a change may enter the world.
type IntentOrigin string

const (
	OriginWorldLaw       IntentOrigin = "world-law"
	OriginWorldDriver    IntentOrigin = "world-driver"
	OriginResidentWill   IntentOrigin = "resident-will"
	OriginBoundary       IntentOrigin = "boundary"
	OriginAdministrative IntentOrigin = "administrative"
)

// Sanctify rejects an untyped first cause.
func (o IntentOrigin) Sanctify() error {
	switch o {
	case OriginWorldLaw, OriginWorldDriver, OriginResidentWill, OriginBoundary, OriginAdministrative:
		return nil
	default:
		return fmt.Errorf("unknown intent origin %q", o)
	}
}

// Prayer is a proposed change awaiting lawful adjudication.
type Prayer struct {
	IntentID      PrayerID        `json:"intent_id"`
	RunID         RunID           `json:"run_id"`
	Origin        IntentOrigin    `json:"origin"`
	SelfID        *SelfID         `json:"self_id,omitempty"`
	IncarnationID *IncarnationID  `json:"incarnation_id,omitempty"`
	MindEpochID   *MindEpochID    `json:"mind_epoch_id,omitempty"`
	VerbID        VerbID          `json:"verb_id"`
	Targets       []string        `json:"targets"`
	Payload       json.RawMessage `json:"payload"`
	RequestedAt   WorldMoment     `json:"requested_at"`
	CausalParents []EventID       `json:"causal_parents"`
	// RetriesOf names the prayer this attempt retries, when it is one.
	// A retry carries a new intent identity; the chain it names must
	// land on carved denied events, and no prayer may retry itself.
	RetriesOf PrayerID `json:"retries_of,omitempty"`
}

// Clone returns an independent prayer. It preserves nil and empty targets
// and causal parents, and represents an empty payload as nil.
func (p Prayer) Clone() Prayer {
	owned := p
	if p.Targets != nil {
		owned.Targets = append([]string{}, p.Targets...)
	}
	owned.Payload = append(json.RawMessage(nil), p.Payload...)
	if p.CausalParents != nil {
		owned.CausalParents = append([]EventID{}, p.CausalParents...)
	}
	if p.SelfID != nil {
		value := *p.SelfID
		owned.SelfID = &value
	}
	if p.IncarnationID != nil {
		value := *p.IncarnationID
		owned.IncarnationID = &value
	}
	if p.MindEpochID != nil {
		value := *p.MindEpochID
		owned.MindEpochID = &value
	}
	return owned
}

// Sanctify binds resident Will to an incarnation and all intents to payload.
func (i Prayer) Sanctify() error {
	if i.IntentID == "" || i.RunID == "" || i.VerbID == "" {
		return errors.New("intent lacks identity, run, or verb")
	}
	if err := i.Origin.Sanctify(); err != nil {
		return err
	}
	if err := sanctifyRaw("intent payload", i.Payload); err != nil {
		return err
	}
	if err := rejectDuplicateKeys(i.Payload); err != nil {
		return err
	}
	if i.Origin == OriginResidentWill && (i.SelfID == nil || i.IncarnationID == nil || i.MindEpochID == nil) {
		return errors.New("resident-will requires self, incarnation, and mind epoch")
	}
	if i.RetriesOf != "" && i.RetriesOf == i.IntentID {
		return errors.New("a prayer may not retry itself")
	}
	return sanctifyUnique("causal parent", i.CausalParents)
}

// Draw identifies one semantic draw before it is consumed.
type Draw struct {
	RequestID      string   `json:"request_id"`
	RunID          RunID    `json:"run_id"`
	CausalIntentID PrayerID `json:"causal_intent_id"`
	StreamID       StreamID `json:"stream_id"`
	Domain         string   `json:"domain"`
	StreamIndex    uint64   `json:"stream_index"`
	Algorithm      string   `json:"algorithm"`
	Distribution   string   `json:"distribution"`
	Minimum        int64    `json:"minimum"`
	Maximum        int64    `json:"maximum"`
	ParentSetHash  Hash     `json:"parent_set_hash"`
}

// Sanctify rejects an ambiguous or unversioned draw.
func (r Draw) Sanctify() error {
	if r.RequestID == "" || r.RunID == "" || r.CausalIntentID == "" || r.StreamID == "" || r.Domain == "" {
		return errors.New("entropy request lacks identity or domain")
	}
	if r.Algorithm != "sha256-counter-v1" || r.Distribution != "uniform-inclusive-int64-v1" {
		return errors.New("entropy request uses unsupported algorithm or distribution")
	}
	if r.Minimum > r.Maximum {
		return errors.New("entropy request has inverted range")
	}
	return sanctifyHash("entropy parent_set_hash", r.ParentSetHash)
}

// Lot is the complete audit of one accepted draw, independent of the event
// that records it. The audit event supplies the event identity, ledger
// position, and consumer.
type Lot struct {
	Request              Draw   `json:"request"`
	RawDigest            Hash   `json:"raw_digest"`
	RejectionCount       uint64 `json:"rejection_count"`
	Result               int64  `json:"result"`
	DerivationCommitment Hash   `json:"derivation_commitment"`
}

// Sanctify requires a lot to bear the complete audit the arbiter pinned.
func (a Lot) Sanctify() error {
	if err := a.Request.Sanctify(); err != nil {
		return err
	}
	if err := sanctifyHash("entropy raw_digest", a.RawDigest); err != nil {
		return err
	}
	if a.Result < a.Request.Minimum || a.Result > a.Request.Maximum {
		return errors.New("entropy result lies outside request range")
	}
	if err := sanctifyHash("entropy derivation commitment", a.DerivationCommitment); err != nil {
		return err
	}
	computed, err := LotDerivationCommitment(a.RawDigest, a.RejectionCount, a.Result)
	if err != nil {
		return err
	}
	if computed != a.DerivationCommitment {
		return errors.New("entropy audit derivation commitment does not seal its own audit")
	}
	return nil
}

// LotDerivationCommitment recomputes the pinned commitment over one lot's
// audit fields: the raw digest hex without its prefix, the rejection count,
// and the result, each carried by the covenant's field encoding.
func LotDerivationCommitment(digest Hash, rejected uint64, result int64) (Hash, error) {
	fields := []string{
		strings.TrimPrefix(string(digest), "sha256:"),
		strconv.FormatUint(rejected, 10),
		strconv.FormatInt(result, 10),
	}
	input, err := EncodeFields(fields...)
	if err != nil {
		return "", fmt.Errorf("entropy derivation commitment: %w", err)
	}
	sum := sha256.Sum256(input)
	return Hash("sha256:" + hex.EncodeToString(sum[:])), nil
}

// EntropyDrawnEvent is the payload of an entropy.drawn audit event: the
// complete lot and the deed that consumes it. The two records reference each
// other — the audit names its consumer here, the consuming deed names this
// audit's event — so neither side can float unattributed.
type EntropyDrawnEvent struct {
	Lot        Lot     `json:"lot"`
	ConsumedBy EventID `json:"consumed_by"`
}

// Sanctify keeps an audit from standing without a consumer or a complete lot.
func (a EntropyDrawnEvent) Sanctify() error {
	if a.ConsumedBy == "" {
		return errors.New("entropy audit names no consumer")
	}
	return a.Lot.Sanctify()
}

// FailureReason is the closed vocabulary of what broke — never how it broke.
// A failure's message text is process-local noise (paths, depths, versions)
// and would weld nondeterminism into any hash that carried it, so only the
// class enters history and the world's report of it is reproducible.
type FailureReason string

const (
	FailureImplementation   FailureReason = "implementation"
	FailureMaterializer     FailureReason = "materializer"
	FailureEvaluationDefect FailureReason = "evaluation-defect"
)

// Sanctify rejects an unclassified failure.
func (f FailureReason) Sanctify() error {
	switch f {
	case FailureImplementation, FailureMaterializer, FailureEvaluationDefect:
		return nil
	default:
		return fmt.Errorf("unknown failure reason %q", f)
	}
}

// FailureStage names where in the ordered phase the failure fell.
type FailureStage string

const (
	StageAdmission       FailureStage = "admission"
	StageMaterialization FailureStage = "materialization"
	StageEntropy         FailureStage = "entropy"
	StageExecution       FailureStage = "execution"
	StageEvaluation      FailureStage = "evaluation"
	StageInscription     FailureStage = "inscription"
	StageTerminal        FailureStage = "terminal"
)

// Sanctify rejects an unnamed stage.
func (s FailureStage) Sanctify() error {
	switch s {
	case StageAdmission, StageMaterialization, StageEntropy, StageExecution,
		StageEvaluation, StageInscription, StageTerminal:
		return nil
	default:
		return fmt.Errorf("unknown failure stage %q", s)
	}
}

// ErrorEvent is the payload of an error event: the closed classification of
// a run's voiced termination. The prayer echo names what was being answered
// (absent when the failure fell in a stage no prayer governs); the reason
// and stage name what broke and where — nothing else, ever.
type ErrorEvent struct {
	Reason FailureReason `json:"reason"`
	Stage  FailureStage  `json:"stage"`
	LawID  string        `json:"law_id,omitempty"`
	Prayer *Prayer       `json:"prayer,omitempty"`
}

// Sanctify keeps an error event from standing without classification.
func (e ErrorEvent) Sanctify() error {
	if err := e.Reason.Sanctify(); err != nil {
		return err
	}
	if err := e.Stage.Sanctify(); err != nil {
		return err
	}
	if e.Prayer != nil {
		return e.Prayer.Sanctify()
	}
	return nil
}

// Disclosure controls whether existence and content may cross a view boundary.
type Disclosure string

const (
	DisclosureSealed       Disclosure = "sealed"
	DisclosureDiscoverable Disclosure = "discoverable"
	DisclosureDisclosed    Disclosure = "disclosed"
)

// VisibilityEdict caps disclosure independently for event and payload surfaces.
type VisibilityEdict struct {
	Existence    Disclosure     `json:"existence"`
	Metadata     Disclosure     `json:"metadata"`
	PayloadHash  Disclosure     `json:"payload_hash"`
	Payload      Disclosure     `json:"payload"`
	Subjects     []SelfID       `json:"subjects,omitempty"`
	Capabilities []CapabilityID `json:"capabilities,omitempty"`
	Audience     string         `json:"audience"`
}

// Sanctify rejects a policy whose payload is wider than its existence.
func (p VisibilityEdict) Sanctify() error {
	levels := map[Disclosure]int{
		DisclosureSealed:       0,
		DisclosureDiscoverable: 1,
		DisclosureDisclosed:    2,
	}
	values := []Disclosure{p.Existence, p.Metadata, p.PayloadHash, p.Payload}
	for _, value := range values {
		if _, exists := levels[value]; !exists {
			return fmt.Errorf("unknown disclosure %q", value)
		}
	}
	if levels[p.Metadata] > levels[p.Existence] || levels[p.PayloadHash] > levels[p.Existence] || levels[p.Payload] > levels[p.Existence] {
		return errors.New("event details cannot be wider than event existence")
	}
	if levels[p.Payload] > levels[p.PayloadHash] {
		return errors.New("payload cannot be wider than its hash")
	}
	if _, known := AudienceRank(p.Audience); !known {
		return fmt.Errorf("unknown visibility audience %q", p.Audience)
	}
	if err := sanctifyUnique("visibility subject", p.Subjects); err != nil {
		return err
	}
	return sanctifyUnique("visibility capability", p.Capabilities)
}

// The audience ladder, narrowest standing first. An event's edict names the
// standing its audience path requires; a viewer's capability names the
// standing it holds; admission passes when the viewer stands at least as
// high. Exact subject and capability matches open the narrower doors above.
const (
	AudienceSelf     = "self"
	AudienceResident = "resident"
	AudienceAion     = "aion"
	AudienceObserver = "observer"
	AudienceAuditor  = "auditor"
)

// AudienceRank answers one closed audience word's standing on the ladder.
func AudienceRank(audience string) (int, bool) {
	switch audience {
	case AudienceSelf:
		return 0, true
	case AudienceResident:
		return 1, true
	case AudienceAion:
		return 2, true
	case AudienceObserver:
		return 3, true
	case AudienceAuditor:
		return 4, true
	default:
		return 0, false
	}
}

// SubjectRef names every being touched by an event without conflating identities.
type SubjectRef struct {
	SelfID        *SelfID        `json:"self_id,omitempty"`
	IncarnationID *IncarnationID `json:"incarnation_id,omitempty"`
	EntityID      *EntityID      `json:"entity_id,omitempty"`
}

// Decree is the immutable authoritative record of one world change.
type Decree struct {
	EventID          EventID         `json:"event_id"`
	LedgerPosition   LedgerPosition  `json:"ledger_position"`
	RunID            RunID           `json:"run_id"`
	AionContentHash  Hash            `json:"aion_content_hash"`
	CausalParents    []EventID       `json:"causal_parents"`
	WorldTime        WorldMoment     `json:"world_time"`
	Subjects         []SubjectRef    `json:"subjects"`
	Type             string          `json:"type"`
	Origin           IntentOrigin    `json:"origin"`
	VisibilityPolicy VisibilityEdict `json:"visibility_policy"`
	PayloadHash      Hash            `json:"payload_hash"`
	PrevStateHash    Hash            `json:"prev_state_hash,omitempty"`
	Payload          json.RawMessage `json:"payload"`
}

// Sanctify binds content, cause, and disclosure before inscription.
func (e Decree) Sanctify() error {
	if e.EventID == "" || e.RunID == "" || e.Type == "" {
		return errors.New("ledger event lacks identity, run, or type")
	}
	if err := sanctifyHash("aion content hash", e.AionContentHash); err != nil {
		return err
	}
	if err := sanctifyUnique("causal parent", e.CausalParents); err != nil {
		return err
	}
	if err := e.Origin.Sanctify(); err != nil {
		return err
	}
	if err := e.VisibilityPolicy.Sanctify(); err != nil {
		return err
	}
	if err := sanctifyHash("payload hash", e.PayloadHash); err != nil {
		return err
	}
	if e.PrevStateHash != "" {
		if err := sanctifyHash("prior state hash", e.PrevStateHash); err != nil {
			return err
		}
	}
	if err := sanctifyRaw("ledger payload", e.Payload); err != nil {
		return err
	}
	// The token is valid JSON and has a canonical seal; the ledger still
	// may not carve nothing.
	if bytes.Equal(bytes.TrimSpace(e.Payload), []byte("null")) {
		return errors.New("ledger payload is null, which is not a value")
	}
	sealed, err := CanonicalDigest(e.Payload)
	if err != nil {
		return fmt.Errorf("ledger payload cannot be sealed: %w", err)
	}
	if e.PayloadHash != sealed {
		return fmt.Errorf("payload hash %q does not seal the ledger payload (computed %q)",
			e.PayloadHash, sealed)
	}
	return nil
}

// RootClass names the only lawful termini of a why traversal.
type RootClass string

const (
	RootGenesis       RootClass = "genesis"
	RootLaw           RootClass = "law"
	RootExternalCause RootClass = "external-cause"
	RootResidentWill  RootClass = "resident-will"
)

// CausalRoot binds a terminal why node to admitted provenance.
type CausalRoot struct {
	EventID    EventID   `json:"event_id"`
	Class      RootClass `json:"class"`
	Provenance string    `json:"provenance"`
}

// StateCheckpoint makes replay equality an explicit ledger claim.
type StateCheckpoint struct {
	EventID         EventID        `json:"event_id"`
	LedgerPosition  LedgerPosition `json:"ledger_position"`
	WorldTime       WorldMoment    `json:"world_time"`
	StateHash       Hash           `json:"state_hash"`
	EntropyPosition uint64         `json:"entropy_position"`
}
