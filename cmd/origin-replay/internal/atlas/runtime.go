// Package atlas carries the sealed ATLAS realm and its deterministic host bindings.
package atlas

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	WorldID  spec.RealmID = "atlas"
	RunID    spec.RunID   = "atlas-w1"
	Bridge   spec.SelfID  = "self.atlas.bridge"
	Operator spec.SelfID  = "self.atlas.local-operator"
	Checker  spec.SelfID  = "self.atlas.receipt-checker"
	Verb     spec.VerbID  = "inscribe-evidence"
	Law      spec.LawID   = "law.atlas.evidence"

	binding          = "atlas/evidence-v2"
	legacyBinding    = "atlas/evidence-v1"
	presence         = "atlas/presence-v1"
	recordPath       = "bridge.workbook"
	locationPath     = "bridge.location"
	evidenceVersion  = "2.0.0"
	legacyVersion    = "1.0.0"
	presenceVersion  = "1.0.0"
	seatsPerProvider = 8
)

//go:embed aion.json
var scripture []byte

//go:embed legacy.json
var legacyScripture []byte

func Summon() (*genesis.SummonedRealm, error) { return summon(scripture) }

// SummonLegacy supplies the frozen v1 declaration for replay, not ingestion.
func SummonLegacy() (*genesis.SummonedRealm, error) { return summon(legacyScripture) }

func summon(declaration []byte) (*genesis.SummonedRealm, error) {
	host, err := HostRegistry()
	if err != nil {
		return nil, err
	}
	return genesis.SummonRealm(declaration, host)
}

func HostRegistry() (genesis.HostRegistry, error) {
	bindings := []genesis.HostBinding{
		{Kind: genesis.HostLaw, Implementation: binding, Version: evidenceVersion, Reads: []string{recordPath}, Writes: []string{recordPath}},
		{Kind: genesis.HostLaw, Implementation: legacyBinding, Version: legacyVersion, Reads: []string{recordPath}, Writes: []string{recordPath}},
		{Kind: genesis.HostTransform, Implementation: presence, Version: presenceVersion, Reads: []string{locationPath}},
	}
	for i := range bindings {
		digest, err := genesis.SealHostBinding(bindings[i])
		if err != nil {
			return genesis.HostRegistry{}, err
		}
		bindings[i].Digest = digest
	}
	return genesis.NewHostRegistry(bindings...)
}

func RuntimeBindings(*genesis.SummonedRealm) kernel.RuntimeBindings {
	return kernel.RuntimeBindings{
		Laws: map[string]genesis.LawImplementation{
			binding: genesis.WithReadWriters(inscribe), legacyBinding: genesis.WithReadWriters(inscribe),
		},
		Transforms: map[string]genesis.ObservationTransform{presence: func(inv genesis.ObservationInvocation) (any, error) {
			return inv.Value, nil
		}},
	}
}

func WorkerSeats(provider string) []spec.SelfID {
	if provider != "codex" && provider != "devin" {
		return nil
	}
	seats := make([]spec.SelfID, seatsPerProvider)
	for i := range seats {
		seats[i] = spec.SelfID(fmt.Sprintf("self.atlas.%s-%02d", provider, i+1))
	}
	return seats
}

func IsWorkerSeat(provider string, seat spec.SelfID) bool {
	for _, declared := range WorkerSeats(provider) {
		if seat == declared {
			return true
		}
	}
	return false
}

func Standing(action string) spec.SelfID {
	switch action {
	case CheckRequested, WorkAbandoned, Commissioned, DraftAdopted, DraftRedirected, DraftWithdrawn:
		return Operator
	case CheckRecorded:
		return Checker
	default:
		return Bridge
	}
}

func Prayer(realm *genesis.SummonedRealm, run spec.RunID, moment spec.WorldMoment, id spec.PrayerID, input Input, parents ...spec.EventID) (spec.Prayer, error) {
	for _, resident := range realm.Realm().Genesis.Residents {
		if resident.SelfID != Standing(input.Action) {
			continue
		}
		raw, err := json.Marshal(prayerArgs{Evidence: input})
		if err != nil {
			return spec.Prayer{}, err
		}
		return spec.Prayer{
			IntentID: id, RunID: run, Origin: spec.OriginResidentWill, SelfID: &resident.SelfID,
			IncarnationID: &resident.IncarnationID, MindEpochID: &resident.MindEpochID,
			VerbID: Verb, Payload: raw, RequestedAt: moment, CausalParents: parents,
		}, nil
	}
	return spec.Prayer{}, fmt.Errorf("atlas: missing standing for %s", input.Action)
}
