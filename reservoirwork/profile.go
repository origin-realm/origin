// Package reservoirwork joins one retained plan to explicitly granted,
// finite reservoir work. It is an independent sealed author profile.
package reservoirwork

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"

	life "github.com/origin-realm/origin/worldpack/reservoir"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	AionID       spec.RealmID = "hosted.author.reservoirwork"
	RunID        spec.RunID   = "run-reservoirwork"
	GoalID                    = "restore-reservoirs-to-target-v1"
	GoalSchema                = "origin.reservoirwork-goal/1"
	ContentPhase              = "phase-0001"
	Keeper                    = life.KeeperSelf
	Guest                     = life.GuestSelf
)

// Realm retains the finite reservoir laws and clock and adds only the note
// component, law and authorized observation from the retained note law.
func Realm() spec.Realm {
	r := life.Realm()
	r.Identity.AionID, r.Identity.Name = AionID, "Finite reservoir restoration with retained plans"
	r.Ontology.Components = append(r.Ontology.Components, spec.ComponentDeclaration{
		ComponentID: noteComponent, Kind: spec.ValueString, Default: json.RawMessage(`""`),
	})
	for i := range r.Genesis.InitialEntities {
		r.Genesis.InitialEntities[i].Components[noteComponent] = json.RawMessage(`""`)
	}
	for i := range r.Ontology.Archetypes {
		r.Ontology.Archetypes[i].Required = append(r.Ontology.Archetypes[i].Required, noteComponent)
		slices.Sort(r.Ontology.Archetypes[i].Required)
	}
	r.Verbs.Verbs = append(r.Verbs.Verbs, reportNoteVerb())
	r.Laws.Laws = append(r.Laws.Laws, reportNoteLaw())
	for i := range r.Time.LawEpochs {
		r.Time.LawEpochs[i].LawVersions[lawReportNote] = "0.1.0"
	}
	for i := range r.Observation.Profiles {
		r.Observation.Profiles[i].Fields = append(r.Observation.Profiles[i].Fields, spec.GazeField{Name: "note", SourcePath: notePath, Transform: noteIdentityImplementation, Visibility: r.Observation.Profiles[i].Fields[0].Visibility})
	}
	return r
}

func Hosted() (*kernel.HostedRealm, error) {
	offered, err := life.HostBindingsOffered()
	if err != nil {
		return nil, err
	}
	for _, binding := range []genesis.HostBinding{
		{Kind: genesis.HostLaw, Implementation: reportNoteImplementation, Version: "0.1.0", Reads: []string{notePath}, Writes: []string{notePath}},
		{Kind: genesis.HostTransform, Implementation: noteIdentityImplementation, Version: "1.0.0", Reads: []string{notePath}},
	} {
		digest, err := genesis.SealHostBinding(binding)
		if err != nil {
			return nil, err
		}
		binding.Digest = digest
		offered = append(offered, binding)
	}
	registry, err := genesis.NewHostRegistry(offered...)
	if err != nil {
		return nil, err
	}
	bindings := life.Bindings()
	bindings.Laws[reportNoteImplementation] = reportNote
	bindings.Transforms[noteIdentityImplementation] = noteIdentity
	host, err := kernel.NewHost(registry, bindings)
	if err != nil {
		return nil, err
	}
	raw, err := life.Scripture(Realm())
	if err != nil {
		return nil, err
	}
	return host.Summon(raw)
}

// Config's objective and exact catalogue never come from generated text.
// The inherited Ark is an offline fixture, not a verified source export.
func Config() (supervision.Config, error) {
	config, err := life.Config()
	if err != nil {
		return supervision.Config{}, err
	}
	config.RunID, config.PhaseLimit, config.StoreFormat = RunID, life.MomentBudget-1, supervision.DeltaJournalVersion
	material, err := spec.CanonicalBytes(map[string]any{"goal_id": GoalID, "target": life.Target})
	if err != nil {
		return supervision.Config{}, err
	}
	for i := range config.Residents {
		member := &config.Residents[i]
		member.Task = supervision.Task{Name: GoalID, Material: append(json.RawMessage(nil), material...)}
		member.Content = &resident.ContentInstruction{VerbID: verbReportNote, MaxBytes: contentMaxBytes}
		member.ContentPhase = ContentPhase
		choices := []resident.Choice{}
		for _, choice := range member.Choices {
			if choice.ID != "overfill" {
				choices = append(choices, choice)
			}
		}
		member.Choices = choices
	}
	return config, nil
}

// ServiceEnvelope is derived from this roster and phase configuration. These
// are provider entries/liabilities, not token, price or wall-clock limits.
func ServiceEnvelope() (supervision.ServiceConfig, error) {
	config, err := Config()
	if err != nil {
		return supervision.ServiceConfig{}, err
	}
	return supervision.ServiceConfig{Version: 1, ProviderCalls: uint64(len(config.Residents) * config.PhaseLimit), Pending: 1}, nil
}

type Binding struct {
	operator *supervision.OperatorBinding
	hosted   *kernel.HostedRealm
	config   supervision.Config
}

func NewBinding() (*Binding, error) {
	hosted, err := Hosted()
	if err != nil {
		return nil, err
	}
	config, err := Config()
	if err != nil {
		return nil, err
	}
	digest, err := spec.CanonicalDigest(config)
	if err != nil {
		return nil, err
	}
	identity := supervision.OperatorIdentity{RunID: config.RunID, GenesisSelf: config.GenesisSelf, Scripture: hosted.Realm().ContentHash(), ConfigDigest: digest}
	operator, err := supervision.BindOperator(hosted, config, identity)
	if err != nil {
		return nil, err
	}
	return &Binding{operator: operator, hosted: hosted, config: config}, nil
}

// Request constructs one explicit request for a caller-retained current cut.
// Submission is a separate operation; this function does not grant authority.
func (binding *Binding) Request(id string, cut supervision.OperatorCut) supervision.GrantRequest {
	work := make([]supervision.ResidentWork, 0, len(binding.config.Residents))
	// Config returns fresh values so no request aliases the bound configuration.
	config, _ := Config()
	for _, member := range config.Residents {
		work = append(work, supervision.ResidentWork{SelfID: member.SelfID, Task: member.Task, Choices: member.Choices, SelectionLimits: member.Limits})
	}
	identity := binding.operator.Identity()
	return supervision.GrantRequest{Version: supervision.WorkVersion, RequestID: id, RunID: identity.RunID, Scripture: identity.Scripture, ExpectedOperationalRevision: cut.OperationalRevision, ExpectedServiceRevision: cut.ServiceRevision, ExpectedHistoryMark: cut.History, Work: work, PhaseAllowance: 1}
}

// ValidateRequest checks the fixed objective, ordered roster and exact action
// meanings. It never rewrites raw request bytes or the original admission cut.
func (binding *Binding) ValidateRequest(request supervision.GrantRequest) error {
	want := binding.Request(request.RequestID, supervision.OperatorCut{})
	a, err := spec.CanonicalBytes(request.Work)
	if err != nil {
		return err
	}
	b, err := spec.CanonicalBytes(want.Work)
	if err != nil {
		return err
	}
	if request.Version != want.Version || request.PhaseAllowance != 1 || request.RunID != want.RunID || request.Scripture != want.Scripture || !bytes.Equal(a, b) {
		return errors.New("reservoirwork: request changes the fixed goal, roster or catalogue")
	}
	return nil
}
