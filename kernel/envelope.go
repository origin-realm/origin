package kernel

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/proto/spec"
)

// ExportEnvelope renders the transit envelope the aion's export edict
// permits, and refuses unless an inscribed terminal exit stands as its
// cause. The source body and raw ledger never enter the envelope: the
// lineage is named, the artifacts travel by state hash, and the memory
// travels as an opaque lineage reference.
func (r *Runtime) ExportEnvelope() (spec.Ark, error) {
	r.seal.Lock()
	defer r.seal.Unlock()
	// A world that declares no terminal automaton has no exit to name. The
	// refusal is spoken from the declaration rather than discovered from an
	// absent deed, so the reason is attributable to the aion that chose it.
	if r.declaration.Lifecycle.DeclaresNoTerminal() {
		return spec.Ark{}, errors.New(
			`kernel: envelope refuses a world that declares terminal "none"; ` +
				`such a world hands over its inscribed history, never a transit envelope`)
	}
	// Two readings of the journal can name an exit from one history and a
	// head from a later one.
	deeds := r.kernel.stone.Deeds()
	terminal, disposition, err := r.exitDeed(deeds)
	if err != nil {
		return spec.Ark{}, err
	}
	if disposition != spec.DispositionExit {
		return spec.Ark{}, fmt.Errorf("kernel: envelope refuses disposition %q", disposition)
	}
	if r.subject.SelfID == "" || r.subject.IncarnationID == "" || r.subject.ContinuityRoot == "" {
		return spec.Ark{}, errors.New("kernel: envelope refuses a run without a standing subject")
	}
	edict := r.declaration.Boundary.Export
	if len(deeds) == 0 {
		return spec.Ark{}, errors.New("kernel: envelope refuses an empty journal")
	}
	head := deeds[len(deeds)-1]
	ark := spec.Ark{
		// The envelope names the protocol the departing world declared, not
		// the one this build was compiled against; a destination that reads
		// it must judge the aion, not the runtime that carried it.
		ProtocolVersion: r.declaration.Identity.ProtocolVersion,
		SelfID:          r.subject.SelfID,
		ContinuityRoot:  r.subject.ContinuityRoot,
		IncarnationID:   r.subject.IncarnationID,
		MemoryLineage: spec.AncestryRef{
			RootHash:      spec.Hash("sha256:0000000000000000000000000000000000000000000000000000000000000000"),
			HeadHash:      r.memoryHead(deeds),
			MindEpochID:   r.subject.MindEpochID,
			SchemaVersion: "1.0.0",
		},
		LedgerLineage: spec.LedgerLineageRef{
			RunID: r.run, HeadEventID: head.Event.EventID,
			Position: spec.LedgerPosition(len(deeds)), HeadHash: head.Checkpoint.StateHash,
		},
		Capabilities: append([]spec.CapabilityID(nil), edict.AllowedCapabilities...),
		Credentials:  []spec.CredentialRef{},
		Provenance: []spec.ProvenanceRef{{
			Kind: "exit", EventID: terminal.Event.EventID, ClaimHash: terminal.Event.PayloadHash,
		}},
		OriginAion: r.declaration.Identity.AionID,
		ExitEvent:  terminal.Event.EventID,
	}
	for _, artifactID := range edict.AllowedArtifacts {
		artifact, err := r.artifactState(string(artifactID))
		if err != nil {
			return spec.Ark{}, err
		}
		ark.PortableArtifacts = append(ark.PortableArtifacts, artifact)
	}
	sealed := ark
	sealed.EnvelopeHash = ""
	rendered, err := spec.CanonicalBytes(sealed)
	if err != nil {
		return spec.Ark{}, fmt.Errorf("kernel: envelope cannot be rendered: %w", err)
	}
	digest, err := spec.CanonicalDigest(rendered)
	if err != nil {
		return spec.Ark{}, fmt.Errorf("kernel: envelope cannot be sealed: %w", err)
	}
	ark.EnvelopeHash = digest
	return ark, nil
}

// exitDeed answers this run's terminal deed and its disposition, if present.
func (r *Runtime) exitDeed(deeds []chronos.AionDecree) (deed roomDeedEcho, disposition spec.Disposition, err error) {
	for _, carved := range deeds {
		if carved.Event.Type != "terminal" || carved.Event.RunID != r.run ||
			carved.Event.AionContentHash != r.realm.ContentHash() {
			continue
		}
		var payload struct {
			Policies struct {
				Disposition string `json:"disposition"`
			} `json:"policies"`
		}
		if json.Unmarshal(carved.Event.Payload, &payload) != nil {
			continue
		}
		return roomDeedEcho{Event: carved.Event, Checkpoint: carved.Checkpoint},
			spec.Disposition(payload.Policies.Disposition), nil
	}
	return roomDeedEcho{}, "", errors.New("kernel: envelope refuses a run with no terminal")
}

type roomDeedEcho struct {
	Event      spec.Decree
	Checkpoint *spec.StateCheckpoint
}

// memoryHead answers the latest committed memory lineage head, or the
// initial head when no percept has been delivered.
func (r *Runtime) memoryHead(deeds []chronos.AionDecree) spec.Hash {
	head := initialMemoryHead
	for _, deed := range deeds {
		value, present := deed.Percepts[string(r.subject.SelfID)]
		if !present {
			continue
		}
		canonical, err := spec.CanonicalBytes(value)
		if err != nil {
			continue
		}
		var delivery struct {
			MemoryReceipt struct {
				NewHead spec.Hash `json:"new_head"`
			} `json:"memory_write_receipt"`
		}
		if json.Unmarshal(canonical, &delivery) == nil && delivery.MemoryReceipt.NewHead != "" {
			head = delivery.MemoryReceipt.NewHead
		}
	}
	return head
}

// artifactState renders one exported artifact as its canonical state hash.
func (r *Runtime) artifactState(artifactID string) (spec.PortableArtifact, error) {
	facts := make(map[string]any)
	for _, address := range r.kernel.state.Addresses() {
		if spec.AddressRoot(address.Path()) == artifactID {
			held, err := r.kernel.state.Behold(address)
			if err != nil {
				return spec.PortableArtifact{}, err
			}
			facts[address.Path()] = map[string]any{
				"value": held.Value, "writer": string(held.Writer),
			}
		}
	}
	if len(facts) == 0 {
		return spec.PortableArtifact{}, fmt.Errorf("kernel: artifact %q holds no portable state", artifactID)
	}
	rendered, err := spec.CanonicalBytes(facts)
	if err != nil {
		return spec.PortableArtifact{}, err
	}
	digest, err := spec.CanonicalDigest(rendered)
	if err != nil {
		return spec.PortableArtifact{}, err
	}
	return spec.PortableArtifact{
		ArtifactID: spec.ArtifactID(artifactID),
		Kind:       "portable", StateHash: digest,
		Provenance: r.artifactWriters(facts),
	}, nil
}

func (r *Runtime) artifactWriters(facts map[string]any) []spec.EventID {
	writers := make(map[spec.EventID]struct{})
	for _, entry := range facts {
		wrapped, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if writer, present := wrapped["writer"].(string); present {
			writers[spec.EventID(writer)] = struct{}{}
		}
	}
	ordered := make([]spec.EventID, 0, len(writers))
	for writer := range writers {
		ordered = append(ordered, writer)
	}
	sortEventIDs(ordered)
	return ordered
}

func sortEventIDs(events []spec.EventID) {
	for index := 1; index < len(events); index++ {
		for cursor := index; cursor > 0 && events[cursor] < events[cursor-1]; cursor-- {
			events[cursor], events[cursor-1] = events[cursor-1], events[cursor]
		}
	}
}
