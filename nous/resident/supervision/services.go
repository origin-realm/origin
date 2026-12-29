package supervision

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/origin-realm/origin/nous/resident/diagnostics"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

const maximumServiceRecords = 1024
const maximumServiceResult = 64 << 10

type ServiceConfig struct {
	Version       uint32 `json:"version"`
	ProviderCalls uint64 `json:"provider_calls"`
	AdvisoryCalls uint64 `json:"advisory_calls"`
	Pending       int    `json:"pending"`
}

// ServiceBinding is optional Host operational data. The canonical world and
// existing installations without operating services retain their exact bytes.
type ServiceBinding struct {
	RunID          spec.RunID    `json:"run_id"`
	Config         ServiceConfig `json:"config"`
	BasePhases     int           `json:"base_phases"`
	ProviderBase   uint64        `json:"provider_base"`
	BeforeRevision uint64        `json:"before_revision"`
}

type ServiceIdentity struct {
	RunID     spec.RunID    `json:"run_id"`
	PhaseID   string        `json:"phase_id"`
	RequestID string        `json:"request_id"`
	SelfID    spec.SelfID   `json:"self_id,omitempty"`
	PrayerID  spec.PrayerID `json:"prayer_id,omitempty"`
	InputHash spec.Hash     `json:"input_hash,omitempty"`
}

// Advisory receives a detached eligible attempt at the pre-provider boundary.
// It has no store/runtime capability. Its result acknowledges advisory work;
// it cannot substitute a provider answer, edit a prayer or complete a phase.
type Advisory interface {
	Prepare(context.Context, resident.Record) (AdvisoryResult, error)
}

type AdvisoryResult struct {
	PID      uint32          `json:"pid"`
	Stopped  bool            `json:"stopped"`
	Evidence json.RawMessage `json:"evidence"`
}

type ServiceEntry struct {
	Operation   string          `json:"operation"`
	Identity    ServiceIdentity `json:"identity"`
	Disposition string          `json:"disposition"`
	Result      json.RawMessage `json:"result,omitempty"`
}

type ServiceStatus struct {
	Version         uint32         `json:"version"`
	Revision        uint64         `json:"revision"`
	Revoked         bool           `json:"revoked"`
	Reason          string         `json:"reason,omitempty"`
	ProviderCharged uint64         `json:"provider_charged"`
	AdvisoryCharged uint64         `json:"advisory_charged"`
	Pending         int            `json:"pending"`
	Entries         []ServiceEntry `json:"entries"`
}

type serviceEvent struct {
	Version  uint32          `json:"version"`
	Revision uint64          `json:"revision"`
	Prior    spec.Hash       `json:"prior"`
	Hash     spec.Hash       `json:"hash"`
	Binding  *ServiceBinding `json:"binding,omitempty"`
	Entry    *ServiceEntry   `json:"entry,omitempty"`
	Revoke   string          `json:"revoke,omitempty"`
}

type operatingServices struct {
	mutex    sync.Mutex
	binding  ServiceBinding
	state    ServiceStatus
	head     spec.Hash
	file     *os.File
	bytes    int64
	failed   error
	closed   bool
	advisory Advisory
}

type serviceAnchor struct {
	Revision uint64    `json:"revision"`
	Head     spec.Hash `json:"head"`
	Binding  spec.Hash `json:"binding"`
}

func validateServiceConfig(config ServiceConfig) error {
	if config.Version != 1 || config.ProviderCalls == 0 || config.ProviderCalls > maximumServiceRecords || config.AdvisoryCalls > maximumServiceRecords || config.Pending < 1 || config.Pending > 8 {
		return ErrInvalid
	}
	return nil
}

func validateServiceBinding(binding ServiceBinding, state State) error {
	if validateServiceConfig(binding.Config) != nil || binding.RunID != state.RunID || binding.BasePhases < 0 || binding.BasePhases > len(state.Phases) || binding.BeforeRevision == 0 || binding.BeforeRevision >= state.Revision {
		return ErrConflict
	}
	var count uint64
	for _, phase := range state.Phases[:binding.BasePhases] {
		if phase.Status != PhaseComplete {
			return ErrConflict
		}
		count += uint64(len(phase.Attempts))
	}
	if count != binding.ProviderBase || count > binding.Config.ProviderCalls {
		return ErrConflict
	}
	return nil
}

func serviceKey(entry ServiceEntry) string {
	return entry.Operation + "\x00" + entry.Identity.PhaseID + "\x00" + entry.Identity.RequestID
}

func (services *operatingServices) apply(event serviceEvent) error {
	if event.Version != 1 || event.Revision != services.state.Revision+1 || event.Revision == 0 || event.Prior != services.head {
		return ErrConflict
	}
	// The first event carries already spent provider liability. A correctly
	// resealed entry-only suffix cannot replace that initial binding.
	if services.state.Revision == 0 && event.Binding == nil {
		return ErrConflict
	}
	if event.Binding != nil {
		if event.Revision != 1 || event.Entry != nil || event.Revoke != "" || !equalValue(*event.Binding, services.binding) {
			return ErrConflict
		}
		services.state.ProviderCharged = services.binding.ProviderBase
	} else if event.Revoke != "" {
		if event.Entry != nil || len(event.Revoke) > 256 || services.state.Revision == 0 {
			return ErrConflict
		}
		services.state.Revoked = true
		services.state.Reason = event.Revoke
	} else if event.Entry != nil {
		entry := *event.Entry
		if len(entry.Result) > maximumServiceResult || entry.Identity.RunID != services.binding.RunID || len(entry.Identity.PhaseID) > 128 || len(entry.Identity.RequestID) > 128 || entry.Identity.RequestID == "" {
			return ErrConflict
		}
		if entry.Operation != "advisory" && entry.Operation != "provider" && entry.Operation != "phase" && entry.Operation != "memory" {
			return ErrConflict
		}
		position := -1
		for index, existing := range services.state.Entries {
			if serviceKey(existing) == serviceKey(entry) {
				position = index
				break
			}
		}
		if position < 0 {
			if services.state.Revoked || entry.Disposition != "entered" || len(entry.Result) != 0 || services.state.Pending >= services.binding.Config.Pending || len(services.state.Entries) >= maximumServiceRecords {
				return ErrHeld
			}
			if entry.Operation == "provider" {
				if services.state.ProviderCharged >= services.binding.Config.ProviderCalls {
					return ErrHeld
				}
				services.state.ProviderCharged++
			}
			if entry.Operation == "advisory" {
				if services.state.AdvisoryCharged >= services.binding.Config.AdvisoryCalls {
					return ErrHeld
				}
				services.state.AdvisoryCharged++
			}
			services.state.Pending++
			services.state.Entries = append(services.state.Entries, owned(entry))
		} else {
			previous := services.state.Entries[position]
			if !equalValue(previous.Identity, entry.Identity) || previous.Disposition != "entered" || (entry.Disposition != "acknowledged" && entry.Disposition != "unknown") {
				return ErrConflict
			}
			if entry.Disposition == "acknowledged" {
				services.state.Pending--
			}
			services.state.Entries[position] = owned(entry)
		}
	} else {
		return ErrConflict
	}
	services.state.Version = 1
	services.state.Revision = event.Revision
	services.head = event.Hash
	return nil
}

func (services *operatingServices) append(event serviceEvent) error {
	if services.closed {
		return ErrNotOwner
	}
	if services.failed != nil {
		return services.failed
	}
	event.Version, event.Revision, event.Prior = 1, services.state.Revision+1, services.head
	event.Hash = ""
	raw, err := json.Marshal(event)
	if err != nil {
		return err
	}
	event.Hash = spec.DigestOf(raw)
	trial := &operatingServices{binding: services.binding, state: owned(services.state), head: services.head}
	if err := trial.apply(event); err != nil {
		return err
	}
	raw, err = json.Marshal(event)
	if err != nil || len(raw) > maximumServiceResult+4096 || services.bytes+int64(len(raw))+1 > maximumJournalBytes {
		return ErrHeld
	}
	raw = append(raw, '\n')
	count, writeErr := services.file.Write(raw)
	if writeErr != nil || count != len(raw) {
		services.failed = errors.Join(ErrUnknown, writeErr, io.ErrShortWrite)
		return services.failed
	}
	if err := services.file.Sync(); err != nil {
		services.failed = errors.Join(ErrUnknown, err)
		return services.failed
	}
	if err := writeServiceAnchor(services.file.Name(), serviceAnchor{Revision: trial.state.Revision, Head: trial.head, Binding: bindingDigest(services.binding)}); err != nil {
		services.failed = errors.Join(ErrUnknown, err)
		return services.failed
	}
	services.state, services.head = trial.state, trial.head
	services.bytes += int64(len(raw))
	return nil
}

func bindingDigest(binding ServiceBinding) spec.Hash {
	raw, _ := json.Marshal(binding)
	return spec.DigestOf(raw)
}

// The separately acknowledged head makes a lone older valid journal prefix a
// detectable conflict. Coordinated rollback of all evidence is not prevented.
// A failed append/head acknowledgement holds before any useful entry proceeds.
func writeServiceAnchor(journal string, anchor serviceAnchor) error {
	raw, err := json.Marshal(anchor)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(journal), "service-head-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err := file.Write(raw); err != nil {
		file.Close()
		return err
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return publishServiceAnchor(file.Name(), filepath.Join(filepath.Dir(journal), "services.head"))
}

func readServices(path string, binding ServiceBinding) (*operatingServices, error) {
	return readServicesProjected(path, binding, nil)
}

func readServicesProjected(path string, binding ServiceBinding, visit func(ServiceStatus) error) (*operatingServices, error) {
	raw, err := readBounded(path)
	if err != nil || len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return nil, ErrConflict
	}
	services := &operatingServices{binding: binding, head: spec.ZeroDigest, state: ServiceStatus{Entries: []ServiceEntry{}}, bytes: int64(len(raw))}
	for _, line := range bytes.Split(raw[:len(raw)-1], []byte{'\n'}) {
		// Same rule as the operational journal: a terminator is transport, not
		// event content, so a service carrier handed over with CRLF seals like
		// the same carrier stored with LF. Exactly one CR is dropped, which
		// leaves a second one to fail equalBytesValue below.
		line = bytes.TrimSuffix(line, carriageReturn)
		if len(line) > maximumServiceResult+4096 {
			return nil, ErrHeld
		}
		var event serviceEvent
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&event) != nil || !equalBytesValue(event, line) {
			return nil, ErrConflict
		}
		digest := event.Hash
		event.Hash = ""
		encoded, err := json.Marshal(event)
		event.Hash = digest
		if err != nil || spec.DigestOf(encoded) != digest {
			return nil, ErrConflict
		}
		if err := services.apply(event); err != nil {
			return nil, err
		}
		if visit != nil {
			if err := visit(services.state); err != nil {
				return nil, err
			}
		}
	}
	anchorRaw, err := readBounded(filepath.Join(filepath.Dir(path), "services.head"))
	if err != nil || len(anchorRaw) > 1024 {
		return nil, ErrConflict
	}
	var anchor serviceAnchor
	if json.Unmarshal(anchorRaw, &anchor) != nil || !equalBytesValue(anchor, anchorRaw) || anchor.Revision != services.state.Revision || anchor.Head != services.head || anchor.Binding != bindingDigest(binding) {
		return nil, ErrConflict
	}
	return services, nil
}

// EnableServices adopts only a complete existing prefix. The new binding makes
// later absence of its service carrier a recovery conflict, not a fresh budget.
func (host *Host) EnableServices(config ServiceConfig, advisory Advisory) (ServiceStatus, error) {
	host.mutex.Lock()
	defer host.mutex.Unlock()
	if err := host.check(); err != nil {
		return ServiceStatus{}, err
	}
	if validateServiceConfig(config) != nil {
		return ServiceStatus{}, ErrInvalid
	}
	if current := host.services.Load(); current != nil {
		current.mutex.Lock()
		defer current.mutex.Unlock()
		if !equalValue(current.binding.Config, config) {
			return ServiceStatus{}, ErrConflict
		}
		current.advisory = advisory
		return owned(current.state), nil
	}
	for _, phase := range host.state.Phases {
		if phase.Status != PhaseComplete {
			return ServiceStatus{}, ErrHeld
		}
	}
	if host.state.Correction != nil {
		return ServiceStatus{}, ErrHeld
	}
	binding := ServiceBinding{RunID: host.state.RunID, Config: config, BasePhases: len(host.state.Phases), BeforeRevision: host.state.Revision}
	for _, phase := range host.state.Phases {
		binding.ProviderBase += uint64(len(phase.Attempts))
	}
	if binding.ProviderBase > config.ProviderCalls {
		return ServiceStatus{}, ErrHeld
	}
	if host.disk == nil {
		return ServiceStatus{}, ErrInvalid
	}
	path := filepath.Join(filepath.Dir(host.disk.file.Name()), "services.jsonl")
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		host.failed = errors.Join(ErrConflict, err)
		return ServiceStatus{}, host.failed
	}
	installed := false
	defer func() {
		if !installed {
			// Even an Observer panic after binding may leave durable evidence.
			// This Host must never fall back to unconfigured effect entry.
			host.failed = errors.Join(ErrUnknown, host.failed)
			file.Close()
		}
	}()
	services := &operatingServices{binding: binding, file: file, head: spec.ZeroDigest, state: ServiceStatus{Entries: []ServiceEntry{}}, advisory: advisory}
	if err := services.append(serviceEvent{Binding: &binding}); err != nil {
		return ServiceStatus{}, err
	}
	next := ownState(host.state)
	next.Services = &binding
	if err := host.save(next, "services-bound"); err != nil {
		return ServiceStatus{}, err
	}
	host.services.Store(services)
	installed = true
	return services.snapshot(), nil
}

func (host *Host) restoreServices(directory string) error {
	if host.state.Services == nil {
		for _, name := range []string{"services.jsonl", "services.head"} {
			if _, err := os.Stat(filepath.Join(directory, name)); err == nil || !errors.Is(err, os.ErrNotExist) {
				return ErrConflict
			}
		}
		return nil
	}
	if err := validateServiceBinding(*host.state.Services, host.state); err != nil {
		return err
	}
	services, err := readServices(filepath.Join(directory, "services.jsonl"), *host.state.Services)
	if err != nil {
		return err
	}
	if err := reconcileServices(host.state, services.state, filepath.Join(directory, "operations.jsonl")); err != nil {
		return err
	}
	// Recovery is a new admission boundary, including the older automatic
	// memory continuations in Open. No unknown or revoked work grants it.
	if services.state.Pending > 0 || services.state.Revoked {
		return ErrHeld
	}
	file, err := os.OpenFile(filepath.Join(directory, "services.jsonl"), os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	services.file = file
	host.services.Store(services)
	return nil
}

func reconcileServices(state State, status ServiceStatus, operationPath string) error {
	if state.Services == nil || len(status.Entries) > maximumServiceRecords {
		return ErrConflict
	}
	entries := map[string]ServiceEntry{}
	for _, entry := range status.Entries {
		entries[serviceKey(entry)] = entry
	}
	seen := map[string]bool{}
	for _, phase := range state.Phases[state.Services.BasePhases:] {
		for _, record := range phase.Attempts {
			identity := identityFor(phase.Plan.PhaseID, record)
			for _, operation := range []string{"advisory", "provider"} {
				key := serviceKey(ServiceEntry{Operation: operation, Identity: identity})
				entry, present := entries[key]
				if present {
					if !equalValue(entry.Identity, identity) {
						return ErrConflict
					}
					seen[key] = true
					if operation == "provider" && entry.Disposition == "acknowledged" && record.Proposal != nil {
						var answer oracle.Revelation
						if json.Unmarshal(entry.Result, &answer) != nil {
							return ErrConflict
						}
						if !record.MatchesProviderAnswer(answer.Content) {
							return ErrConflict
						}
					}
				} else if record.Phase != resident.PhasePrepared && (operation == "provider" || state.Services.Config.AdvisoryCalls > 0) {
					return ErrConflict
				}
			}
		}
		identity := ServiceIdentity{RunID: state.RunID, PhaseID: phase.Plan.PhaseID, RequestID: phase.Plan.PhaseID}
		key := serviceKey(ServiceEntry{Operation: "phase", Identity: identity})
		if entry, present := entries[key]; present {
			if !equalValue(entry.Identity, identity) {
				return ErrConflict
			}
			if entry.Disposition == "acknowledged" {
				if phase.Status != PhaseComplete || phase.Completion == nil {
					return ErrConflict
				}
				var receipt HistoryMark
				if json.Unmarshal(entry.Result, &receipt) != nil || !equalBytesValue(receipt, entry.Result) {
					return ErrConflict
				}
				expected := HistoryMark{Count: phase.Completion.HistoryCount, Digest: phase.Completion.HistoryDigest, LastEventID: phase.Completion.LastEventID}
				if receipt != expected {
					return ErrConflict
				}
			}
			seen[key] = true
		} else if phase.Completion != nil {
			return ErrConflict
		}
	}
	if err := reconcileServiceMemory(state, status, seen, operationPath); err != nil {
		return err
	}
	for key := range entries {
		if !seen[key] {
			return ErrConflict
		}
	}
	_, err := workServiceUsage(state, status)
	return err
}

func reconcileServiceMemory(state State, status ServiceStatus, seen map[string]bool, operationPath string) error {
	type publication struct {
		entry    ServiceEntry
		position int
	}
	wanted := map[uint64]publication{}
	memoryEntries := map[string]bool{}
	for _, entry := range status.Entries {
		if entry.Operation != "memory" {
			continue
		}
		identity := ServiceIdentity{RunID: state.RunID, PhaseID: entry.Identity.RequestID, RequestID: entry.Identity.RequestID}
		if !equalValue(entry.Identity, identity) {
			return ErrConflict
		}
		pending := state.Correction != nil && state.Correction.RecordID == identity.RequestID
		published := false
		position := -1
		for index, record := range state.Memory.Records {
			if record.Kind == "correction" && record.RecordID == identity.RequestID {
				position = index
				published = position < len(state.Memory.Acks) && state.Memory.Acks[position].RecordID == record.RecordID && state.Memory.Acks[position].StoreRevision > state.Services.BeforeRevision
				break
			}
		}
		if !pending && !published {
			return ErrConflict
		}
		if entry.Disposition == "acknowledged" {
			// An intent, including one with its record already appended, does
			// not acknowledge the original correction-complete checkpoint.
			if pending || !published {
				return ErrConflict
			}
			revision := state.Memory.Acks[position].StoreRevision
			if _, duplicate := wanted[revision]; duplicate {
				return ErrConflict
			}
			wanted[revision] = publication{entry: entry, position: position}
		}
		memoryEntries[identity.RequestID] = true
		seen[serviceKey(entry)] = true
	}
	if err := requireServiceMemoryEntries(state, memoryEntries); err != nil {
		return err
	}
	if len(wanted) == 0 {
		return nil
	}
	if validateMemoryState(state) != nil {
		return ErrConflict
	}
	matched := 0
	// Service order is mutable operational evidence. Bind the return mark to
	// the original correction append revision in the independent operation
	// carrier, using the same complete reader as Open and inspection.
	loaded, _, _, err := loadStoreReadOnlyV2Projection(operationPath, func(cut State) error {
		publication, present := wanted[cut.Revision]
		if !present {
			return nil
		}
		position := publication.position
		if !equalValue(cut.Services, state.Services) || cut.RunID != state.RunID || cut.Scripture != state.Scripture || cut.ConfigDigest != state.ConfigDigest || validateMemoryState(cut) != nil {
			return ErrConflict
		}
		if position != len(cut.Memory.Records)-1 || cut.Memory.Acks[position] != state.Memory.Acks[position] || !equalValue(cut.Memory.Records[position], state.Memory.Records[position]) || cut.Correction == nil || cut.Correction.RecordID != publication.entry.Identity.RequestID {
			return ErrConflict
		}
		var before HistoryMark
		if len(cut.Phases) > 0 {
			phase := cut.Phases[len(cut.Phases)-1]
			if phase.Status != PhaseComplete || phase.Completion == nil {
				return ErrConflict
			}
			before = HistoryMark{Count: phase.Completion.HistoryCount, Digest: phase.Completion.HistoryDigest, LastEventID: phase.Completion.LastEventID}
		} else if len(cut.Boundaries) > 0 && cut.Boundaries[len(cut.Boundaries)-1].After != nil {
			before = *cut.Boundaries[len(cut.Boundaries)-1].After
		} else {
			return ErrConflict
		}
		var receipt HistoryMark
		if json.Unmarshal(publication.entry.Result, &receipt) != nil || !equalBytesValue(receipt, publication.entry.Result) || receipt != before {
			return ErrConflict
		}
		matched++
		return nil
	})
	if err != nil || matched != len(wanted) || !equalValue(loaded, state) {
		return ErrConflict
	}
	return nil
}

// Original pending and post-binding published corrections require service
// evidence even when no memory entry survives in the service carrier. Completed
// corrections predating the binding legitimately have no service entry.
func requireServiceMemoryEntries(state State, entries map[string]bool) error {
	if state.Correction != nil && !entries[state.Correction.RecordID] {
		return ErrConflict
	}
	for position, record := range state.Memory.Records {
		if record.Kind != "correction" {
			continue
		}
		if position >= len(state.Memory.Acks) || state.Memory.Acks[position].RecordID != record.RecordID {
			return ErrConflict
		}
		if state.Memory.Acks[position].StoreRevision > state.Services.BeforeRevision && !entries[record.RecordID] {
			return ErrConflict
		}
	}
	return nil
}

func serviceBindingStep(previous, next State) error {
	if previous.Services != nil && !equalValue(previous.Services, next.Services) {
		return ErrConflict
	}
	if next.Services != nil {
		if err := validateServiceBinding(*next.Services, next); err != nil {
			return err
		}
		if previous.Services == nil && (next.Services.BeforeRevision != previous.Revision || previous.Correction != nil || next.Correction != nil) {
			return ErrConflict
		}
	}
	return workAuthorityStep(previous, next)
}

func (services *operatingServices) snapshot() ServiceStatus {
	services.mutex.Lock()
	defer services.mutex.Unlock()
	return owned(services.state)
}

// ServiceStatus is independent of the phase/effect mutex and remains available
// while advisory or provider work is stalled. Entered/unknown work stays charged.
func (host *Host) ServiceStatus() (ServiceStatus, error) {
	services := host.services.Load()
	if services == nil {
		return ServiceStatus{}, ErrNotFound
	}
	return services.snapshot(), nil
}

// RevokeServices durably fences new entries. It does not cancel callbacks,
// observe process death, undo entered effects or clear an unknown liability.
func (host *Host) RevokeServices(reason string) (ServiceStatus, error) {
	services := host.services.Load()
	if services == nil || reason == "" || len(reason) > 256 {
		return ServiceStatus{}, ErrInvalid
	}
	services.mutex.Lock()
	defer services.mutex.Unlock()
	if services.state.Revoked {
		return owned(services.state), nil
	}
	if err := services.append(serviceEvent{Revoke: reason}); err != nil {
		return owned(services.state), err
	}
	return owned(services.state), nil
}

func (services *operatingServices) enter(operation string, identity ServiceIdentity) error {
	services.mutex.Lock()
	defer services.mutex.Unlock()
	entry := ServiceEntry{Operation: operation, Identity: identity, Disposition: "entered"}
	// The check and durable entry share one lock with revocation.
	if services.state.Revoked {
		return ErrHeld
	}
	for _, existing := range services.state.Entries {
		if serviceKey(existing) == serviceKey(entry) {
			return ErrUnknown
		}
	}
	return services.append(serviceEvent{Entry: &entry})
}

func (services *operatingServices) finish(operation string, identity ServiceIdentity, result any, failure error) error {
	services.mutex.Lock()
	defer services.mutex.Unlock()
	raw, err := json.Marshal(result)
	if err != nil || len(raw) > maximumServiceResult {
		failure = ErrHeld
		raw = nil
	} else if !readableInStatus(raw) {
		// Kept like an oversized result: charged, unknown and not stored.
		failure = errors.Join(failure, fmt.Errorf("%w: %s result evidence nests too deeply to be read back", ErrHeld, operation))
		raw = nil
	}
	disposition := "acknowledged"
	if failure != nil {
		disposition = "unknown"
	}
	entry := ServiceEntry{Operation: operation, Identity: identity, Disposition: disposition, Result: raw}
	return errors.Join(failure, services.append(serviceEvent{Entry: &entry}))
}

// The status holds a result deeper than the journal line does, and the next
// append and every ServiceStatus call copy the whole status.
func readableInStatus(result json.RawMessage) bool {
	raw, err := json.Marshal(ServiceStatus{Entries: []ServiceEntry{{Result: result}}})
	return err == nil && json.Valid(raw)
}

func identityFor(phase string, record resident.Record) ServiceIdentity {
	return ServiceIdentity{RunID: record.RunID, PhaseID: phase, RequestID: record.Request.RequestID, SelfID: record.Request.SelfID, PrayerID: record.Request.PrayerID, InputHash: record.InputHash}
}

// advisoryBoundaryCancellation is a safe stop after a new advisory
// acknowledgement, before the attempt enters Propose.
type advisoryBoundaryCancellation struct{ cause error }

func (err advisoryBoundaryCancellation) Error() string { return err.cause.Error() }
func (err advisoryBoundaryCancellation) Unwrap() error { return err.cause }

func (host *Host) advisoryBoundary(ctx context.Context, phase string, record resident.Record) error {
	services := host.services.Load()
	if services == nil || services.binding.Config.AdvisoryCalls == 0 {
		return nil
	}
	identity := identityFor(phase, record)
	services.mutex.Lock()
	advisory := services.advisory
	for _, entry := range services.state.Entries {
		if entry.Operation == "advisory" && entry.Identity.RequestID == identity.RequestID {
			services.mutex.Unlock()
			if !equalValue(entry.Identity, identity) || entry.Disposition != "acknowledged" {
				return ErrUnknown
			}
			return nil
		}
	}
	services.mutex.Unlock()
	if advisory == nil {
		return fmt.Errorf("%w: advisory backend is unavailable", ErrHeld)
	}
	if err := services.enter("advisory", identity); err != nil {
		return err
	}
	// The separate phase mutex retains roster serialization while callbacks can
	// read Snapshot/HistoryMark. RevokeServices/ServiceStatus use their own lock;
	// reentrant RunPhase/Close explicitly refuse the occupied phase boundary.
	host.mutex.Unlock()
	advisoryStarted := time.Now()
	result, err := invokeAdvisory(ctx, advisory, owned(record))
	host.mutex.Lock()
	host.measuredAttempt(diagnostics.OperationAdvisory, phase, record, advisoryStarted, err != nil)
	if finishErr := services.finish("advisory", identity, result, err); finishErr != nil {
		return finishErr
	}
	if err := host.check(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return advisoryBoundaryCancellation{cause: err}
	}
	return nil
}

func invokeAdvisory(ctx context.Context, advisory Advisory, record resident.Record) (result AdvisoryResult, err error) {
	defer func() {
		if recover() != nil {
			err = ErrUnknown
		}
	}()
	return advisory.Prepare(ctx, record)
}

type serviceProvider struct {
	oracle.Oracle
	services *operatingServices
	identity ServiceIdentity
}

func (provider serviceProvider) Commune(ctx context.Context, petition *oracle.Petition) (*oracle.Revelation, error) {
	if err := provider.services.enter("provider", provider.identity); err != nil {
		return nil, err
	}
	answer, err := provider.Oracle.Commune(ctx, petition)
	finishErr := provider.services.finish("provider", provider.identity, answer, err)
	return answer, errors.Join(err, finishErr)
}

func (host *Host) beginServiceEffect(operation, request string) (func(error) error, error) {
	services := host.services.Load()
	if services == nil {
		return func(err error) error { return err }, nil
	}
	identity := ServiceIdentity{RunID: host.state.RunID, PhaseID: request, RequestID: request}
	if err := services.enter(operation, identity); err != nil {
		return nil, err
	}
	return func(err error) error {
		return services.finish(operation, identity, host.historyMarkLocked(), err)
	}, nil
}
