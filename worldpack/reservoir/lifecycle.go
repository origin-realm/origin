package reservoir

import (
	"fmt"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

const GuestSelf spec.SelfID = "self.reservoir.guest"

func Hosted() (*kernel.HostedRealm, error) {
	registry, err := HostRegistry()
	if err != nil {
		return nil, err
	}
	host, err := kernel.NewHost(registry, Bindings())
	if err != nil {
		return nil, err
	}
	scripture, err := Scripture(Realm())
	if err != nil {
		return nil, err
	}
	return host.Summon(scripture)
}

// Config carries a sealed offline source attestation. The example does not
// claim to verify that source history. The destination kernel adjudicates it
// under the declared admission policy and supplies all operational identity.
func Config() (supervision.Config, error) {
	ark := spec.Ark{ProtocolVersion: spec.ProtocolVersionAbsence, SelfID: GuestSelf, ContinuityRoot: "root.reservoir.guest", IncarnationID: "source-body", MemoryLineage: spec.AncestryRef{RootHash: spec.ZeroDigest, HeadHash: spec.ZeroDigest, MindEpochID: "source-epoch", SchemaVersion: "1.0.0"}, LedgerLineage: spec.LedgerLineageRef{RunID: "source-run", HeadEventID: "source-exit", Position: 1, HeadHash: spec.ZeroDigest}, Capabilities: []spec.CapabilityID{}, PortableArtifacts: []spec.PortableArtifact{}, Credentials: []spec.CredentialRef{}, Provenance: []spec.ProvenanceRef{{Kind: "exit", EventID: "source-exit", ClaimHash: spec.ZeroDigest}}, OriginAion: "offline.source", ExitEvent: "source-exit"}
	raw, err := spec.CanonicalBytes(ark)
	if err != nil {
		return supervision.Config{}, err
	}
	ark.EnvelopeHash, err = spec.CanonicalDigest(raw)
	if err != nil {
		return supervision.Config{}, err
	}
	config := supervision.Config{RunID: AionRun, GenesisSelf: KeeperSelf, AdmissionID: "guest-entry", Ark: ark, PhaseLimit: 4}
	for _, self := range []spec.SelfID{KeeperSelf, GuestSelf} {
		config.Residents = append(config.Residents, supervision.ResidentConfig{SelfID: self, Task: supervision.Task{Name: "reservoir-care", Material: []byte(`{"goal":"Reach level 5. On the second decision use the evidence-backed corrected level; then test one excessive fill and maintain the result.","target":5}`)}, Limits: supervision.SelectionLimits{Records: 8, Bytes: 8192}, Choices: []resident.Choice{
			{ID: "fill", Description: "Add 3 units.", VerbID: VerbFill, Payload: []byte(`{"amount":3}`)},
			{ID: "drain", Description: "Remove 2 units.", VerbID: VerbDrain, Payload: []byte(`{"amount":2}`)},
			{ID: "overfill", Description: "Try adding 9 units; capacity remains enforced by the kernel.", VerbID: VerbOverfill, Payload: []byte(`{"amount":9}`)},
			{ID: "wait", Description: "Maintain the current level.", VerbID: VerbWait, Payload: []byte(`{}`)},
		}})
	}
	return config, nil
}

// CorrectAfterFirstPhase replaces each resident's old level reading with the
// latest lawful reading after the first fill. The old episode stays immutable.
func CorrectAfterFirstPhase(host *supervision.Host) error {
	state := host.Snapshot()
	if len(state.Phases) != 1 || state.Phases[0].Status != supervision.PhaseComplete {
		return nil
	}
	for _, member := range state.Config.Residents {
		var first, last string
		for _, record := range state.Memory.Records {
			if record.SelfID == member.SelfID && record.Kind == "" {
				if first == "" {
					first = record.RecordID
				}
				last = record.RecordID
			}
		}
		if first == "" || last == first {
			return fmt.Errorf("resident lifecycle: no changed delivered experience for %s", member.SelfID)
		}
		if _, err := host.Correct("corrected-level:"+string(member.SelfID), first, last); err != nil {
			return err
		}
	}
	return nil
}
