package supervision

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
	"sort"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

type memoryRootInput struct {
	Prior  spec.Hash    `json:"prior"`
	Record MemoryRecord `json:"record"`
}

type memoryContext struct {
	RecordID    string          `json:"record_id"`
	Version     uint64          `json:"version,omitempty"`
	Content     json.RawMessage `json:"content"`
	Evidence    []spec.EventID  `json:"evidence"`
	Supersedes  string          `json:"supersedes,omitempty"`
	DerivedFrom []string        `json:"derived_from,omitempty"`
	Decision    *ownDecision    `json:"own_decision,omitempty"`
}

type instructionDocument struct {
	Task   Task            `json:"task"`
	Memory json.RawMessage `json:"memory"`
}

// The full source graph stays private. Cognitive payload limits never remove
// the proof needed to validate a correction or a derivative.
type selectionProof struct {
	state       State
	eligibility Eligibility
}

// AppendMemory validates and appends one immutable record to a copy of state.
// The returned acknowledgement becomes durable only when the caller commits
// the returned State through Store.Commit.
func AppendMemory(state State, eligibility Eligibility, record MemoryRecord) (State, MemoryAck, error) {
	if err := validateMemoryState(state); err != nil {
		return State{}, MemoryAck{}, err
	}
	return appendMemoryUnchecked(state, eligibility, record)
}

func appendMemoryUnchecked(state State, eligibility Eligibility, record MemoryRecord) (State, MemoryAck, error) {
	if err := validateMemoryAppend(eligibility, record); err != nil {
		return State{}, MemoryAck{}, err
	}
	// An earlier append may have left a State that only the store can refuse.
	// Refuse it here too, instead of panicking on the private copy.
	private, err := readableCopy(ownState, state, "", 0)
	if err != nil {
		return State{}, MemoryAck{}, err
	}
	return appendOwnedMemory(private, record)
}

func validateMemoryAppend(eligibility Eligibility, record MemoryRecord) error {
	if err := validateEligibility(eligibility); err != nil {
		return err
	}
	if !eligibility.Policy.Remembers() {
		return fmt.Errorf("%w: mode %q has no memory store", ErrMemoryPolicy, eligibility.Policy.Mode)
	}
	return validateMemoryRecord(record, eligibility)
}

// A logical retry must match the complete original record and recover the
// original acknowledgement. The caller has already validated the input seal.
func memoryRetry(acks []MemoryAck, existing, incoming MemoryRecord) (MemoryAck, error) {
	incoming.RecordDigest = existing.RecordDigest
	if !equalValue(existing, incoming) {
		return MemoryAck{}, fmt.Errorf("%w: memory record %q already has different bytes", ErrConflict, incoming.RecordID)
	}
	for _, ack := range acks {
		if ack.RecordID == existing.RecordID {
			return ack, nil
		}
	}
	return MemoryAck{}, fmt.Errorf("%w: original acknowledgement absent", ErrConflict)
}

// Consume a private state after validateMemoryAppend. The public path lends
// a detached copy; a replay owns its scratch state from the empty root.
func appendOwnedMemory(state State, record MemoryRecord) (State, MemoryAck, error) {
	if existing, present := memoryByID(state.Memory.Records, record.RecordID); present {
		ack, err := memoryRetry(state.Memory.Acks, existing, record)
		if err != nil {
			return State{}, MemoryAck{}, err
		}
		return state, ack, nil
	}
	if state.Config.StoreFormat == ResidentJournalVersion {
		if err := checkResidentRoom(state, record.SelfID); err != nil {
			return State{}, MemoryAck{}, err
		}
		// The split carrier decodes a pair in isolation, but Load and
		// projection must also round-trip the enclosing logical State.
		// Validate just the new record at its actual depth. This transition
		// is shared by admission, pre-commit validation and replay.
		if err := recordFits(len(state.Memory.Records), record); err != nil {
			return State{}, MemoryAck{}, err
		}
	} else if len(state.Memory.Records) >= MaximumMemoryRecords {
		return State{}, MemoryAck{}, fmt.Errorf("%w: memory record limit %d", ErrInvalid, MaximumMemoryRecords)
	}
	if record.Version != uint64(len(state.Memory.Records)+1) {
		return State{}, MemoryAck{}, fmt.Errorf("%w: memory version %d, expected %d", ErrConflict, record.Version, len(state.Memory.Records)+1)
	}
	if record.Supersedes != "" {
		base, ok := memoryByID(state.Memory.Records, record.Supersedes)
		if !ok {
			return State{}, MemoryAck{}, fmt.Errorf("%w: correction base %q is absent", ErrConflict, record.Supersedes)
		}
		if !sameStanding(base, record) || base.Version >= record.Version {
			return State{}, MemoryAck{}, fmt.Errorf("%w: correction base is outside the current resident epoch or version", ErrMemoryPolicy)
		}
		for _, later := range state.Memory.Records {
			if later.Supersedes == base.RecordID {
				return State{}, MemoryAck{}, fmt.Errorf("%w: stale correction head", ErrConflict)
			}
		}
	}
	for _, source := range record.DerivedFrom {
		base, ok := memoryByID(state.Memory.Records, source)
		if !ok || base.Version >= record.Version || !sameStanding(base, record) {
			return State{}, MemoryAck{}, fmt.Errorf("%w: derivative source %q is absent or not earlier", ErrConflict, source)
		}
	}
	if record.Kind != "correction" {
		head := spec.ZeroDigest
		for _, prior := range state.Memory.Records {
			if prior.Kind != "correction" && prior.SelfID == record.SelfID && prior.RunID == record.RunID && prior.Scripture == record.Scripture {
				head = prior.Delivery.MemoryReceipt.NewHead
			}
		}
		if record.Delivery.MemoryReceipt.PriorHead != head {
			return State{}, MemoryAck{}, fmt.Errorf("%w: canonical memory prior head differs", ErrConflict)
		}
	} else {
		if record.Supersedes == "" || len(record.DerivedFrom) != 1 {
			return State{}, MemoryAck{}, fmt.Errorf("%w: correction needs one delivered source and a prior version", ErrConflict)
		}
		source, ok := memoryByID(state.Memory.Records, record.DerivedFrom[0])
		if !ok || source.Kind == "correction" || !sameStanding(source, record) || !equalValue(source.Delivery, record.Delivery) {
			return State{}, MemoryAck{}, fmt.Errorf("%w: correction delivery is not its recorded source", ErrConflict)
		}
		base, _ := memoryByID(state.Memory.Records, record.Supersedes)
		if source.Version <= base.Version {
			return State{}, MemoryAck{}, fmt.Errorf("%w: correction source must be newer than the expected prior version", ErrConflict)
		}
	}
	prior := state.Memory.Root
	if prior == "" {
		prior = spec.ZeroDigest
	}
	sealed := record
	sealed.RecordDigest = ""
	digest, err := spec.CanonicalDigest(sealed)
	if err != nil {
		return State{}, MemoryAck{}, fmt.Errorf("%w: seal memory record: %v", ErrInvalid, err)
	}
	record.RecordDigest = digest
	newRoot, err := spec.CanonicalDigest(memoryRootInput{Prior: prior, Record: record})
	if err != nil {
		return State{}, MemoryAck{}, fmt.Errorf("%w: seal memory root: %v", ErrInvalid, err)
	}
	state.Memory.Root = newRoot
	state.Memory.Records = append(state.Memory.Records, ownMemoryRecord(record))
	ack := MemoryAck{RecordID: record.RecordID, PriorStoreRoot: prior, NewStoreRoot: newRoot, StoreRevision: state.Revision + 1}
	if record.Delivery.MemoryReceipt != nil {
		ack.ReceiptID = record.Delivery.MemoryReceipt.ReceiptID
	}
	state.Memory.Acks = append(state.Memory.Acks, ack)
	return state, ack, nil
}

// SelectMemory applies current policy to records and every dependency. It
// returns only latest unsuperseded eligible versions under bounded limits.
func SelectMemory(state State, eligibility Eligibility) (Selection, error) {
	// A caller-supplied state alone cannot prove a phase outcome. V2
	// requires the Host's paired-history check before request planning.
	if eligibility.Limits.Projection == MemoryProjectionV2 {
		return Selection{}, fmt.Errorf("%w: own decisions require a verified host", ErrMemoryPolicy)
	}
	read := planningMemoryRead{state: state}
	return read.selectMemory(eligibility)
}

// A planning read can be reused only within one request construction from a
// fixed state. Each resident keeps its own eligibility, dependencies and proof.
type planningMemoryRead struct {
	state     State
	verified  bool
	installed bool // state is the locked, normalized state of the Host's own file store
}

func (read *planningMemoryRead) selectMemory(eligibility Eligibility) (Selection, error) {
	if err := validateEligibility(eligibility); err != nil {
		return Selection{}, err
	}
	if !eligibility.Policy.Remembers() && eligibility.Limits.Projection == MemoryProjectionV1 {
		return emptyMemorySelection(State{}, eligibility, ownState), nil
	}
	state := read.state
	if !read.verified {
		if err := validateMemoryState(state); err != nil {
			return Selection{}, err
		}
		read.verified = true
	}
	copyState := ownState
	if read.installed {
		copyState = copyCheckpoint
	}
	if !eligibility.Policy.Remembers() {
		return emptyMemorySelection(state, eligibility, copyState), nil
	}
	return selectVerifiedMemory(state, eligibility, eligibleMemoryRecords(state, eligibility), copyState)
}

func emptyMemorySelection(state State, eligibility Eligibility, copyState func(State) State) Selection {
	canonical := json.RawMessage("[]")
	return Selection{Eligibility: eligibility, Records: []MemoryRecord{}, Canonical: canonical, Digest: spec.DigestOf(canonical), proof: &selectionProof{state: copyState(state), eligibility: eligibility}}
}

func projectedObservation(record MemoryRecord) memoryContext {
	return memoryContext{RecordID: record.RecordID, Content: append(json.RawMessage(nil), record.Content...),
		Evidence: append([]spec.EventID(nil), record.Evidence...), Supersedes: record.Supersedes, DerivedFrom: append([]string(nil), record.DerivedFrom...)}
}

func selectVerifiedMemory(state State, eligibility Eligibility, filtered []MemoryRecord, copyState func(State) State) (Selection, error) {
	var decision *ownDecision
	if eligibility.Limits.Projection == MemoryProjectionV2 {
		var err error
		decision, err = selectedDecision(state, eligibility, filtered)
		if err != nil {
			return Selection{}, err
		}
	}
	selected := make([]MemoryRecord, 0, eligibility.Limits.Records)
	contexts := make([]memoryContext, 0, eligibility.Limits.Records)
	used := 2
	for index := len(filtered) - 1; index >= 0 && len(selected) < eligibility.Limits.Records; index-- {
		record := filtered[index]
		context := projectedObservation(record)
		if eligibility.Limits.Projection == "" {
			context.Version = record.Version
		}
		if index == len(filtered)-1 {
			context.Decision = decision
		}
		raw, err := spec.CanonicalBytes(context)
		if err != nil {
			return Selection{}, err
		}
		additional := len(raw)
		if len(contexts) != 0 {
			additional++
		}
		if used+additional > eligibility.Limits.Bytes {
			if context.Decision != nil {
				return Selection{}, fmt.Errorf("%w: last choice and delivery exceed the selected budget", ErrMemoryPolicy)
			}
			continue
		}
		used += additional
		selected = append(selected, record)
		contexts = append(contexts, context)
	}
	reverseMemoryRecords(selected)
	reverseContexts(contexts)
	canonical, err := spec.CanonicalBytes(contexts)
	if err != nil {
		return Selection{}, err
	}
	selection := Selection{Eligibility: eligibility, Records: selected, Canonical: append(json.RawMessage(nil), canonical...), Digest: spec.DigestOf(canonical), proof: &selectionProof{state: copyState(state), eligibility: eligibility}}
	return selection, nil
}

func eligibleMemoryRecords(state State, eligibility Eligibility) []MemoryRecord {
	byID := make(map[string]MemoryRecord, len(state.Memory.Records))
	for _, record := range state.Memory.Records {
		byID[record.RecordID] = record
	}
	eligible := make(map[string]bool, len(byID))
	visiting := make(map[string]bool, len(byID))
	var admits func(string) bool
	admits = func(identity string) bool {
		if allowed, known := eligible[identity]; known {
			return allowed
		}
		if visiting[identity] {
			return false
		}
		record, present := byID[identity]
		if !present || record.SelfID != eligibility.SelfID || record.IncarnationID != eligibility.IncarnationID ||
			record.MindEpochID != eligibility.MindEpochID || (eligibility.RunID != "" && record.RunID != eligibility.RunID) || (eligibility.Scripture != "" && record.Scripture != eligibility.Scripture) {
			eligible[identity] = false
			return false
		}
		visiting[identity] = true
		dependencies := append([]string(nil), record.DerivedFrom...)
		if record.Supersedes != "" {
			dependencies = append(dependencies, record.Supersedes)
		}
		for _, dependency := range dependencies {
			if !admits(dependency) {
				delete(visiting, identity)
				eligible[identity] = false
				return false
			}
		}
		delete(visiting, identity)
		eligible[identity] = true
		return true
	}
	superseded := make(map[string]bool)
	candidates := make([]MemoryRecord, 0, len(byID))
	for identity, record := range byID {
		if !admits(identity) {
			continue
		}
		candidates = append(candidates, ownMemoryRecord(record))
		if record.Supersedes != "" {
			superseded[record.Supersedes] = true
		}
	}
	filtered := candidates[:0]
	for _, record := range candidates {
		if !superseded[record.RecordID] {
			filtered = append(filtered, record)
		}
	}
	sort.Slice(filtered, func(i, j int) bool {
		if filtered[i].Version != filtered[j].Version {
			return filtered[i].Version < filtered[j].Version
		}
		return filtered[i].RecordID < filtered[j].RecordID
	})
	return filtered
}

// AssembleInstruction revalidates a selection before constructing the resident's
// instruction. Callers can inspect or modify the exported selection fields.
func AssembleInstruction(task Task, selection Selection) (string, error) {
	if err := validateInstructionInputs(task, selection); err != nil {
		return "", err
	}
	read := planningMemoryRead{state: selection.proof.state}
	rebuilt, err := read.selectMemory(selection.proof.eligibility)
	if err != nil {
		return "", err
	}
	if rebuilt.Digest != selection.Digest || !bytes.Equal(rebuilt.Canonical, selection.Canonical) || !equalValue(rebuilt.Records, selection.Records) {
		return "", errInstructionSelectionChanged
	}
	return renderInstruction(task, selection.Canonical)
}

var errInstructionSelectionChanged = fmt.Errorf("%w: memory selection was not produced by current eligibility", ErrMemoryPolicy)

func validateInstructionInputs(task Task, selection Selection) error {
	if err := validateTask(task); err != nil {
		return err
	}
	if selection.proof == nil || !equalValue(selection.Eligibility, selection.proof.eligibility) {
		return fmt.Errorf("%w: selection has no current proof", ErrMemoryPolicy)
	}
	return nil
}

func (host *Host) instructionForWork(task Task, eligibility Eligibility) (string, error) {
	read := planningMemoryRead{state: host.state, installed: host.usesOwnFileStore()}
	selection, err := read.selectMemory(eligibility)
	if err != nil {
		return "", err
	}
	return host.assembleWorkInstruction(task, selection)
}

func (host *Host) assembleWorkInstruction(task Task, selection Selection) (string, error) {
	// The installed Host owns this state and runs requests under its lock.
	// Use the fresh result only when the owned proof has the exact inputs
	// the second SelectMemory would read. Recovery and injected stores keep
	// rechecking the owned proof.
	if !host.usesOwnFileStore() ||
		selection.proof.state.Revision != host.state.Revision ||
		!reflect.DeepEqual(selection.proof.state.Memory, host.state.Memory) {
		return AssembleInstruction(task, selection)
	}

	if err := validateInstructionInputs(task, selection); err != nil {
		return "", err
	}
	// The original comparison also required the selected records to encode.
	if _, err := spec.CanonicalBytes(selection.Records); err != nil {
		return "", errInstructionSelectionChanged
	}
	return renderInstruction(task, selection.Canonical)
}

func renderInstruction(task Task, canonicalMemory json.RawMessage) (string, error) {
	document := instructionDocument{Task: task, Memory: append(json.RawMessage(nil), canonicalMemory...)}
	raw, err := spec.CanonicalBytes(document)
	if err != nil {
		return "", fmt.Errorf("%w: assemble instruction: %v", ErrInvalid, err)
	}
	if len(raw) > MaximumContextBytes {
		return "", fmt.Errorf("%w: instruction is %d bytes, limit %d", ErrInvalid, len(raw), MaximumContextBytes)
	}
	return string(raw), nil
}

func validateEligibility(eligibility Eligibility) error {
	if err := validateMemoryProjection(eligibility.Limits.Projection); err != nil {
		return err
	}
	if err := eligibility.Policy.Sanctify(); err != nil {
		return fmt.Errorf("%w: %v", ErrMemoryPolicy, err)
	}
	if eligibility.Limits.Projection == MemoryProjectionV2 && !eligibility.Policy.Remembers() {
		return fmt.Errorf("%w: no observation receipts for own decisions", ErrMemoryPolicy)
	}
	if eligibility.RunID == "" || eligibility.Scripture == "" || eligibility.SelfID == "" || eligibility.IncarnationID == "" || eligibility.MindEpochID == "" {
		return fmt.Errorf("%w: memory eligibility lacks standing", ErrInvalid)
	}
	if eligibility.Limits.Records <= 0 || eligibility.Limits.Records > MaximumMemoryRecords ||
		eligibility.Limits.Bytes < 2 || eligibility.Limits.Bytes > MaximumContextBytes {
		return fmt.Errorf("%w: invalid memory selection limits", ErrInvalid)
	}
	return nil
}

func validateMemoryProjection(projection MemoryProjection) error {
	if projection != "" && projection != MemoryProjectionV1 && projection != MemoryProjectionV2 {
		return fmt.Errorf("%w: unsupported memory projection %q", ErrInvalid, projection)
	}
	return nil
}

func validateMemoryRecord(record MemoryRecord, eligibility Eligibility) error {
	if record.RecordID == "" || record.Version == 0 || record.RunID == "" || record.Scripture == "" {
		return fmt.Errorf("%w: memory record lacks identity", ErrInvalid)
	}
	if record.SelfID != eligibility.SelfID || record.IncarnationID != eligibility.IncarnationID || record.MindEpochID != eligibility.MindEpochID ||
		record.RunID != eligibility.RunID || record.Scripture != eligibility.Scripture {
		return fmt.Errorf("%w: memory record lies outside current standing", ErrMemoryPolicy)
	}
	if record.Delivery.Percept.SelfID != record.SelfID || record.Delivery.Percept.IncarnationID != record.IncarnationID ||
		record.Delivery.Percept.MindEpochID != record.MindEpochID {
		return fmt.Errorf("%w: delivery and memory record standing differ", ErrConflict)
	}
	if err := record.Delivery.Percept.Sanctify(); err != nil {
		return fmt.Errorf("%w: percept: %v", ErrInvalid, err)
	}
	if record.Delivery.MemoryReceipt == nil {
		return fmt.Errorf("%w: remembering world supplied no canonical receipt", ErrMemoryPolicy)
	}
	if err := record.Delivery.Percept.Sanctify(); err != nil {
		return fmt.Errorf("%w: %v", ErrConflict, err)
	}
	p := record.Delivery.Percept
	if p.SelfID != record.SelfID || p.IncarnationID != record.IncarnationID || p.MindEpochID != record.MindEpochID {
		return fmt.Errorf("%w: delivery standing differs", ErrMemoryPolicy)
	}
	receipt := record.Delivery.MemoryReceipt
	if err := receipt.Sanctify(); err != nil {
		return fmt.Errorf("%w: receipt: %v", ErrInvalid, err)
	}
	if receipt.PerceptEventID != record.Delivery.Percept.DeliveryEventID || receipt.MindEpochID != record.MindEpochID || receipt.CommittedBy != record.Delivery.Percept.DeliveryEventID {
		return fmt.Errorf("%w: receipt does not correspond to delivered experience", ErrConflict)
	}
	want, err := spec.CanonicalDigest(struct {
		Prior   spec.Hash    `json:"prior_head"`
		Percept spec.Percept `json:"percept"`
	}{receipt.PriorHead, p})
	if err != nil || receipt.NewHead != want {
		return fmt.Errorf("%w: memory receipt head does not bind the delivered percept", ErrConflict)
	}
	if !bytes.Equal(record.Content, p.Observation) {
		return fmt.Errorf("%w: memory content must be the exact authorized observation", ErrMemoryPolicy)
	}
	if record.Kind != "" && record.Kind != "correction" {
		return fmt.Errorf("%w: unknown memory kind", ErrInvalid)
	}
	if len(record.Evidence) != 1 || record.Evidence[0] != record.Delivery.Percept.DeliveryEventID {
		return fmt.Errorf("%w: memory record lacks its delivery evidence", ErrInvalid)
	}
	if _, err := canonicalRaw(record.Content); err != nil {
		return err
	}
	if record.RecordDigest != "" {
		sealed := record
		sealed.RecordDigest = ""
		digest, err := spec.CanonicalDigest(sealed)
		if err != nil || digest != record.RecordDigest {
			return fmt.Errorf("%w: memory record digest differs", ErrConflict)
		}
	}
	return nil
}

func validateTask(task Task) error {
	if task.Name == "" {
		return fmt.Errorf("%w: task lacks name", ErrInvalid)
	}
	_, err := canonicalRaw(task.Material)
	return err
}

func canonicalRaw(raw json.RawMessage) ([]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if len(raw) == 0 || decoder.Decode(&value) != nil {
		return nil, fmt.Errorf("%w: JSON value is absent or malformed", ErrInvalid)
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		return nil, fmt.Errorf("%w: JSON value has trailing content", ErrInvalid)
	}
	canonical, err := spec.CanonicalBytes(value)
	if err != nil {
		return nil, fmt.Errorf("%w: JSON value is not canonical: %v", ErrInvalid, err)
	}
	if !bytes.Equal(canonical, raw) {
		return nil, fmt.Errorf("%w: JSON value is not in canonical byte form", ErrInvalid)
	}
	return canonical, nil
}

func sameStanding(left, right MemoryRecord) bool {
	return left.SelfID == right.SelfID && left.IncarnationID == right.IncarnationID && left.MindEpochID == right.MindEpochID && left.RunID == right.RunID && left.Scripture == right.Scripture
}

func equalValue(left, right any) bool {
	equal, err := spec.CanonicalEqual(left, right)
	return err == nil && equal
}

func memoryByID(records []MemoryRecord, identity string) (MemoryRecord, bool) {
	for _, record := range records {
		if record.RecordID == identity {
			return record, true
		}
	}
	return MemoryRecord{}, false
}

func reverseMemoryRecords(records []MemoryRecord) {
	for left, right := 0, len(records)-1; left < right; left, right = left+1, right-1 {
		records[left], records[right] = records[right], records[left]
	}
}

func reverseContexts(contexts []memoryContext) {
	for left, right := 0, len(contexts)-1; left < right; left, right = left+1, right-1 {
		contexts[left], contexts[right] = contexts[right], contexts[left]
	}
}

func ownMemoryRecord(record MemoryRecord) MemoryRecord {
	owned := record
	owned.Delivery = ownObservationDelivery(record.Delivery)
	if record.Outcome != nil {
		outcome := *record.Outcome
		owned.Outcome = &outcome
	}
	owned.Content = append(json.RawMessage(nil), record.Content...)
	owned.Evidence = append([]spec.EventID(nil), record.Evidence...)
	owned.DerivedFrom = append([]string(nil), record.DerivedFrom...)
	return owned
}

func ownObservationDelivery(delivery genesis.ObservationDelivery) genesis.ObservationDelivery {
	owned := delivery
	owned.Percept.SourceEvents = slices.Clone(delivery.Percept.SourceEvents)
	owned.Percept.Observation = append(json.RawMessage(nil), delivery.Percept.Observation...)
	if delivery.MemoryReceipt != nil {
		receipt := *delivery.MemoryReceipt
		owned.MemoryReceipt = &receipt
	}
	return owned
}
