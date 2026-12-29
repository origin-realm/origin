package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"

	basaltcove "github.com/origin-realm/origin/kosmos/aions/basalt-cove"
)

// witness carries every fact one closure run produced, so the report is
// printed only after every check has passed.
type witness struct {
	scripture      string
	tier4          bool
	admitted       bool
	aion           spec.RealmID
	contentHash    spec.Hash
	run            spec.RunID
	self           spec.SelfID
	moments        []momentVerdict
	entrance       entranceVerdict
	lease          string
	outcome        spec.OutcomeID
	disposition    spec.Disposition
	terminalMoment spec.WorldMoment
	deeds          int
	entropy        uint64
	history        spec.Hash
	state          spec.Hash
	goldenNamed    bool
	replayDeeds    int
	viewEvents     int
	envelopeHash   spec.Hash
	artifacts      []string
	whys           []whyTrace
	carved         []chronos.AionDecree
	runtime        *kernel.Runtime
}

type momentVerdict struct {
	moment  spec.WorldMoment
	verb    string
	target  string
	verdict string
}

type entranceVerdict struct {
	verdict string
	lease   string
}

type whyTrace struct {
	fact  string
	roots []string
}

// runDeclared drives the probe under a genesis-declared standing: the tier-7
// exit run, or the tier-4 counterfactual that ends in incapacitation.
func (w *witness) runDeclared(realm *genesis.SummonedRealm) error {
	if w.tier4 {
		w.run, w.self = basaltcove.GoldenTier4Run, basaltcove.Tier4Self
	} else {
		w.run, w.self = basaltcove.GoldenTier7Run, basaltcove.Tier7Self
	}
	w.goldenNamed = true
	runtime, err := kernel.NewRuntime(realm, w.run, w.self, basaltcove.RuntimeBindings(realm))
	if err != nil {
		return fmt.Errorf("the runtime refused to mount: %w", err)
	}
	standing, err := basaltcove.SubjectBinding(realm, w.self)
	if err != nil {
		return err
	}
	return w.drive(runtime, basaltcove.ProbePrayers(w.run, standing))
}

// runAdmitted drives the probe through the boundary edict: an admission
// envelope at the entrance, then the same attempt table, then the lease that
// follows the life. No golden run is pinned for the admitted path.
func (w *witness) runAdmitted(realm *genesis.SummonedRealm) error {
	w.run = "basalt-admitted-probe"
	runtime, err := kernel.NewRuntime(realm, w.run, "", basaltcove.RuntimeBindings(realm))
	if err != nil {
		return fmt.Errorf("the runtime refused to mount: %w", err)
	}
	self := spec.SelfID("self.admitted.probe")
	root := spec.ContinuityRoot("root.admitted.probe")
	ark, err := basaltcove.SealProbeArk(basaltcove.ProbeArk(self, root))
	if err != nil {
		return fmt.Errorf("the probe's envelope cannot be sealed: %w", err)
	}
	prayer, err := basaltcove.AdmissionPrayer(w.run, 0, "request-admission", ark)
	if err != nil {
		return err
	}
	standing := genesis.SubjectBinding{
		SelfID: self, ContinuityRoot: root, EntityID: "body-request-admission",
		IncarnationID: "inc-request-admission", MindEpochID: "epoch-request-admission",
		ProfileID: realm.Realm().Boundary.Admission.DestinationProfile,
	}
	prayers := basaltcove.ProbePrayers(w.run, standing)
	prayers[0] = append([]spec.Prayer{prayer}, prayers[0]...)
	if err := w.drive(runtime, prayers); err != nil {
		return err
	}
	// The entrance decision stands in the granted deed that answered it.
	for _, deed := range runtime.History() {
		if deed.Event.Type != "granted" {
			continue
		}
		var payload struct {
			RequestID string                 `json:"request_id"`
			Decision  spec.AdmissionDecision `json:"decision"`
		}
		if json.Unmarshal(deed.Event.Payload, &payload) != nil || payload.RequestID != "request-admission" {
			continue
		}
		if !payload.Decision.Accepted || payload.Decision.Lease == nil {
			return errors.New("the entrance was not granted with a lease")
		}
		w.entrance = entranceVerdict{verdict: "granted", lease: string(payload.Decision.Lease.LeaseID)}
	}
	if w.entrance.lease == "" {
		return errors.New("the entrance carved no granted admission")
	}
	// The lease follows the life: after the terminal it stands released.
	if _, err := runtime.Subjects().LeaseForRoot(root); err == nil {
		return errors.New("the continuity root kept an active lease after the life ended")
	}
	w.lease = "released at the life's end"
	return nil
}

// drive walks the probe table moment by moment and collects the verdicts.
// Every adjudication is checked against the declared required result; the
// terminal must arrive exactly where the world's laws put it.
func (w *witness) drive(
	runtime *kernel.Runtime,
	prayers map[spec.WorldMoment][]spec.Prayer,
) error {
	if _, err := runtime.Begin(); err != nil {
		return fmt.Errorf("the genesis refused to stand: %w", err)
	}
	sealed := false
	for _, row := range basaltcove.ProbeRows() {
		if sealed {
			before := len(runtime.History())
			_, err := runtime.ProcessMoment(row.Moment, prayers[row.Moment])
			if !errors.Is(err, kernel.ErrRunSealed) {
				return fmt.Errorf("moment %d: the sealed run answered %v instead of refusing", row.Moment, err)
			}
			if len(runtime.History()) != before {
				return fmt.Errorf("moment %d changed the sealed history", row.Moment)
			}
			continue
		}
		deeds, err := runtime.ProcessMoment(row.Moment, prayers[row.Moment])
		if err != nil {
			return fmt.Errorf("moment %d: %w", row.Moment, err)
		}
		want := row.Tier7Required
		if w.tier4 {
			want = row.Tier4Required
		}
		if want != basaltcove.RequiredSealed {
			probePrayer := prayers[row.Moment][len(prayers[row.Moment])-1]
			if err := expectAdjudication(deeds, probePrayer.IntentID, want); err != nil {
				return fmt.Errorf("moment %d: %w", row.Moment, err)
			}
			w.moments = append(w.moments, momentVerdict{
				moment: row.Moment, verb: string(row.Verb), target: row.Target,
				verdict: string(want),
			})
		}
		for _, deed := range deeds {
			if deed.Event.Type == "terminal" {
				sealed = true
				if err := w.readTerminal(deed); err != nil {
					return err
				}
			}
		}
	}
	if !sealed {
		return errors.New("the run reached no terminal outcome")
	}
	expectedOutcome := "artifact-returned"
	if w.tier4 {
		expectedOutcome = "cold-incapacitation"
	}
	if w.outcome != spec.OutcomeID(expectedOutcome) {
		return fmt.Errorf("the run ended in %s, want %s", w.outcome, expectedOutcome)
	}
	history := runtime.History()
	w.deeds = len(history)
	w.entropy = runtime.EntropyPosition()
	canonical, err := spec.CanonicalBytes(history)
	if err != nil {
		return fmt.Errorf("the history cannot be rendered: %w", err)
	}
	w.history = spec.DigestOf(canonical)
	last := history[len(history)-1]
	if last.Checkpoint == nil {
		return errors.New("the terminal deed bears no state checkpoint")
	}
	w.state = last.Checkpoint.StateHash
	w.carved = history
	w.runtime = runtime
	return nil
}

// readTerminal takes the terminal deed's outcome and disposition into the
// witness.
func (w *witness) readTerminal(deed chronos.AionDecree) error {
	var payload struct {
		OutcomeID spec.OutcomeID `json:"outcome_id"`
		Policies  struct {
			Disposition string `json:"disposition"`
		} `json:"policies"`
	}
	if err := json.Unmarshal(deed.Event.Payload, &payload); err != nil {
		return fmt.Errorf("the terminal deed cannot be read: %w", err)
	}
	w.outcome = payload.OutcomeID
	w.disposition = spec.Disposition(payload.Policies.Disposition)
	w.terminalMoment = deed.Event.WorldTime
	return nil
}

// checkGolden refuses any declared run whose history or state no longer
// matches the pinned golden run.
func (w *witness) checkGolden() error {
	if !w.goldenNamed {
		return nil
	}
	goldenHistory, goldenState, goldenDeeds := basaltcove.GoldenTier7HistoryHash,
		basaltcove.GoldenTier7StateHash, basaltcove.GoldenTier7Deeds
	if w.tier4 {
		goldenHistory, goldenState, goldenDeeds = basaltcove.GoldenTier4HistoryHash,
			basaltcove.GoldenTier4StateHash, basaltcove.GoldenTier4Deeds
	}
	if w.deeds != goldenDeeds {
		return fmt.Errorf("the run carved %d deeds where the golden run carved %d", w.deeds, goldenDeeds)
	}
	if w.history != goldenHistory {
		return fmt.Errorf("the history hash %s diverges from the golden run", w.history)
	}
	if w.state != goldenState {
		return fmt.Errorf("the final state hash %s diverges from the golden run", w.state)
	}
	return nil
}

// verifyReplay re-executes the whole history on a fresh runtime summoned from
// the same scripture; any divergence is a refusal.
func (w *witness) verifyReplay(aionPath string) error {
	freshRealm, err := summon(aionPath)
	if err != nil {
		return err
	}
	fresh, err := kernel.NewRuntime(freshRealm, w.run, w.self, basaltcove.RuntimeBindings(freshRealm))
	if err != nil {
		return fmt.Errorf("the fresh runtime refused to mount: %w", err)
	}
	verification, err := w.runtime.Verify(fresh)
	if err != nil {
		return fmt.Errorf("verification refused the run: %w", err)
	}
	if !verification.Verified() || verification.Deeds != w.deeds {
		return fmt.Errorf("replay diverged: %v", verification.Divergence)
	}
	w.replayDeeds = verification.Deeds
	return nil
}

// closeEnvelope seals the transit envelope an exit permits. A non-exit
// disposition declares no export; its refusal is the contract, not a defect.
func (w *witness) closeEnvelope() error {
	ark, err := w.runtime.ExportEnvelope()
	if err != nil {
		if w.disposition != spec.DispositionExit {
			return nil
		}
		return fmt.Errorf("the envelope refused a declared exit: %w", err)
	}
	if err := ark.Sanctify(); err != nil {
		return fmt.Errorf("the sealed envelope failed the covenant: %w", err)
	}
	w.envelopeHash = ark.EnvelopeHash
	for _, artifact := range ark.PortableArtifacts {
		w.artifacts = append(w.artifacts, string(artifact.ArtifactID))
	}
	return nil
}

// checkGoldenEnvelope refuses a declared tier-7 exit whose sealed envelope
// no longer matches the pinned golden. It cannot live inside checkGolden:
// that check runs before the envelope is closed, and the digest is unknown then.
func (w *witness) checkGoldenEnvelope() error {
	if !w.goldenNamed || w.tier4 {
		return nil
	}
	if w.envelopeHash != basaltcove.GoldenTier7EnvelopeHash {
		return fmt.Errorf("the envelope hash %s diverges from the golden run", w.envelopeHash)
	}
	return nil
}

// traceFacts demands the causal root of two final facts, and renders one
// capability-filtered view to prove the projection surface.
func (w *witness) traceFacts() error {
	position := spec.LedgerPosition(w.deeds)
	for _, path := range []string{"entities.causeway.water-mm", "entities.tide-card.owner"} {
		why, err := w.runtime.AskWhy(path, position)
		if err != nil {
			return fmt.Errorf("why %s: %w", path, err)
		}
		if len(why.Roots) == 0 {
			return fmt.Errorf("fact %s reaches no allowed root", path)
		}
		roots := make([]string, 0, len(why.Roots))
		for _, root := range why.Roots {
			if root.Class != spec.RootGenesis && root.Class != spec.RootLaw &&
				root.Class != spec.RootExternalCause && root.Class != spec.RootResidentWill {
				return fmt.Errorf("fact %s reaches forbidden root %s", path, root.Class)
			}
			roots = append(roots, string(root.Class))
		}
		sort.Strings(roots)
		compact := roots[:1]
		for _, root := range roots[1:] {
			if root != compact[len(compact)-1] {
				compact = append(compact, root)
			}
		}
		w.whys = append(w.whys, whyTrace{fact: path, roots: compact})
	}
	scroll, err := w.runtime.Project(spec.ViewCapability{
		CapabilityID: "view.witness", Holder: "self.observer", Audience: "observer",
		AionID: w.aion, RunID: w.run,
		Scopes: []spec.CapabilityScope{
			spec.ScopeDiscoverEvents, spec.ScopeReadMetadata, spec.ScopeReadPayloadHash,
		},
		From: 1, Through: spec.LedgerPosition(w.deeds - 1), GrantedBy: "grant-event",
	})
	if err != nil {
		return fmt.Errorf("the view refused to project: %w", err)
	}
	if len(scroll.Events) == 0 {
		return errors.New("a full grant projected no events")
	}
	w.viewEvents = len(scroll.Events)
	return nil
}

// expectAdjudication asserts one probe attempt was answered with the required
// verdict.
func expectAdjudication(deeds []chronos.AionDecree, prayer spec.PrayerID, want basaltcove.RequiredResult) error {
	for _, deed := range deeds {
		if deed.Event.Type != "granted" && deed.Event.Type != "denied" {
			continue
		}
		var echo struct {
			Prayer spec.Prayer `json:"prayer"`
		}
		if json.Unmarshal(deed.Event.Payload, &echo) == nil && echo.Prayer.IntentID == prayer {
			if deed.Event.Type != string(want) {
				return fmt.Errorf("prayer %s was %s, want %s", prayer, deed.Event.Type, want)
			}
			return nil
		}
	}
	return fmt.Errorf("no adjudication was carved for prayer %s", prayer)
}
