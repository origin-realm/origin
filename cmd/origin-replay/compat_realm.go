package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/cmd/origin-replay/internal/atlas"
	bridge "github.com/origin-realm/origin/cmd/origin-replay/internal/atlasbridge"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	basalt "github.com/origin-realm/origin/kosmos/aions/basalt-cove"
	"github.com/origin-realm/origin/kosmos/aions/metron"
	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

// Use a seal, not the file name or a run-name convention, to select the law.
// An explicit -aion is a constraint, never permission to reinterpret history.
func (o compatOptions) law(hash spec.Hash) (*genesis.SummonedRealm, implementation, error) {
	if o.aion != "" {
		realm, entry, err := summonRegistered(o.aion)
		if err != nil {
			return nil, implementation{}, err
		}
		if hash != realm.ContentHash() {
			return nil, implementation{}, errors.New("-aion seal does not match the journal; use its original declaration")
		}
		return realm, entry, nil
	}
	for _, summon := range []func() (*genesis.SummonedRealm, error){atlas.SummonLegacy, atlas.Summon, basalt.Summon} {
		realm, err := summon()
		if err != nil {
			return nil, implementation{}, err
		}
		if realm.ContentHash() == hash {
			return realm, registry[realm.Realm().Identity.AionID], nil
		}
	}
	return nil, implementation{}, nil
}

func (o compatOptions) replayRealm(dir string, stone *chronos.Ledger, names []string, r *compatReport) ([]string, error) {
	head, _ := stone.HeadDeed()
	r.Run, r.ContentHash = head.Event.RunID, head.Event.AionContentHash
	r.NativeRecords = stone.DeedCount()
	// The METRON author command publishes a per-trial realm.json, not the
	// template aion.json. Never derive the missing case from observations.
	if o.aion != "" && r.Companion != nil && names[0] == residentName {
		file := filepath.Join(o.aion, "realm.json")
		if data, err := os.ReadFile(file); err == nil {
			return names, o.metronInstallation(dir, data, r)
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	realm, entry, err := o.law(r.ContentHash)
	if err != nil {
		return nil, err
	}
	if o.moments == "" && filepath.Base(o.source) == journalName {
		path := filepath.Join(filepath.Dir(o.source), momentsName)
		if _, err := os.Stat(path); err == nil {
			o.moments = path
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	if entry.name != "atlas" && o.moments != "" {
		if names[0] != journalName || o.events != "" {
			return nil, errors.New("a standalone moment pair needs chronos.jsonl; only a registered ATLAS world can take -events")
		}
		if err := o.archivedPair(dir, stone, r); err != nil {
			return nil, err
		}
		names = append(names, momentsName)
		o.moments = ""
	}
	if realm == nil {
		if o.moments != "" || o.events != "" || o.resident != "" {
			return nil, errors.New("no registered law for this seal; use the original host")
		}
		r.Limitations = append(r.Limitations, "storage only: this build has no law for the recorded content hash; use the original host to replay and continue")
		return names, nil
	}
	r.World = entry.name
	if o.resident != "" {
		entry.resident = spec.SelfID(o.resident)
	}
	if entry.name == "atlas" {
		r.World = "atlas-world/v2"
		old, err := atlas.SummonLegacy()
		if err != nil {
			return nil, err
		}
		if r.ContentHash == old.ContentHash() {
			r.World = "atlas-world/v1"
		}
		if o.moments != "" {
			if stone.Count() != 0 || names[0] != journalName {
				return nil, errors.New("ATLAS continuation needs an unmixed native journal")
			}
			config := kernel.ManagedRunConfig{Realm: realm, Bindings: entry.bindings(realm), Run: r.Run, Resident: entry.resident, JournalPath: filepath.Join(dir, journalName), MomentPath: filepath.Join(dir, momentsName)}
			if err := o.managed(config, r); err != nil {
				return nil, err
			}
			return append(names, momentsName), nil
		}
	}
	if o.moments != "" || o.events != "" {
		return nil, errors.New("supply the ATLAS journal with its matching -moments FILE before applying -events")
	}
	fresh, err := kernel.NewRuntime(realm, r.Run, entry.resident, entry.bindings(realm))
	if err != nil {
		return nil, err
	}
	replay, err := stone.Verify(fresh, realm.GenesisCheckpoint())
	if err != nil {
		return nil, err
	}
	if !replay.Verified() {
		return nil, fmt.Errorf("world replay diverged: %w", replay.Divergence)
	}
	r.Checks = append(r.Checks, "original-law replay (native journal only)")
	return names, nil
}

func (o compatOptions) archivedPair(dir string, stone *chronos.Ledger, r *compatReport) error {
	path := filepath.Join(dir, momentsName)
	control, err := copyFile(o.moments, path)
	if err != nil {
		return err
	}
	moments, err := os.Open(path)
	if err != nil {
		return err
	}
	defer moments.Close()
	world, err := os.Open(filepath.Join(dir, journalName))
	if err != nil {
		return err
	}
	defer world.Close()
	if err := kernel.InspectArchivedMomentPair(moments, world, stone); err != nil {
		return fmt.Errorf("%s: %w", o.moments, err)
	}
	r.Companion = &control
	r.Checks = append(r.Checks, "origin.kernel.moments/1 paired physical prefixes + settlement links")
	r.Limitations = append(r.Limitations, "archived moment links only: use the original managed host to replay plans and outcomes")
	return nil
}

func (o compatOptions) metronInstallation(dir string, declaration []byte, r *compatReport) error {
	if o.moments != "" || o.events != "" || o.resident != "" {
		return errors.New("METRON uses its installed resident profile, not ATLAS or a different standing")
	}
	host, err := metron.Host()
	if err != nil {
		return err
	}
	world, err := host.Summon(declaration)
	if err != nil {
		return err
	}
	realm := world.Realm()
	if realm.ContentHash() != r.ContentHash || realm.Realm().Identity.AionID != metron.AionID {
		return errors.New("METRON realm.json does not match the recorded law")
	}
	config, err := metron.BuildConfig(realm.Realm(), string(r.Run), metron.TrialIDDefault)
	if err != nil {
		return err
	}
	// cmd/metron supports both of these profiles. As in resolveBytes,
	// only change the carrier; the host must still verify the exact
	// recorded configuration, installation and acknowledged history.
	if r.OperationsVersion == supervision.PopulationJournalVersion {
		config.StoreFormat = supervision.PopulationJournalVersion
	}
	if _, err := supervision.VerifyInstallation(dir, world, config); err != nil {
		return err
	}
	r.World = "metron"
	r.Checks = append(r.Checks, "METRON installation and original-law replay")
	return nil
}

// The frozen ATLAS law is never selected by atlas-world ingest. Here only
// the staged copy can advance, using new events supplied explicitly. Never
// project an old decision as a new v2 grant or synthesize a missing ACK.
func (o compatOptions) managed(config kernel.ManagedRunConfig, r *compatReport) error {
	control, err := copyFile(o.moments, config.MomentPath)
	if err != nil {
		return err
	}
	r.Companion = &control
	read, err := kernel.InspectManagedReceipts(config)
	if err != nil {
		return fmt.Errorf("check %s against the native journal: %w", o.moments, err)
	}
	if read.State().Open != nil {
		return kernel.ErrManagedMomentHeld
	}
	r.Checks = append(r.Checks, "original-law replay and managed receipts")
	if o.events == "" {
		return nil
	}
	events := filepath.Join(filepath.Dir(config.JournalPath), "incoming.jsonl")
	input, err := copyFile(o.events, events)
	if err != nil {
		return err
	}
	r.Events = &input
	f, err := os.Open(events)
	if err != nil {
		return err
	}
	var end [1]byte
	_, err = f.ReadAt(end[:], input.Bytes-1)
	if err = errors.Join(err, f.Close()); err != nil || end[0] != '\n' {
		return errors.New("-events must contain complete, newline-terminated records")
	}
	cursor, err := advanceAtlas(config, events)
	if err != nil {
		return err
	}
	frame, err := bridge.Replay(config, cursor)
	if err != nil {
		return err
	}
	if int(frame.Head.Position) <= r.NativeRecords {
		return errors.New("no new ATLAS events: supply new evidence, not previously admitted records")
	}
	r.NativeRecords = int(frame.Head.Position)
	r.Checks = append(r.Checks, "continued ATLAS copy replayed under unchanged rules")
	return nil
}

func advanceAtlas(config kernel.ManagedRunConfig, events string) (cursor string, err error) {
	live, err := bridge.Open(config)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, live.Close()) }()
	tail := bridge.Tail{Path: events}
	var refused error
	err = tail.Drain(live, func(offset int64, reason error) {
		if refused == nil {
			refused = fmt.Errorf("-events byte %d refused: %w", offset, reason)
		}
	})
	if err != nil || refused != nil {
		return "", errors.Join(err, refused)
	}
	if tail.Waiting() != 0 {
		return "", fmt.Errorf("-events: %d records are still waiting; no continuation published", tail.Waiting())
	}
	return live.Cursor()
}
