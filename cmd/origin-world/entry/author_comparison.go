package entry

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"

	"github.com/origin-realm/origin/worldpack/pack"
)

// AuthorHistoryView contains only public show states and the identity of the
// verified history. The caller must hold the selected author's read boundary.
type AuthorHistoryView struct {
	World, History, HistoryDigest string
	Head, Position                int
	views                         []map[string]any
	stepUnit                      string
	clock                         *pack.Clock
	space                         *pack.Space
	quantities                    []pack.Quantity
}

// ReadAuthorHistory projects each completed step under the same fixed rule
// used for ordinary show. It does not return raw states or journal events.
func (e Engine) ReadAuthorHistory(world, history string) (AuthorHistoryView, error) {
	if !valid(history) {
		return AuthorHistoryView{}, bad("Select an ordinary history name.")
	}
	program, err := e.selectProgram(world)
	if err != nil {
		return AuthorHistoryView{}, err
	}
	w := program.world
	if err := cleanPath(e.Root, w.ID, history); err != nil {
		return AuthorHistoryView{}, err
	}
	e = e.withDeclaredReader(program)
	h, err := e.history(filepath.Join(e.Root, w.ID, history), w)
	if err != nil {
		return AuthorHistoryView{}, err
	}
	if len(h.States) == 0 || !nativeRootPattern.MatchString(h.Digest) {
		return AuthorHistoryView{}, bad("The selected history has no verified native head.")
	}
	views, err := comparisonViews(w, h)
	if err != nil {
		return AuthorHistoryView{}, err
	}
	result := AuthorHistoryView{
		World: w.ID, History: history, HistoryDigest: h.Digest,
		Head: len(views) - 1, Position: 1, views: views, stepUnit: w.StepUnit,
	}
	if len(h.Events) != 0 {
		result.Position = h.Events[len(h.Events)-1].Position
	}
	if w.Declaration != nil {
		result.clock = w.Declaration.Clock
		result.space = w.Declaration.Space
		result.quantities = w.Declaration.Quantities
	}
	return result, nil
}

type AuthorComparison struct {
	Overlap    AuthorStepRange         `json:"overlap"`
	PublicView AuthorPublicViewCompare `json:"public_view"`
	Quantities AuthorQuantitiesCompare `json:"declared_quantities"`
	Tail       *AuthorUnpairedTail     `json:"unpaired_tail,omitempty"`
}

type AuthorStepRange struct {
	From int `json:"from"`
	To   int `json:"to"`
}

type AuthorUnpairedTail struct {
	Side string `json:"side"`
	AuthorStepRange
}

type AuthorPublicViewCompare struct {
	FirstObservedDifference *int                 `json:"first_observed_difference"`
	FirstGap                *AuthorComparisonGap `json:"first_gap"`
}

type AuthorQuantitiesCompare struct {
	SharedKeys              []string                    `json:"shared_keys"`
	Unavailable             string                      `json:"unavailable,omitempty"`
	FirstObservedDifference *AuthorQuantityDifference   `json:"first_observed_difference"`
	FirstGap                *AuthorComparisonGap        `json:"first_gap"`
	ObservedDifferences     []AuthorQuantityObservation `json:"observed_differences,omitempty"`
}

type AuthorComparisonGap struct {
	Step             int    `json:"step"`
	Quantity         string `json:"quantity,omitempty"`
	LeftUnavailable  bool   `json:"left_unavailable,omitempty"`
	RightUnavailable bool   `json:"right_unavailable,omitempty"`
	SpaceMismatch    bool   `json:"space_mismatch,omitempty"`
}

type AuthorQuantityDifference struct {
	Step     int     `json:"step"`
	Quantity string  `json:"quantity"`
	Left     float64 `json:"left"`
	Right    float64 `json:"right"`
}

// AuthorQuantityObservation covers one shared quantity with an observed
// difference. An equality or a gap after the first difference rules out a
// claim that the difference was observed at every subsequent step.
type AuthorQuantityObservation struct {
	FirstObservedDifference           *AuthorQuantityDifference `json:"first_observed_difference"`
	LastObservedDifference            int                       `json:"last_observed_difference"`
	FirstObservedEqualAfterDifference *int                      `json:"first_observed_equal_after_difference,omitempty"`
	FirstGap                          *AuthorComparisonGap      `json:"first_gap,omitempty"`
	FirstGapAfterDifference           *AuthorComparisonGap      `json:"first_gap_after_difference,omitempty"`
	AtOverlapEnd                      AuthorQuantityEndpoint    `json:"at_overlap_end"`
}

type AuthorQuantityEndpoint struct {
	Step       int      `json:"step"`
	Comparison string   `json:"comparison"`
	Left       *float64 `json:"left"`
	Right      *float64 `json:"right"`
}

// CompareAuthorHistoryViews aligns only step numbers. It never compares
// version or ledger identity as behavior, and each gap remains unobserved.
func CompareAuthorHistoryViews(left, right AuthorHistoryView) AuthorComparison {
	to := min(left.Head, right.Head)
	result := AuthorComparison{Overlap: AuthorStepRange{From: 0, To: to}}
	switch {
	case left.Head > to:
		result.Tail = &AuthorUnpairedTail{Side: "left", AuthorStepRange: AuthorStepRange{From: to + 1, To: left.Head}}
	case right.Head > to:
		result.Tail = &AuthorUnpairedTail{Side: "right", AuthorStepRange: AuthorStepRange{From: to + 1, To: right.Head}}
	}
	quantities := &result.Quantities
	quantities.SharedKeys, quantities.Unavailable = sharedAuthorQuantities(left, right)
	observations := make([]AuthorQuantityObservation, len(quantities.SharedKeys))
	public := &result.PublicView
	for step := 0; step <= to; step++ {
		l, r := left.views[step], right.views[step]
		if l == nil || r == nil {
			if public.FirstGap == nil {
				public.FirstGap = &AuthorComparisonGap{Step: step, LeftUnavailable: l == nil, RightUnavailable: r == nil}
			}
		} else if public.FirstObservedDifference == nil && !reflect.DeepEqual(l, r) {
			public.FirstObservedDifference = &step
		}
		if len(quantities.SharedKeys) == 0 {
			continue
		}
		spaceMismatch := left.space != nil && left.space.Kind == "net" && !reflect.DeepEqual(l["space"], r["space"])
		for i, key := range quantities.SharedKeys {
			a, aOK := number(l[key])
			b, bOK := number(r[key])
			observation := &observations[i]
			switch {
			case spaceMismatch || !aOK || !bOK:
				afterDifference := observation.FirstObservedDifference != nil
				if observation.FirstGap == nil || afterDifference && observation.FirstGapAfterDifference == nil {
					gap := &AuthorComparisonGap{Step: step, SpaceMismatch: spaceMismatch}
					if !spaceMismatch {
						gap.Quantity, gap.LeftUnavailable, gap.RightUnavailable = key, !aOK, !bOK
					}
					if quantities.FirstGap == nil {
						quantities.FirstGap = gap
					}
					if observation.FirstGap == nil {
						observation.FirstGap = gap
					}
					if afterDifference {
						observation.FirstGapAfterDifference = gap
					}
				}
			case a != b:
				if observation.FirstObservedDifference == nil {
					observation.FirstObservedDifference = &AuthorQuantityDifference{Step: step, Quantity: key, Left: a, Right: b}
					if quantities.FirstObservedDifference == nil {
						quantities.FirstObservedDifference = observation.FirstObservedDifference
					}
				}
				observation.LastObservedDifference = step
			case observation.FirstObservedDifference != nil && observation.FirstObservedEqualAfterDifference == nil:
				observation.FirstObservedEqualAfterDifference = &step
			}
			if step == to && observation.FirstObservedDifference != nil {
				endpoint := AuthorQuantityEndpoint{Step: step, Comparison: "different"}
				if aOK {
					endpoint.Left = &a
				}
				if bOK {
					endpoint.Right = &b
				}
				switch {
				case spaceMismatch:
					endpoint.Comparison = "incompatible_space"
				case !aOK || !bOK:
					endpoint.Comparison = "missing"
				case a == b:
					endpoint.Comparison = "equal"
				}
				observation.AtOverlapEnd = endpoint
				quantities.ObservedDifferences = append(quantities.ObservedDifferences, *observation)
			}
		}
	}
	return result
}

func sharedAuthorQuantities(left, right AuthorHistoryView) ([]string, string) {
	keys := []string{}
	if left.stepUnit != right.stepUnit || !reflect.DeepEqual(left.clock, right.clock) || !reflect.DeepEqual(left.space, right.space) {
		return keys, "The declared clocks or spaces do not match."
	}
	place := answerSelection{space: left.space, level: -1}
	if left.space != nil && len(left.space.Levels) > 0 {
		place.level = 0
	}
	declared := make(map[string]pack.Quantity, len(right.quantities))
	for _, q := range right.quantities {
		declared[q.Key] = q
	}
	for _, q := range left.quantities {
		// Only explicitly declared identifiers and numeric values may be
		// disclosed. Do not echo path-like keys, descriptions or raw views.
		if strings.TrimSpace(q.Unit) == "" || strings.ContainsAny(q.Key, "/\\") || provenanceAt(q, place).How == "none" {
			continue
		}
		if other, ok := declared[q.Key]; ok && reflect.DeepEqual(q, other) {
			keys = append(keys, q.Key)
		}
	}
	if len(keys) == 0 {
		return keys, "No public quantity with an explicit unit and matching declaration is available to compare."
	}
	slices.Sort(keys)
	return keys, ""
}
