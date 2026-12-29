package cloudfallout

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/ocean/wetstep"
)

const SimpleWetContactMode = "simple-authorized-thermal-contacts/v1"

type actualSimpleContactEngine interface {
	StepWithSimpleContacts(wetstep.State, []wetstep.Posting, []wetstep.PhaseWindow, int64, []wetstep.SimpleContactGrant) (wetstep.Result, error)
}

func hasBoundWetVerifier(b FullBinding, scheme string) bool {
	switch scheme {
	case wetstep.StateScheme:
		return b.VerifyWet != nil
	case wetstep.SimpleStateScheme:
		return b.VerifyWetSimple != nil
	default:
		return false
	}
}

// This method preserves the exact supplied authority words; it does not
// infer grants, reopen a warm window or call a legacy Step as a fallback.
func (g *fullWetGate) StepWithSimpleContacts(prior wetstep.State, posts []wetstep.Posting, phases []wetstep.PhaseWindow, seconds int64, grants []wetstep.SimpleContactGrant) (wetstep.Result, error) {
	return g.stepFinal(prior, posts, phases, seconds, true, grants)
}

// Both explicit modes share this ONE movement counter and every source-cut,
// exact prefix/receipt, ordinary-window and final-state verification below.
func (g *fullWetGate) stepFinal(prior wetstep.State, posts []wetstep.Posting, phases []wetstep.PhaseWindow, seconds int64, simple bool, grants []wetstep.SimpleContactGrant) (wetstep.Result, error) {
	if simple && prior.Scheme != wetstep.SimpleStateScheme || !simple && prior.Scheme != wetstep.StateScheme {
		return wetstep.Result{}, fmt.Errorf("C full fallout: marine mode requires its explicit authorized final-step entry")
	}
	if g.calls != 0 || g.receiver == nil || *g.receiver == nil {
		return wetstep.Result{}, fmt.Errorf("C full fallout: absent receiver preflight or second wet movement")
	}
	g.calls++
	f := *g.receiver
	if !hasBoundWetVerifier(f.cfg, prior.Scheme) {
		return wetstep.Result{}, fmt.Errorf("C full fallout: missing mode-specific independent wet-state verifier")
	}
	if seconds != model.SecondsPerDay || !reflect.DeepEqual(prior, f.trace.OpeningWet) || len(posts) < len(f.trace.Prefix) || !slices.Equal(posts[:len(f.trace.Prefix)], f.trace.Prefix) {
		return wetstep.Result{}, fmt.Errorf("C full fallout: final source cut/prefix differs from the revocable preflight")
	}
	if _, err := uniquePosts(posts, nil); err != nil {
		return wetstep.Result{}, err
	}
	if err := f.checkOrdinary(posts[len(f.trace.Prefix):]); err != nil {
		return wetstep.Result{}, err
	}
	var result wetstep.Result
	var err error
	approved := slices.Clone(grants)
	if simple {
		engine, ok := g.engine.(actualSimpleContactEngine)
		if !ok {
			return wetstep.Result{}, fmt.Errorf("C full fallout: configured simple ocean cannot consume exact authorized contacts")
		}
		result, err = engine.StepWithSimpleContacts(cloneWet(prior), slices.Clone(posts), slices.Clone(phases), seconds, slices.Clone(approved))
	} else {
		if len(grants) != 0 {
			return wetstep.Result{}, fmt.Errorf("C full fallout: contact authority cannot be hidden in a legacy wet step")
		}
		result, err = g.engine.Step(cloneWet(prior), slices.Clone(posts), slices.Clone(phases), seconds)
	}
	if err != nil {
		return wetstep.Result{}, err
	}
	if result.State.Scheme != prior.Scheme {
		return wetstep.Result{}, fmt.Errorf("C full fallout: final ocean silently changed its authorized mode")
	}
	if err := checkExactPosts(posts, result.Postings); err != nil {
		return wetstep.Result{}, err
	}
	for i, expected := range f.trace.PrefixPreview.Postings {
		if result.Postings[i].Posting != expected.Posting || result.Postings[i].Accepted != expected.Accepted {
			return wetstep.Result{}, fmt.Errorf("C full fallout: final wet accepted/rejected another source than the conditional P reservation")
		}
	}
	if simple {
		err = f.cfg.VerifyWetSimple(cloneWet(prior), slices.Clone(posts), slices.Clone(phases), slices.Clone(approved), cloneWetResult(result))
	} else {
		err = f.cfg.VerifyWet(cloneWet(prior), slices.Clone(posts), slices.Clone(phases), cloneWetResult(result))
	}
	if err != nil {
		return wetstep.Result{}, fmt.Errorf("C full fallout independent wet state: %w", err)
	}
	f.trace.Submitted = slices.Clone(posts)
	f.trace.PhaseWindows = slices.Clone(phases)
	f.trace.FinalWet = result
	if simple {
		f.trace.WetMode = SimpleWetContactMode
		f.trace.SimpleContacts = slices.Clone(approved)
	}
	g.final = &result
	return result, nil
}
