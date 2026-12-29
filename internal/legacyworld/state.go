package legacyworld

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/tekton/inspector"
)

type legacyWorld struct {
	evidence chronos.JournalEvidence
	count    int
	moment   origin.Moment
	beings   []*origin.Being
}

func readLegacyWorld(path string) (legacyWorld, error) {
	ledger, evidence, err := chronos.InspectJournalWithEvidence(path)
	if err != nil {
		return legacyWorld{}, err
	}
	c, err := legacyChronicle(ledger, path)
	if err != nil {
		return legacyWorld{}, err
	}
	if findings := c.Audit(); len(findings) > 0 {
		return legacyWorld{}, fmt.Errorf("legacy continuity audit found %s at moment %d (%d finding(s)); do not continue an incomplete prefix",
			findings[0].Kind, findings[0].Moment, len(findings))
	}
	// Reconstruct is designed for examining partial chronicles as well.
	// Before raising a writable state, also check deltas against actual
	// liveness and JSON types; it is not safe to silently skip a missing being.
	founders, err := continuationFounders(c.Decrees(), ledger)
	if err != nil {
		return legacyWorld{}, err
	}
	_, moment, _ := c.Horizon()
	tableau := c.Reconstruct(moment)
	world := legacyWorld{evidence: evidence, count: c.Count(), moment: moment}
	for resident, components := range tableau.Beings {
		if component, has := components["position"]; has {
			position, err := recordedPosition(component.Value)
			if err != nil {
				return legacyWorld{}, fmt.Errorf("resident %s has an unusable recorded position: %w", resident, err)
			}
			component.Value = position
			components["position"] = component
		}
		// Legacy genesis never wrote the archetype passed to Manifest.
		world.beings = append(world.beings, &origin.Being{
			Sigil: resident, Manifested: founders[resident], Components: components,
		})
	}
	slices.SortFunc(world.beings, func(a, b *origin.Being) int {
		if a.Sigil < b.Sigil {
			return -1
		}
		if a.Sigil > b.Sigil {
			return 1
		}
		return 0
	})
	return world, nil
}

func legacyChronicle(ledger *chronos.Ledger, path string) (*inspector.Chronicle, error) {
	if ledger.DeedCount() != 0 {
		return nil, errors.New("movement continuation needs a legacy Will/Delta journal; verify a Realm ledger with its aion")
	}
	chronicle := inspector.FromLedger(ledger, path)
	if chronicle == nil || chronicle.Count() == 0 {
		return nil, errors.New("no complete legacy decrees: supply a nonempty normalized Will/Delta journal")
	}
	return chronicle, nil
}

func continuationFounders(decrees []*origin.Decree, ledger *chronos.Ledger) (map[origin.Sigil]origin.Moment, error) {
	live := make(map[origin.Sigil]map[string]any)
	founders := make(map[origin.Sigil]origin.Moment)
	seen := make(map[origin.Sigil]bool)
	for i, decree := range decrees {
		if err := checkLegacyVerse(decree, ledger, live, founders, seen); err != nil {
			return nil, fmt.Errorf("legacy verse %d cannot reconstruct a living world: %w", i+1, err)
		}
	}
	return founders, nil
}

func checkLegacyVerse(d *origin.Decree, ledger *chronos.Ledger, live map[origin.Sigil]map[string]any, founders map[origin.Sigil]origin.Moment, seen map[origin.Sigil]bool) error {
	for _, antecedent := range d.Ancestry {
		if !seen[antecedent] {
			return errors.New("causal parent is not earlier in the journal")
		}
	}
	seen[d.Seal] = true
	will, err := ledger.RecallWill(d.Seal)
	if err != nil {
		var lament *origin.Lament
		if !errors.As(err, &lament) || lament.Kind != origin.LamentNotFound {
			return err
		}
	}
	if will != nil && (will.Sigil == "" || will.Sigil != d.WillSigil || will.Petitioner != d.Petitioner || will.Verb != d.Verb) {
		return errors.New("recorded will does not name this decree")
	}
	if d.Verdict < origin.VerdictGranted || d.Verdict > origin.VerdictConflicted {
		return errors.New("unknown verdict")
	}
	if d.Verdict != origin.VerdictGranted && d.Verdict != origin.VerdictPartial {
		if len(d.Deltas) != 0 {
			return errors.New("non-applied decree carries state changes")
		}
		return nil
	}
	if d.Canon == "genesis" {
		if d.Verdict != origin.VerdictGranted || len(d.Subjects) != 1 || d.Subjects[0] == "" {
			return errors.New("invalid legacy genesis subject or verdict")
		}
		resident := d.Subjects[0]
		switch d.Verb {
		case "manifest":
			if _, already := founders[resident]; already {
				return errors.New("resident founded twice")
			}
			founders[resident] = d.Moment
			live[resident] = make(map[string]any)
			for _, delta := range d.Deltas {
				if delta.Subject != resident {
					return errors.New("founding changes an unrelated resident")
				}
			}
		case "dissolve":
			if live[resident] == nil || len(d.Deltas) != 0 {
				return errors.New("dissolution requires a living resident and no deltas")
			}
			delete(live, resident)
		default:
			return errors.New("unknown legacy genesis verb")
		}
	}
	for _, delta := range d.Deltas {
		components := live[delta.Subject]
		if components == nil || delta.Component == "" {
			return errors.New("delta does not name a living resident and component")
		}
		if equalJSON(components[delta.Component], delta.Before) != nil {
			return errors.New("delta before-value does not match the recorded state")
		}
		components[delta.Component] = delta.After
	}
	return nil
}

func recordedPosition(value any) (origin.Position, error) {
	if p, ok := value.(origin.Position); ok {
		return p, nil
	}
	coordinates, ok := value.(map[string]any)
	if !ok || len(coordinates) != 3 {
		return origin.Position{}, errors.New("expected exactly the recorded x, y and z components")
	}
	var p origin.Position
	axes := []*float64{&p.X, &p.Y, &p.Z}
	for i, name := range []string{"x", "y", "z"} {
		axis, ok := coordinates[name].(float64)
		if !ok || math.IsNaN(axis) || math.IsInf(axis, 0) {
			return origin.Position{}, fmt.Errorf("axis %s is missing or not a supported finite legacy number", name)
		}
		*axes[i] = axis
	}
	return p, nil
}

func equalJSON(a, b any) error {
	left, err := json.Marshal(a)
	if err != nil {
		return err
	}
	right, err := json.Marshal(b)
	if err != nil {
		return err
	}
	if !bytes.Equal(left, right) {
		return errors.New("values differ")
	}
	return nil
}
