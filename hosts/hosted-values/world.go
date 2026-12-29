// Package hostedvalues is an external author module. ORIGIN imports none of
// its kinds, contracts or domain code.
package hostedvalues

import (
	_ "embed"
	"encoding/json"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

//go:embed realm-template.json
var template []byte

const (
	Run         spec.RunID  = "run-hosted-values"
	Keeper      spec.SelfID = "self.tidewatch.keeper"
	AtomsPath               = "entities.warden.atoms"
	ColorPath               = "entities.warden.color"
	CounterPath             = "entities.warden.counter"
	Law                     = "laboratory.set-samples"
)

// Realm constructs the author's document. This is not an admission API.
func Realm() spec.Realm {
	var realm spec.Realm
	if err := json.Unmarshal(template, &realm); err != nil {
		panic(err)
	}
	realm.Identity.RulebookBinding.Values = Descriptor()
	return realm
}

func Scripture(realm spec.Realm) ([]byte, error) {
	return genesis.SealAuthoredScripture(realm)
}

// Host records the installed surface independently of the package.
func Host() (genesis.HostRegistry, error) {
	bindings := []genesis.HostBinding{
		{Kind: genesis.HostLaw, Implementation: Law, Version: "1.0.0", Reads: []string{CounterPath}, Writes: []string{CounterPath, AtomsPath, ColorPath}},
		{Kind: genesis.HostTransform, Implementation: "laboratory.identity-v1", Version: "1.0.0", Reads: []string{CounterPath, AtomsPath, ColorPath}},
	}
	book := genesis.HostBook{Name: Book, Version: "1.0.0", Surface: []string{"atom-counts", "rgb-samples"}, Values: Descriptor()}
	return genesis.SealAuthoredHost(bindings, book)
}

func Summon(readers []genesis.HostValueReader) (*genesis.SummonedRealm, error) {
	scripture, err := Scripture(Realm())
	if err != nil {
		return nil, err
	}
	host, err := Host()
	if err != nil {
		return nil, err
	}
	return genesis.SummonRealmWithValues(scripture, host, readers...)
}

func Bindings() kernel.RuntimeBindings {
	return kernel.RuntimeBindings{
		Laws: map[string]genesis.LawImplementation{Law: SetSamples},
		Transforms: map[string]genesis.ObservationTransform{
			"laboratory.identity-v1": func(invocation genesis.ObservationInvocation) (any, error) { return invocation.Value, nil },
		},
	}
}

func SetSamples(invocation genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(invocation.Prayer.Payload, &payload); err != nil {
		return genesis.LawImplementationResult{}, err
	}
	atoms, err := ParseAtoms(payload["atoms"])
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	color, err := ParseRGB(payload["color"])
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	var mode string
	if err := json.Unmarshal(payload["mode"], &mode); err != nil {
		return genesis.LawImplementationResult{}, err
	}
	// This authored trial deliberately proposes an invalid result. The core
	// must refuse the whole effect set, including the earlier counter effect.
	if mode == "unbalanced" {
		atoms.Right["h"] = 0
	}
	return genesis.LawImplementationResult{Values: map[string]any{
		AtomsPath: map[string]any{"left": atoms.Left, "right": atoms.Right},
		ColorPath: color[:],
	}}, nil
}

// Prayer constructs a syntactically valid payload. Semantic admission belongs
// to the installed readers. A malformed raw argument returns no prayer.
func Prayer(moment spec.WorldMoment, atoms json.RawMessage, color json.RawMessage, mode string) (spec.Prayer, error) {
	payload, err := json.Marshal(map[string]any{"atoms": atoms, "color": color, "mode": mode})
	if err != nil {
		return spec.Prayer{}, err
	}
	self := Keeper
	incarnation := spec.IncarnationID("incarnation.tidewatch.keeper")
	epoch := spec.MindEpochID("mind.tidewatch.keeper")
	return spec.Prayer{IntentID: spec.PrayerID("sample." + jsonNumber(moment)), RunID: Run, Origin: spec.OriginResidentWill, SelfID: &self, IncarnationID: &incarnation, MindEpochID: &epoch, VerbID: "set-samples", Payload: payload, RequestedAt: moment, CausalParents: []spec.EventID{}}, nil
}
