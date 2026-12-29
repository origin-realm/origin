package supervision

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

const WorkVersion uint32 = 1

// ResidentWork is authored independently of retained experience. The Host
// selects eligible memory only when a phase freezes its actual requests.
type ResidentWork struct {
	SelfID          spec.SelfID       `json:"self_id"`
	Task            Task              `json:"task"`
	Choices         []resident.Choice `json:"choices"`
	SelectionLimits SelectionLimits   `json:"selection_limits"`
}

type GrantRequest struct {
	Version                     uint32         `json:"version"`
	RequestID                   string         `json:"request_id"`
	RunID                       spec.RunID     `json:"run_id"`
	Scripture                   spec.Hash      `json:"scripture"`
	ExpectedOperationalRevision uint64         `json:"expected_operational_revision"`
	ExpectedServiceRevision     uint64         `json:"expected_service_revision"`
	ExpectedHistoryMark         HistoryMark    `json:"expected_history_mark"`
	Work                        []ResidentWork `json:"work"`
	PhaseAllowance              int            `json:"phase_allowance"`
}

type GrantStanding struct {
	SelfID        spec.SelfID        `json:"self_id"`
	IncarnationID spec.IncarnationID `json:"incarnation_id"`
	MindEpochID   spec.MindEpochID   `json:"mind_epoch_id"`
}

type GrantReceipt struct {
	Version                     uint32      `json:"version"`
	ReceiptID                   string      `json:"receipt_id"`
	RequestID                   string      `json:"request_id"`
	RequestDigest               spec.Hash   `json:"request_digest"`
	GrantID                     string      `json:"grant_id"`
	GrantDigest                 spec.Hash   `json:"grant_digest"`
	AcceptedOperationalRevision uint64      `json:"accepted_operational_revision"`
	AcceptedServiceRevision     uint64      `json:"accepted_service_revision"`
	AcceptedHistoryMark         HistoryMark `json:"accepted_history_mark"`
}

type WorkGrant struct {
	Version                     uint32          `json:"version"`
	Request                     GrantRequest    `json:"request"`
	RequestDigest               spec.Hash       `json:"request_digest"`
	GrantID                     string          `json:"grant_id"`
	PriorGrantDigest            spec.Hash       `json:"prior_grant_digest"`
	GrantDigest                 spec.Hash       `json:"grant_digest"`
	AcceptedOperationalRevision uint64          `json:"accepted_operational_revision"`
	AcceptedServiceRevision     uint64          `json:"accepted_service_revision"`
	AcceptedHistoryMark         HistoryMark     `json:"accepted_history_mark"`
	Standing                    []GrantStanding `json:"standing"`
	ProviderReservation         uint64          `json:"provider_reservation"`
	AdvisoryReservation         uint64          `json:"advisory_reservation"`
	Receipt                     GrantReceipt    `json:"receipt"`
}

// RawMessage is semantic JSON to the canonical encoder and is compacted by
// encoding/json. Grant identity instead binds the complete typed request with
// its original raw bytes. This one private representation also owns and stores
// those bytes; it does not change the public GrantRequest transport.
type workRequestValue struct {
	Version                     uint32              `json:"version"`
	RequestID                   string              `json:"request_id"`
	RunID                       spec.RunID          `json:"run_id"`
	Scripture                   spec.Hash           `json:"scripture"`
	ExpectedOperationalRevision uint64              `json:"expected_operational_revision"`
	ExpectedServiceRevision     uint64              `json:"expected_service_revision"`
	ExpectedHistoryMark         HistoryMark         `json:"expected_history_mark"`
	Work                        []workResidentValue `json:"work"`
	PhaseAllowance              int                 `json:"phase_allowance"`
}

type workResidentValue struct {
	SelfID          spec.SelfID       `json:"self_id"`
	Task            workTaskValue     `json:"task"`
	Choices         []workChoiceValue `json:"choices"`
	SelectionLimits SelectionLimits   `json:"selection_limits"`
}

type workTaskValue struct {
	Name     string `json:"name"`
	Material []byte `json:"material"`
}

type workChoiceValue struct {
	ID          string      `json:"id"`
	Description string      `json:"description"`
	VerbID      spec.VerbID `json:"verb_id"`
	Targets     []string    `json:"targets"`
	Payload     []byte      `json:"payload"`
}

func workRequestValueOf(request GrantRequest) workRequestValue {
	value := workRequestValue{
		Version: request.Version, RequestID: request.RequestID, RunID: request.RunID, Scripture: request.Scripture,
		ExpectedOperationalRevision: request.ExpectedOperationalRevision, ExpectedServiceRevision: request.ExpectedServiceRevision,
		ExpectedHistoryMark: request.ExpectedHistoryMark, PhaseAllowance: request.PhaseAllowance,
	}
	if request.Work != nil {
		value.Work = make([]workResidentValue, len(request.Work))
	}
	for index, work := range request.Work {
		member := workResidentValue{SelfID: work.SelfID, Task: workTaskValue{work.Task.Name, slices.Clone([]byte(work.Task.Material))}, SelectionLimits: work.SelectionLimits}
		if work.Choices != nil {
			member.Choices = make([]workChoiceValue, len(work.Choices))
		}
		for position, choice := range work.Choices {
			member.Choices[position] = workChoiceValue{choice.ID, choice.Description, choice.VerbID, slices.Clone(choice.Targets), slices.Clone([]byte(choice.Payload))}
		}
		value.Work[index] = member
	}
	return value
}

func (value workRequestValue) request() GrantRequest {
	request := GrantRequest{
		Version: value.Version, RequestID: value.RequestID, RunID: value.RunID, Scripture: value.Scripture,
		ExpectedOperationalRevision: value.ExpectedOperationalRevision, ExpectedServiceRevision: value.ExpectedServiceRevision,
		ExpectedHistoryMark: value.ExpectedHistoryMark, PhaseAllowance: value.PhaseAllowance,
	}
	if value.Work != nil {
		request.Work = make([]ResidentWork, len(value.Work))
	}
	for index, work := range value.Work {
		member := ResidentWork{SelfID: work.SelfID, Task: Task{work.Task.Name, slices.Clone(work.Task.Material)}, SelectionLimits: work.SelectionLimits}
		if work.Choices != nil {
			member.Choices = make([]resident.Choice, len(work.Choices))
		}
		for position, choice := range work.Choices {
			member.Choices[position] = resident.Choice{ID: choice.ID, Description: choice.Description, VerbID: choice.VerbID, Targets: slices.Clone(choice.Targets), Payload: slices.Clone(choice.Payload)}
		}
		request.Work[index] = member
	}
	return request
}

// The alias retains every grant field, while the explicit request shadows the
// embedded RawMessage carrier. There is no second stored request to reconcile.
type workGrantFields WorkGrant
type workGrantWire struct {
	*workGrantFields
	Request workRequestValue `json:"request"`
}

func (grant WorkGrant) MarshalJSON() ([]byte, error) {
	return json.Marshal(workGrantWire{(*workGrantFields)(&grant), workRequestValueOf(grant.Request)})
}

func (grant *WorkGrant) UnmarshalJSON(raw []byte) error {
	var fields workGrantFields
	wire := workGrantWire{workGrantFields: &fields}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&wire); err != nil {
		return fmt.Errorf("%w: malformed work grant: %v", ErrConflict, err)
	}
	// Re-encoding also refuses duplicate or missing fields, case aliases and
	// alternate byte encodings, even when encoding/json would accept them.
	var compact bytes.Buffer
	encoded, err := json.Marshal(wire)
	if err != nil || json.Compact(&compact, raw) != nil || !bytes.Equal(encoded, compact.Bytes()) {
		return fmt.Errorf("%w: non-exact work grant carrier", ErrConflict)
	}
	decoded := WorkGrant(fields)
	decoded.Request = wire.Request.request()
	if err := validateGrantRequest(decoded.Request); err != nil {
		return err
	}
	sealed, err := sealWorkGrant(decoded)
	if err != nil || !sameWorkValue(sealed, decoded) {
		return fmt.Errorf("%w: work grant or receipt seal", ErrConflict)
	}
	*grant = decoded
	return nil
}

// WorkAuthority is append-only. Consumption and liability are reconstructed
// from phases and the existing service carrier, never from remaining counters.
type WorkAuthority struct {
	Version           uint32      `json:"version"`
	EnabledAtRevision uint64      `json:"enabled_at_revision"`
	Grants            []WorkGrant `json:"grants"`
}

type GrantView struct {
	GrantID                     string      `json:"grant_id"`
	GrantDigest                 spec.Hash   `json:"grant_digest"`
	AcceptedOperationalRevision uint64      `json:"accepted_operational_revision"`
	AcceptedServiceRevision     uint64      `json:"accepted_service_revision"`
	AcceptedHistoryMark         HistoryMark `json:"accepted_history_mark"`
	ProviderReservation         uint64      `json:"provider_reservation"`
	AdvisoryReservation         uint64      `json:"advisory_reservation"`
	ProviderEntered             uint64      `json:"provider_entered"`
	AdvisoryEntered             uint64      `json:"advisory_entered"`
	BoundPhases                 int         `json:"bound_phases"`
	CompletedPhases             int         `json:"completed_phases"`
	RemainingPhases             int         `json:"remaining_phases"`
	Disposition                 string      `json:"disposition"`
}

type WorkStatus struct {
	Version           uint32      `json:"version"`
	EnabledAtRevision uint64      `json:"enabled_at_revision"`
	CurrentGrantDone  bool        `json:"current_grant_done"`
	Grants            []GrantView `json:"grants"`
}

func workDigest(domain string, value any) (spec.Hash, error) {
	return spec.CanonicalDigest(struct {
		Domain string `json:"domain"`
		Value  any    `json:"value"`
	}{domain, value})
}

func validateGrantRequest(request GrantRequest) error {
	if request.Version != WorkVersion || request.RequestID == "" || len(request.RequestID) > 128 || !utf8.ValidString(request.RequestID) || request.RunID == "" || request.Scripture == "" || request.ExpectedOperationalRevision == 0 || request.ExpectedOperationalRevision == ^uint64(0) || request.ExpectedServiceRevision == 0 || request.ExpectedHistoryMark.Count < 1 || request.ExpectedHistoryMark.Digest == "" || request.ExpectedHistoryMark.LastEventID == "" || len(request.Work) != 2 || request.PhaseAllowance < 1 || request.PhaseAllowance > MaximumPhases {
		return fmt.Errorf("%w: work request shape", ErrInvalid)
	}
	for index, work := range request.Work {
		if work.SelectionLimits.Projection == MemoryProjectionV2 {
			return fmt.Errorf("%w: own verdicts require a declared choice seat", ErrInvalid)
		}
		if work.SelfID == "" || (index == 1 && work.SelfID == request.Work[0].SelfID) {
			return fmt.Errorf("%w: work request roster", ErrInvalid)
		}
		if err := validateResidentWork(ResidentConfig{SelfID: work.SelfID, Task: work.Task, Choices: work.Choices, Limits: work.SelectionLimits}); err != nil {
			return err
		}
		for _, choice := range work.Choices {
			if choice.Payload != nil && len(choice.Payload) == 0 {
				return fmt.Errorf("%w: empty work choice JSON", ErrInvalid)
			}
		}
	}
	// Exact byte hashing must not bypass the existing semantic JSON refusals.
	if _, err := workDigest("origin-host-work-request/1", request); err != nil {
		return fmt.Errorf("%w: work request JSON: %v", ErrInvalid, err)
	}
	return nil
}

func sealWorkGrant(grant WorkGrant) (WorkGrant, error) {
	var err error
	grant.RequestDigest, err = workDigest("origin-host-work-request/1", workRequestValueOf(grant.Request))
	if err != nil {
		return WorkGrant{}, err
	}
	identity, err := workDigest("origin-host-work-grant-id/1", struct {
		RunID         spec.RunID  `json:"run_id"`
		Scripture     spec.Hash   `json:"scripture"`
		RequestDigest spec.Hash   `json:"request_digest"`
		Revision      uint64      `json:"accepted_operational_revision"`
		History       HistoryMark `json:"accepted_history_mark"`
		Prior         spec.Hash   `json:"prior_grant_digest"`
	}{grant.Request.RunID, grant.Request.Scripture, grant.RequestDigest, grant.AcceptedOperationalRevision, grant.AcceptedHistoryMark, grant.PriorGrantDigest})
	if err != nil {
		return WorkGrant{}, err
	}
	grant.GrantID = string(identity)
	grant.GrantDigest, grant.Receipt = "", GrantReceipt{}
	grant.GrantDigest, err = workDigest("origin-host-work-grant/1", grant)
	if err != nil {
		return WorkGrant{}, err
	}
	receipt := GrantReceipt{Version: WorkVersion, RequestID: grant.Request.RequestID, RequestDigest: grant.RequestDigest, GrantID: grant.GrantID, GrantDigest: grant.GrantDigest, AcceptedOperationalRevision: grant.AcceptedOperationalRevision, AcceptedServiceRevision: grant.AcceptedServiceRevision, AcceptedHistoryMark: grant.AcceptedHistoryMark}
	receiptID, err := workDigest("origin-host-work-receipt/1", receipt)
	if err != nil {
		return WorkGrant{}, err
	}
	receipt.ReceiptID = string(receiptID)
	grant.Receipt = receipt
	return grant, nil
}

// Carrier equality includes the lossless WorkGrant representation. Public
// GrantRequest values must be projected before this comparison.
func sameWorkValue(left, right any) bool {
	a, err := json.Marshal(left)
	if err != nil {
		return false
	}
	b, err := json.Marshal(right)
	return err == nil && bytes.Equal(a, b)
}

func workPlanFields(plan PhasePlan) bool {
	return plan.GrantID != "" || plan.GrantDigest != "" || plan.GrantPhase != 0
}

func validateWorkAuthority(state State) (*WorkStatus, error) {
	authority := state.WorkAuthority
	if authority == nil {
		for _, phase := range state.Phases {
			if workPlanFields(phase.Plan) {
				return nil, fmt.Errorf("%w: orphan work plan", ErrConflict)
			}
		}
		return nil, nil
	}
	if state.Config.PopulationVersion != 0 {
		return nil, fmt.Errorf("%w: the static population profile admits no work authority", ErrConflict)
	}
	if authority.Version != WorkVersion || authority.EnabledAtRevision == 0 || authority.EnabledAtRevision > state.Revision || len(authority.Grants) == 0 || len(authority.Grants) > MaximumPhases || state.Services == nil || len(state.Config.Residents) != 2 {
		return nil, fmt.Errorf("%w: unsupported or incomplete work authority", ErrConflict)
	}
	view := &WorkStatus{Version: WorkVersion, EnabledAtRevision: authority.EnabledAtRevision, Grants: []GrantView{}}
	prior := spec.ZeroDigest
	keys, identities := map[string]bool{}, map[string]int{}
	var revision uint64
	for index, grant := range authority.Grants {
		request := grant.Request
		if validateGrantRequest(request) != nil || grant.Version != WorkVersion || request.RunID != state.RunID || request.Scripture != state.Scripture || keys[request.RequestID] || grant.PriorGrantDigest != prior || grant.AcceptedOperationalRevision != request.ExpectedOperationalRevision+1 || grant.AcceptedOperationalRevision <= revision || grant.AcceptedOperationalRevision > state.Revision || grant.AcceptedServiceRevision != request.ExpectedServiceRevision || grant.AcceptedHistoryMark != request.ExpectedHistoryMark || len(grant.Standing) != 2 || grant.ProviderReservation != uint64(2*request.PhaseAllowance) {
			return nil, fmt.Errorf("%w: work grant correspondence", ErrConflict)
		}
		if index == 0 && authority.EnabledAtRevision != grant.AcceptedOperationalRevision {
			return nil, ErrConflict
		}
		advisory := uint64(0)
		if state.Services.Config.AdvisoryCalls > 0 {
			advisory = grant.ProviderReservation
		}
		if grant.AdvisoryReservation != advisory {
			return nil, ErrConflict
		}
		for member, standing := range grant.Standing {
			if standing.SelfID != state.Config.Residents[member].SelfID || request.Work[member].SelfID != standing.SelfID || standing.IncarnationID == "" || standing.MindEpochID == "" {
				return nil, ErrConflict
			}
		}
		sealed, err := sealWorkGrant(grant)
		if err != nil || !sameWorkValue(sealed, grant) {
			return nil, fmt.Errorf("%w: work grant or receipt seal", ErrConflict)
		}
		keys[request.RequestID], identities[grant.GrantID] = true, index
		prior, revision = grant.GrantDigest, grant.AcceptedOperationalRevision
		view.Grants = append(view.Grants, GrantView{GrantID: grant.GrantID, GrantDigest: grant.GrantDigest, AcceptedOperationalRevision: grant.AcceptedOperationalRevision, AcceptedServiceRevision: grant.AcceptedServiceRevision, AcceptedHistoryMark: grant.AcceptedHistoryMark, ProviderReservation: grant.ProviderReservation, AdvisoryReservation: grant.AdvisoryReservation, RemainingPhases: request.PhaseAllowance, Disposition: "granted"})
	}
	legacy, lastGrant := 0, -1
	for phaseIndex, phase := range state.Phases {
		plan := phase.Plan
		if !workPlanFields(plan) {
			if lastGrant >= 0 || phase.Status != PhaseComplete || phase.Completion == nil || phase.Completion.HistoryCount > authority.Grants[0].AcceptedHistoryMark.Count {
				return nil, fmt.Errorf("%w: legacy phase after work activation", ErrConflict)
			}
			legacy++
			continue
		}
		index, present := identities[plan.GrantID]
		if !present || index < lastGrant || index > lastGrant+1 || plan.PhaseID != fmt.Sprintf("phase-%04d", phaseIndex+1) {
			return nil, fmt.Errorf("%w: orphan or reordered work phase", ErrConflict)
		}
		grant, progress := authority.Grants[index], &view.Grants[index]
		if plan.GrantDigest != grant.GrantDigest || plan.GrantPhase != progress.BoundPhases+1 || plan.GrantPhase > grant.Request.PhaseAllowance || plan.PreHistoryCount < grant.AcceptedHistoryMark.Count || (plan.GrantPhase == 1 && (plan.PreHistoryCount != grant.AcceptedHistoryMark.Count || plan.PreHistoryDigest != grant.AcceptedHistoryMark.Digest)) {
			return nil, fmt.Errorf("%w: work phase ordinal or cut", ErrConflict)
		}
		if err := validateWorkPlan(grant, plan); err != nil {
			return nil, err
		}
		progress.BoundPhases++
		progress.Disposition = "active"
		if phase.Status == PhaseComplete && phase.Completion != nil {
			progress.CompletedPhases++
			progress.RemainingPhases--
		}
		if phase.Status == PhaseHeld || phase.Hold != nil {
			progress.Disposition = "held"
		}
		lastGrant = index
	}
	reservedPhases := legacy
	for index := range view.Grants {
		progress := &view.Grants[index]
		reservedPhases += authority.Grants[index].Request.PhaseAllowance
		if progress.RemainingPhases == 0 {
			progress.Disposition = "complete"
		}
		if index < len(view.Grants)-1 && progress.RemainingPhases != 0 {
			return nil, fmt.Errorf("%w: multiple unfinished work grants", ErrConflict)
		}
	}
	if legacy == 0 || reservedPhases > state.Config.PhaseLimit {
		return nil, fmt.Errorf("%w: work phase capacity", ErrConflict)
	}
	view.CurrentGrantDone = view.Grants[len(view.Grants)-1].RemainingPhases == 0
	return view, nil
}

func validateWorkPlan(grant WorkGrant, plan PhasePlan) error {
	if len(plan.Requests) != 2 || len(plan.Roster) != 2 {
		return ErrConflict
	}
	for index, request := range plan.Requests {
		work, standing := grant.Request.Work[index], grant.Standing[index]
		identity := fmt.Sprintf("%s-member-%d", plan.PhaseID, index+1)
		if request.RequestID != identity || plan.Roster[index] != identity || request.PrayerID != spec.PrayerID("prayer."+identity) || request.SelfID != standing.SelfID || request.IncarnationID != standing.IncarnationID || request.MindEpochID != standing.MindEpochID || len(request.CausalParents) != 0 {
			return ErrConflict
		}
		choices := owned(work.Choices)
		for position := range choices {
			if len(choices[position].Targets) == 0 {
				choices[position].Targets = nil
			}
		}
		var instruction instructionDocument
		decoder := json.NewDecoder(bytes.NewBufferString(request.Instruction))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&instruction) != nil || !sameWorkValue(instruction.Task, work.Task) || !sameWorkValue(request.Choices, choices) {
			return fmt.Errorf("%w: phase does not contain its granted work", ErrConflict)
		}
		raw, err := spec.CanonicalBytes(instruction)
		if err != nil || string(raw) != request.Instruction {
			return ErrConflict
		}
	}
	return nil
}

func completeWorkMark(state State) (HistoryMark, error) {
	if len(state.Phases) == 0 || state.Correction != nil {
		return HistoryMark{}, ErrHeld
	}
	for _, phase := range state.Phases {
		if phase.Status != PhaseComplete || phase.Completion == nil || phase.Hold != nil {
			return HistoryMark{}, ErrHeld
		}
	}
	completion := state.Phases[len(state.Phases)-1].Completion
	return HistoryMark{Count: completion.HistoryCount, Digest: completion.HistoryDigest, LastEventID: completion.LastEventID}, nil
}

func workAuthorityStep(previous, next State) error {
	view, err := validateWorkAuthority(next)
	if err != nil {
		return err
	}
	if previous.WorkAuthority == nil && next.WorkAuthority == nil {
		return nil
	}
	if previous.Revision > 0 && (previous.RunID != next.RunID || previous.Scripture != next.Scripture || previous.ConfigDigest != next.ConfigDigest || !sameWorkValue(previous.Config, next.Config)) {
		return fmt.Errorf("%w: work changed pinned installation", ErrConflict)
	}
	if next.WorkAuthority == nil {
		return fmt.Errorf("%w: removed work authority", ErrConflict)
	}
	priorCount := 0
	if previous.WorkAuthority != nil {
		priorCount = len(previous.WorkAuthority.Grants)
		if previous.WorkAuthority.Version != next.WorkAuthority.Version || previous.WorkAuthority.EnabledAtRevision != next.WorkAuthority.EnabledAtRevision || len(next.WorkAuthority.Grants) < priorCount || !sameWorkValue(previous.WorkAuthority.Grants, next.WorkAuthority.Grants[:priorCount]) {
			return fmt.Errorf("%w: changed admitted work", ErrConflict)
		}
	}
	if len(next.WorkAuthority.Grants) == priorCount+1 {
		grant := next.WorkAuthority.Grants[priorCount]
		mark, err := completeWorkMark(previous)
		if err != nil || previous.Services == nil || grant.Request.ExpectedOperationalRevision != previous.Revision || grant.AcceptedOperationalRevision != next.Revision || grant.AcceptedHistoryMark != mark {
			return fmt.Errorf("%w: work admission cut", ErrConflict)
		}
		unchanged := next
		unchanged.WorkAuthority, unchanged.Revision = previous.WorkAuthority, previous.Revision
		if !sameWorkValue(unchanged, previous) {
			return fmt.Errorf("%w: work admission changed existing state", ErrConflict)
		}
		return nil
	}
	if len(next.WorkAuthority.Grants) != priorCount || len(next.Phases) < len(previous.Phases) || len(next.Phases) > len(previous.Phases)+1 {
		return ErrConflict
	}
	for index, phase := range previous.Phases {
		if !sameWorkValue(phase.Plan, next.Phases[index].Plan) || ((index < len(previous.Phases)-1 || phase.Status == PhaseComplete) && !sameWorkValue(phase, next.Phases[index])) {
			return fmt.Errorf("%w: rewritten work phase", ErrConflict)
		}
	}
	if len(next.Phases) > len(previous.Phases) {
		plan := next.Phases[len(next.Phases)-1].Plan
		mark, err := completeWorkMark(previous)
		if err != nil || plan.PreHistoryCount != mark.Count || plan.PreHistoryDigest != mark.Digest {
			return fmt.Errorf("%w: work planning lacks a complete prior cut", ErrConflict)
		}
		last := len(view.Grants) - 1
		if plan.GrantID != view.Grants[last].GrantID {
			return fmt.Errorf("%w: new phase lacks current grant", ErrConflict)
		}
		unchanged := next
		unchanged.Phases, unchanged.Revision = previous.Phases, previous.Revision
		if !sameWorkValue(unchanged, previous) {
			return fmt.Errorf("%w: planning changed existing state", ErrConflict)
		}
	}
	return nil
}

func workForPlan(state State, plan PhasePlan) ([]ResidentConfig, error) {
	if !workPlanFields(plan) {
		if state.WorkAuthority != nil {
			for _, phase := range state.Phases {
				if sameWorkValue(phase.Plan, plan) && !workPlanFields(phase.Plan) {
					return owned(state.Config.Residents), nil
				}
			}
			return nil, fmt.Errorf("%w: configured work no longer authorizes a new phase", ErrHeld)
		}
		return owned(state.Config.Residents), nil
	}
	if state.WorkAuthority == nil {
		return nil, ErrConflict
	}
	for _, grant := range state.WorkAuthority.Grants {
		if grant.GrantID != plan.GrantID {
			continue
		}
		if plan.GrantDigest != grant.GrantDigest || plan.GrantPhase < 1 || plan.GrantPhase > grant.Request.PhaseAllowance {
			return nil, ErrConflict
		}
		work := make([]ResidentConfig, len(grant.Request.Work))
		for index, member := range grant.Request.Work {
			work[index] = ResidentConfig{SelfID: member.SelfID, Task: owned(member.Task), Choices: owned(member.Choices), Limits: member.SelectionLimits}
		}
		return work, nil
	}
	return nil, ErrConflict
}

func bindWorkPlan(state State, plan *PhasePlan) error {
	if state.WorkAuthority != nil && contentPhaseConfigured(state.Config, plan.PhaseID) {
		return fmt.Errorf("%w: grant authority cannot cover configured content phase %q", ErrConflict, plan.PhaseID)
	}
	view, err := validateWorkAuthority(state)
	if err != nil {
		return err
	}
	if view == nil {
		return nil
	}
	last := len(view.Grants) - 1
	progress, grant := view.Grants[last], state.WorkAuthority.Grants[last]
	if progress.BoundPhases >= grant.Request.PhaseAllowance || progress.BoundPhases != progress.CompletedPhases {
		return fmt.Errorf("%w: no unfinished grant authorizes new work", ErrHeld)
	}
	plan.GrantID, plan.GrantDigest, plan.GrantPhase = grant.GrantID, grant.GrantDigest, progress.BoundPhases+1
	return nil
}

// workFitsClock reads one moment off the head of the stone. It took the whole
// history and indexed the last element, which copied every deed on the grant
// path — 975us and 1.32 MB at 259 deeds — to read one int64. The count is still
// passed because the guard below needs it and this change does not move that
// guard: only how the head is obtained.
func workFitsClock(head chronos.AionDecree, historyLen int, clock spec.WorldClock, next spec.WorldMoment, allowance int) error {
	if allowance < 1 || historyLen < 2 {
		return ErrHeld
	}
	last := head.Event.WorldTime
	if last == ^spec.WorldMoment(0) || next != last+1 || next < clock.Start || next > clock.End || uint64(allowance-1) > uint64(clock.End-next) {
		return fmt.Errorf("%w: work exceeds unconsumed world moments", ErrHeld)
	}
	return nil
}

// refusePopulationWork keeps the pair-oriented grant arithmetic out of the
// static population profile before any lock, service entry or saved state
// change. The fixed configured work path stays supported there; the refusal
// holds even for a static roster of two.
func (host *Host) refusePopulationWork() error {
	if !host.population {
		return nil
	}
	return fmt.Errorf("%w: the static population profile issues no work grants; its fixed configured work is used directly", ErrInvalid)
}

// GrantWork appends finite authority only. It does not advance a phase or enter
// a provider, world, memory or service effect.
func (host *Host) GrantWork(request GrantRequest) (GrantReceipt, error) {
	if err := validateGrantRequest(request); err != nil {
		return GrantReceipt{}, err
	}
	if err := host.refusePopulationWork(); err != nil {
		return GrantReceipt{}, err
	}
	identity := workRequestValueOf(request)
	request = identity.request()
	digest, err := workDigest("origin-host-work-request/1", identity)
	if err != nil {
		return GrantReceipt{}, err
	}
	if !host.phaseMutex.TryLock() {
		return GrantReceipt{}, ErrHeld
	}
	defer host.phaseMutex.Unlock()
	host.mutex.Lock()
	defer host.mutex.Unlock()
	if host.closed {
		return GrantReceipt{}, ErrNotOwner
	}
	if err := host.activation.Check(); err != nil {
		return GrantReceipt{}, err
	}
	services := host.services.Load()
	if services == nil {
		return GrantReceipt{}, fmt.Errorf("%w: work requires operating services", ErrHeld)
	}
	services.mutex.Lock()
	defer services.mutex.Unlock()
	view, err := validateWorkAuthority(host.state)
	if err != nil {
		return GrantReceipt{}, err
	}
	if host.state.WorkAuthority != nil {
		for _, grant := range host.state.WorkAuthority.Grants {
			if grant.Request.RequestID != request.RequestID {
				continue
			}
			if grant.RequestDigest != digest || !sameWorkValue(workRequestValueOf(grant.Request), identity) {
				return GrantReceipt{}, fmt.Errorf("%w: work request key has different content", ErrConflict)
			}
			return owned(grant.Receipt), nil
		}
	}
	if err := host.check(); err != nil {
		return GrantReceipt{}, err
	}
	if request.RunID != host.state.RunID || request.Scripture != host.state.Scripture || request.ExpectedOperationalRevision != host.state.Revision || request.ExpectedServiceRevision != services.state.Revision || request.ExpectedHistoryMark != host.historyMarkLocked() {
		return GrantReceipt{}, fmt.Errorf("%w: stale work admission cut", ErrConflict)
	}
	if services.failed != nil || services.closed || services.state.Revoked || services.state.Pending != 0 || (view != nil && !view.CurrentGrantDone) {
		return GrantReceipt{}, ErrHeld
	}
	if _, err := completeWorkMark(host.state); err != nil {
		return GrantReceipt{}, err
	}
	if err := completedHistory(host.state, host.runtime.History()); err != nil {
		return GrantReceipt{}, err
	}
	if err := validateMemoryState(host.state); err != nil {
		return GrantReceipt{}, err
	}
	if host.disk == nil {
		return GrantReceipt{}, ErrInvalid
	}
	path := filepath.Dir(host.disk.file.Name())
	durable, err := readServices(filepath.Join(path, "services.jsonl"), services.binding)
	if err != nil || !sameWorkValue(durable.state, services.state) {
		return GrantReceipt{}, ErrConflict
	}
	if err := reconcileServices(host.state, services.state, host.disk.file.Name()); err != nil {
		return GrantReceipt{}, err
	}
	moment, err := host.runtime.NextMoment()
	if err != nil {
		return GrantReceipt{}, err
	}
	head, carved := host.runtime.HeadDeed()
	headLen := 0
	if carved {
		headLen = host.runtime.DeedCount()
	}
	if err := workFitsClock(head, headLen, host.declaration.Time.Clock, moment, request.PhaseAllowance); err != nil {
		return GrantReceipt{}, err
	}
	if request.PhaseAllowance > host.state.Config.PhaseLimit-len(host.state.Phases) {
		return GrantReceipt{}, fmt.Errorf("%w: work exceeds configured phase capacity", ErrHeld)
	}
	grant := WorkGrant{Version: WorkVersion, Request: request, PriorGrantDigest: spec.ZeroDigest, AcceptedOperationalRevision: host.state.Revision + 1, AcceptedServiceRevision: services.state.Revision, AcceptedHistoryMark: request.ExpectedHistoryMark, Standing: []GrantStanding{}, ProviderReservation: uint64(2 * request.PhaseAllowance)}
	if services.binding.Config.AdvisoryCalls > 0 {
		grant.AdvisoryReservation = grant.ProviderReservation
	}
	for index, work := range request.Work {
		if work.SelfID != host.state.Config.Residents[index].SelfID {
			return GrantReceipt{}, ErrConflict
		}
		eligibility, err := host.eligibility(work.SelfID, work.SelectionLimits)
		if err != nil {
			return GrantReceipt{}, err
		}
		grant.Standing = append(grant.Standing, GrantStanding{eligibility.SelfID, eligibility.IncarnationID, eligibility.MindEpochID})
	}
	next := ownState(host.state)
	if next.WorkAuthority == nil {
		next.WorkAuthority = &WorkAuthority{Version: WorkVersion, EnabledAtRevision: grant.AcceptedOperationalRevision, Grants: []WorkGrant{}}
	} else {
		grant.PriorGrantDigest = next.WorkAuthority.Grants[len(next.WorkAuthority.Grants)-1].GrantDigest
	}
	grant, err = sealWorkGrant(grant)
	if err != nil {
		return GrantReceipt{}, err
	}
	next.WorkAuthority.Grants = append(next.WorkAuthority.Grants, grant)
	next.Revision = grant.AcceptedOperationalRevision
	if _, err := workServiceUsage(next, services.state); err != nil {
		return GrantReceipt{}, err
	}
	if err := host.save(next, "work-granted"); err != nil {
		return GrantReceipt{}, err
	}
	return owned(grant.Receipt), nil
}

// ServiceStatus is already reconstructed by the service reader (or its durable
// append path). Its charged liability is the only base of this calculation.
func workServiceUsage(state State, status ServiceStatus) (*WorkStatus, error) {
	view, err := validateWorkAuthority(state)
	if err != nil || view == nil {
		return view, err
	}
	if status.Version != 1 || status.Revision == 0 {
		return nil, ErrConflict
	}
	phases := map[string]PhaseRecord{}
	grants := map[string]int{}
	for index, grant := range view.Grants {
		grants[grant.GrantID] = index
	}
	for _, phase := range state.Phases {
		if _, duplicate := phases[phase.Plan.PhaseID]; duplicate {
			return nil, ErrConflict
		}
		phases[phase.Plan.PhaseID] = phase
	}
	entries := map[string]ServiceEntry{}
	for _, entry := range status.Entries {
		key := serviceKey(entry)
		if _, duplicate := entries[key]; duplicate {
			return nil, fmt.Errorf("%w: duplicate service liability", ErrConflict)
		}
		entries[key] = entry
		if entry.Operation != "provider" && entry.Operation != "advisory" {
			continue
		}
		phase, present := phases[entry.Identity.PhaseID]
		if !present {
			return nil, fmt.Errorf("%w: service names absent work phase", ErrConflict)
		}
		matched := 0
		for position, record := range phase.Attempts {
			if record.Request.RequestID != entry.Identity.RequestID {
				continue
			}
			if position >= len(phase.Plan.Requests) || !sameWorkValue(record.Request, phase.Plan.Requests[position]) || !sameWorkValue(identityFor(phase.Plan.PhaseID, record), entry.Identity) {
				return nil, fmt.Errorf("%w: service differs from granted input", ErrConflict)
			}
			matched++
		}
		if matched != 1 {
			return nil, fmt.Errorf("%w: service has no unique work attempt", ErrConflict)
		}
		if !workPlanFields(phase.Plan) {
			continue
		}
		index := grants[phase.Plan.GrantID]
		if entry.Operation == "provider" {
			view.Grants[index].ProviderEntered++
		} else {
			view.Grants[index].AdvisoryEntered++
		}
	}
	providerAvailable, advisoryAvailable := state.Services.Config.ProviderCalls, state.Services.Config.AdvisoryCalls
	if status.ProviderCharged > providerAvailable || status.AdvisoryCharged > advisoryAvailable {
		return nil, ErrConflict
	}
	providerAvailable -= status.ProviderCharged
	advisoryAvailable -= status.AdvisoryCharged
	for index := range view.Grants {
		grant := &view.Grants[index]
		if grant.ProviderEntered > grant.ProviderReservation || grant.AdvisoryEntered > grant.AdvisoryReservation {
			return nil, fmt.Errorf("%w: work entered beyond reservation", ErrConflict)
		}
		providerUnentered := grant.ProviderReservation - grant.ProviderEntered
		advisoryUnentered := grant.AdvisoryReservation - grant.AdvisoryEntered
		if providerUnentered > providerAvailable || advisoryUnentered > advisoryAvailable {
			return nil, fmt.Errorf("%w: work reservations exceed fixed service capacity", ErrHeld)
		}
		providerAvailable -= providerUnentered
		advisoryAvailable -= advisoryUnentered
		if grant.RemainingPhases > 0 && (status.Pending > 0 || status.Revoked) {
			grant.Disposition = "held"
		}
	}
	return view, nil
}

// Admission cuts must contain no service for a later operation. Full service
// recovery separately validates every eventual acknowledgement and memory cut.
func workAdmissionServiceCut(state State, status ServiceStatus) error {
	if status.Pending != 0 || status.Revoked {
		return ErrHeld
	}
	if _, err := workServiceUsage(state, status); err != nil {
		return err
	}
	entries, memoryEntries := map[string]bool{}, map[string]bool{}
	for _, entry := range status.Entries {
		entries[serviceKey(entry)] = true
		if entry.Disposition != "acknowledged" {
			return ErrHeld
		}
		switch entry.Operation {
		case "provider", "advisory":
		case "phase":
			matched := false
			for _, phase := range state.Phases {
				if phase.Plan.PhaseID != entry.Identity.PhaseID {
					continue
				}
				identity := ServiceIdentity{RunID: state.RunID, PhaseID: phase.Plan.PhaseID, RequestID: phase.Plan.PhaseID}
				if phase.Status != PhaseComplete || phase.Completion == nil || !sameWorkValue(entry.Identity, identity) {
					return ErrConflict
				}
				mark := HistoryMark{Count: phase.Completion.HistoryCount, Digest: phase.Completion.HistoryDigest, LastEventID: phase.Completion.LastEventID}
				if !equalBytesValue(mark, entry.Result) {
					return ErrConflict
				}
				matched = true
			}
			if !matched {
				return ErrConflict
			}
		case "memory":
			identity := ServiceIdentity{RunID: state.RunID, PhaseID: entry.Identity.RequestID, RequestID: entry.Identity.RequestID}
			record, present := memoryByID(state.Memory.Records, entry.Identity.RequestID)
			if !present || record.Kind != "correction" || state.Correction != nil || !sameWorkValue(identity, entry.Identity) {
				return ErrConflict
			}
			memoryEntries[entry.Identity.RequestID] = true
		default:
			return ErrConflict
		}
	}
	for _, phase := range state.Phases[state.Services.BasePhases:] {
		for _, record := range phase.Attempts {
			identity := identityFor(phase.Plan.PhaseID, record)
			if !entries[serviceKey(ServiceEntry{Operation: "provider", Identity: identity})] || (state.Services.Config.AdvisoryCalls > 0 && !entries[serviceKey(ServiceEntry{Operation: "advisory", Identity: identity})]) {
				return ErrConflict
			}
		}
		identity := ServiceIdentity{RunID: state.RunID, PhaseID: phase.Plan.PhaseID, RequestID: phase.Plan.PhaseID}
		if !entries[serviceKey(ServiceEntry{Operation: "phase", Identity: identity})] {
			return ErrConflict
		}
	}
	return requireServiceMemoryEntries(state, memoryEntries)
}

// Reconstruct cognition from the first saved planning cut, not the final memory
// snapshot. This reader has no effect handles and never asks a provider again.
func validateWorkRecovery(state State, operationPath string, runtime *kernel.Runtime, declaration spec.Realm) error {
	if _, err := validateWorkAuthority(state); err != nil {
		return err
	}
	if state.WorkAuthority == nil {
		return nil
	}
	if runtime == nil {
		return ErrInvalid
	}
	for _, phase := range state.Phases {
		if !workPlanFields(phase.Plan) {
			continue
		}
		for _, record := range phase.Attempts {
			if _, err := resident.Restore(runtime, record, func(uint64, resident.Record) error { return ErrConflict }); err != nil {
				return fmt.Errorf("%w: saved work attempt: %v", ErrConflict, err)
			}
		}
	}
	servicePath := filepath.Join(filepath.Dir(operationPath), "services.jsonl")
	services, err := readServices(servicePath, *state.Services)
	if err != nil {
		return err
	}
	if err := reconcileServices(state, services.state, operationPath); err != nil {
		return err
	}
	admissions := map[uint64][]State{}
	seenPlans := map[string]bool{}
	seenGrants := 0
	history := runtime.History()
	loaded, _, _, err := loadStoreReadOnlyV2Projection(operationPath, func(cut State) error {
		if cut.WorkAuthority == nil {
			return nil
		}
		reader := &Host{state: cut, runtime: runtime, declaration: declaration}
		if len(cut.WorkAuthority.Grants) > seenGrants {
			grant := cut.WorkAuthority.Grants[seenGrants]
			if len(cut.WorkAuthority.Grants) != seenGrants+1 || grant.AcceptedOperationalRevision != cut.Revision || !matchesMark(history, grant.AcceptedHistoryMark) {
				return ErrConflict
			}
			prefix := history[:grant.AcceptedHistoryMark.Count]
			if err := completedHistory(cut, prefix); err != nil {
				return err
			}
			last := prefix[len(prefix)-1].Event.WorldTime
			if last == ^spec.WorldMoment(0) {
				return ErrHeld
			}
			if err := workFitsClock(prefix[len(prefix)-1], len(prefix), declaration.Time.Clock, last+1, grant.Request.PhaseAllowance); err != nil {
				return err
			}
			for index, work := range grant.Request.Work {
				eligibility, err := reader.eligibility(work.SelfID, work.SelectionLimits)
				if err != nil || grant.Standing[index] != (GrantStanding{eligibility.SelfID, eligibility.IncarnationID, eligibility.MindEpochID}) {
					return ErrConflict
				}
			}
			admissions[grant.AcceptedServiceRevision] = append(admissions[grant.AcceptedServiceRevision], ownState(cut))
			seenGrants++
		}
		for _, phase := range cut.Phases {
			if !workPlanFields(phase.Plan) || seenPlans[phase.Plan.PhaseID] {
				continue
			}
			requests, err := reader.requests(phase.Plan)
			if err != nil || !sameWorkValue(requests, phase.Plan.Requests) {
				return fmt.Errorf("%w: original work cognition differs", ErrConflict)
			}
			seenPlans[phase.Plan.PhaseID] = true
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !sameWorkValue(loaded, state) || seenGrants != len(state.WorkAuthority.Grants) {
		return ErrConflict
	}
	matched := 0
	reloaded, err := readServicesProjected(servicePath, *state.Services, func(status ServiceStatus) error {
		for _, cut := range admissions[status.Revision] {
			if err := workAdmissionServiceCut(cut, status); err != nil {
				return err
			}
			matched++
		}
		return nil
	})
	if err != nil {
		return err
	}
	if matched != seenGrants || !sameWorkValue(reloaded.state, services.state) {
		return ErrConflict
	}
	return nil
}

func workStandingMatches(state State, plan PhasePlan, index int, eligibility Eligibility) error {
	if !workPlanFields(plan) {
		return nil
	}
	if state.WorkAuthority == nil {
		return ErrConflict
	}
	for _, grant := range state.WorkAuthority.Grants {
		if grant.GrantID == plan.GrantID {
			if index < 0 || index >= len(grant.Standing) || grant.Standing[index] != (GrantStanding{eligibility.SelfID, eligibility.IncarnationID, eligibility.MindEpochID}) {
				return fmt.Errorf("%w: granted standing changed", ErrConflict)
			}
			return nil
		}
	}
	return ErrConflict
}

func readWorkStatus(state State, operationPath string) (*WorkStatus, error) {
	view, err := validateWorkAuthority(state)
	if err != nil || view == nil {
		return view, err
	}
	services, err := readServices(filepath.Join(filepath.Dir(operationPath), "services.jsonl"), *state.Services)
	if err != nil {
		return nil, err
	}
	if err := reconcileServices(state, services.state, operationPath); err != nil {
		return nil, err
	}
	return workServiceUsage(state, services.state)
}

// A projection of an earlier completion carries only the grant that authorized
// that phase and its ancestors. Later grants cannot invalidate earlier evidence.
func workHistoryPrefix(state State, phases int) State {
	prefix := state
	prefix.Phases = state.Phases[:phases]
	if state.WorkAuthority == nil || phases == 0 {
		return prefix
	}
	plan := prefix.Phases[phases-1].Plan
	if !workPlanFields(plan) {
		prefix.WorkAuthority = nil
		return prefix
	}
	for index, grant := range state.WorkAuthority.Grants {
		if grant.GrantID == plan.GrantID {
			authority := *state.WorkAuthority
			authority.Grants = authority.Grants[:index+1]
			prefix.WorkAuthority = &authority
			break
		}
	}
	return prefix
}
