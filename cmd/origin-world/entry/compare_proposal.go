package entry

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"unicode"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const comparisonProposalVersion = "origin-world-comparison/v2"

func comparisonUnavailable(message string) error {
	return problem{code: "comparison-unavailable", msg: message}
}

func (e Engine) compareProposal(d string, w pack.World, r Request, emit Emit) error {
	if !valid(r.Other) || r.History == r.Other {
		return comparisonUnavailable("To bring back comparison material, explicitly select two distinct histories: history as the direct parent and other as the only child.")
	}
	// A declaration is public only when this request selected a compiled
	// factory from the host registry, never from a local or override source.
	_, installed := e.worldFactories()
	localSource := e.WorldDirs[w.ID] != "" || e.LocalTaskRuleID != "" || e.LocalWinterRuleID != ""
	if localSource || (w.Declaration != nil && !installed) {
		return comparisonUnavailable("This source has no built-in public registration for bringing back comparison material.")
	}
	if err := cleanPath(e.Root, w.ID, r.Other); err != nil {
		return comparisonUnavailable("Could not read the selected native child history.")
	}
	s := e.session(w)
	readPrefix := func(name string, at int) (timeline.History, string, error) {
		if name == r.History {
			return s.VerifyPrefix(d, at)
		}
		return s.VerifyPrefix(filepath.Join(filepath.Dir(d), name), at)
	}
	return compareNativeProposal(w, r, installed && !localSource, readPrefix, func(row Row, _ []string) error {
		return emit(row)
	})
}

type comparisonPrefixReader func(name string, at int) (timeline.History, string, error)

// compareNativeProposal uses the already selected direct pair. Only the
// reader is replaceable: the native fork, attribution and cutoff checks
// do not depend on whether the verified evidence is on disk or captured.
func compareNativeProposal(w pack.World, r Request, public bool, readPrefix comparisonPrefixReader, emit func(Row, []string) error) error {
	m := *r.At
	child, childAt, err := readPrefix(r.Other, m)
	if err != nil {
		return comparisonUnavailable("The child history is not verified as native history that actually reached the selected step.")
	}
	n := child.ForkAt
	if n < 0 || n >= m {
		return comparisonUnavailable("The selected step must be after the child's own direct fork.")
	}
	lastFork := nativeEventBoundary(child, n) - 1
	if lastFork < 0 {
		return comparisonUnavailable("The child history has no direct fork record.")
	}
	fork := child.Events[lastFork]
	if fork.Kind != "fork" || fork.Parent != r.History || fork.Step != n || fork.Digest == "" || fork.Digest != child.ForkDigest {
		return comparisonUnavailable("The selected history is not the direct parent recorded by the selected child history.")
	}

	parent, parentCut, err := readPrefix(r.History, n)
	if err != nil {
		return comparisonUnavailable("Could not verify the selected native direct parent's pre-fork prefix.")
	}
	parentEnd := nativeEventBoundary(parent, n)
	parentPos := 1 // Genesis is the only occupied position before any event.
	if parentEnd > 0 {
		parentPos = parent.Events[parentEnd-1].Position
	}
	if parent.ForkAt > n || parentCut != fork.Digest || lastFork != parentEnd || fork.Position <= parentPos {
		return comparisonUnavailable("The selected direct parent's cut point does not match the direct fork record.")
	}

	left, parentWalked := nativeStepRange(parent, n, m)
	right, childWalked := nativeStepRange(child, n, m)
	if !parentWalked || !childWalked {
		return comparisonUnavailable("Both histories must have actually advanced step by step after the fork to the selected step.")
	}
	parentAt := left[len(left)-1].Digest
	if right[len(right)-1].Digest != childAt {
		return comparisonUnavailable("Could not verify the native prefix at the selected step.")
	}
	changes, ok := comparisonPublicChange(w, fork)
	method := "Public changes recorded when the child forked: " + strings.Join(changes, ", ") + "."
	fixedInput := ""
	var research *comparisonResearchCapture
	borrow, err := decodeActionBorrow(w, fork.Step, fork.Payload)
	if err != nil {
		return comparisonUnavailable("Could not verify the borrowed-action selection recorded by the fork.")
	}
	if borrow != nil {
		first, last := borrow.Actions[0].Step, borrow.Actions[len(borrow.Actions)-1].Step
		method = fmt.Sprintf("At the child fork, actions from %s at steps %d–%d were selected for borrowing; this comparison verifies only the two recorded branches, not the other history.", borrow.Source, first, last)
	} else if !ok {
		changes = nil // A failed or replacement change cannot supply the public list.
		replacement := comparisonInputReplacement(w, parent, child, fork, left, right, public)
		if replacement == nil {
			if w.LocalChoice != nil {
				for i, step := range left {
					if localAnswerInput(step.Payload) || localAnswerInput(right[i].Payload) {
						return comparisonUnavailable(fmt.Sprintf("Step %d contains a direct resident response; it cannot be counted as reapplying the original input or default policy. Use inspect to check the actual proposals, approval or rejection, and sources for both branches.", step.Step))
					}
				}
			}
			return comparisonUnavailable("Could not confirm any public fork changes or single-step input replacement from the verified histories.")
		}
		method, fixedInput, research = replacement.method, replacement.later, replacement.research
	}

	parent.Events, child.Events = parent.Events[:parentEnd+len(left)], child.Events[:lastFork+1+len(right)]
	parent.States, child.States = parent.States[:m+1], child.States[:m+1]
	views, err := comparisonViews(w, parent)
	if err != nil {
		return comparisonUnavailable("Could not read the public view for the comparison.")
	}
	var observation *comparisonObservation
	if public {
		// nativeStepRange has already proved that all corresponding records
		// in (n,m] are actual steps, with no later forks at those steps.
		observation = newComparisonObservation(w.EventFields, w.StepAmounts, n, m)
	}
	if research != nil {
		if observation == nil {
			return comparisonUnavailable("Could not read the public comparison for this external research input.")
		}
		observation.research = research
	}
	if public {
		if observation == nil {
			observation = &comparisonObservation{From: n, To: m}
		}
		observation.perspectives = newComparisonPerspectives(n, m)
	}
	dist := map[string][]float64{}
	comparison, childView, err := comparisonHistory(w, w.Metrics, r.Other, parent, child, views, dist, observation)
	if err != nil {
		return comparisonUnavailable("Could not read the public view for the comparison.")
	}
	if research != nil && research.reading == nil {
		return comparisonUnavailable("Not enough records at the same step to verify the default rule's original proposal, what was changed externally, and whether the world approved it.")
	}
	metrics := selectedComparisonMetrics(w.Metrics, views[m], childView)
	if len(metrics) == 0 {
		return comparisonUnavailable("The selected step has no public numeric metrics that can be recomputed side by side.")
	}
	firstView, firstEvent := comparison["first"].(*int), comparison["first_event"].(*int)
	if firstEvent == nil || *firstEvent != n || (firstView != nil && *firstView < n) {
		return comparisonUnavailable("Visible differences cannot be tied to this direct fork.")
	}

	visible := fmt.Sprintf("Through step %d, no difference was found in the complete visible views of the two branches.", m)
	if firstView != nil {
		visible = fmt.Sprintf("First difference in the complete visible views: step %d.", *firstView)
	}
	input := fixedInput
	limits := "Later inputs are not fixed; this comparison does not prove causation or authorize adoption or execution."
	if fixedInput != "" {
		limits = fmt.Sprintf("Inputs after step %d are not fixed; identical inputs do not guarantee identical actions or outcomes. This comparison does not prove causation or authorize adoption or execution.", m)
	} else {
		input = fmt.Sprintf("Through step %d, recorded input bytes for corresponding advancement steps after the fork do not differ.", m)
		for i, event := range left {
			if !bytes.Equal(event.Payload, right[i].Payload) {
				input = fmt.Sprintf("First differing recorded input bytes for corresponding advancement steps: step %d.", event.Step)
				break
			}
		}
	}
	lines := []string{
		fmt.Sprintf("This comparison starts at the direct fork after step %d and runs through step %d, which both branches actually reached.", n, m),
		method,
		visible,
		fmt.Sprintf("First difference in native events: the fork record at step %d, not an advancement action.", *firstEvent),
		input,
		fmt.Sprintf("Public metrics at step %d (direct parent, direct child, difference = child minus parent): ", m),
	}
	for _, metric := range metrics {
		lines = append(lines, fmt.Sprintf("%s: %s, %s, %s", metric.Label, metric.Parent, metric.Child, metric.Delta))
	}
	lines = append(lines,
		limits,
		fmt.Sprintf("Cut record: direct parent's last prefix position %d; child's fork-record position %d.", parentPos, fork.Position),
		"Direct parent's prefix root at the cut point (also the inherited root recorded by the child's fork): "+parentCut,
		"Direct parent prefix root at the selected step: "+parentAt,
		"Direct child prefix root at the selected step: "+childAt,
		"Short IDs are for location only. Verification uses the regenerated bundle's UTF-8 bytes, not a signature.",
		fmt.Sprintf("%s %s %s %s %d %d", comparisonProposalVersion, comparisonShort("world\n"+w.ID),
			comparisonShort("history\n"+w.ID+"\n"+r.History), comparisonShort("history\n"+w.ID+"\n"+r.Other), n, m),
	)
	warning := ""
	if !reflect.DeepEqual(modelDecisions(parent), modelDecisions(child)) {
		warning = comparisonModelWarning
	}
	row := comparisonResult(w, []Row{comparison}, m, dist, warning)
	row["proposal"] = strings.Join(lines, "\n")
	if public {
		row["selected_metrics"] = metrics
	}
	if observation != nil {
		if observation.perspectives.found {
			observation.Perspectives = observation.perspectives.rows
		}
		if observation.StepAmounts != nil {
			observation.StepAmounts.finish()
		}
		if observation.Choice != nil || observation.StepAmounts != nil || len(observation.Perspectives) > 0 {
			row["observation"] = observation
		}
	}
	if research != nil {
		row["research"] = research.reading
	}
	if borrow != nil {
		row["borrow_actions"] = borrow
	}
	return emit(row, changes)
}

type comparisonReplacement struct {
	method, later string
	research      *comparisonResearchCapture
}

// comparisonInputReplacement reports what the two native records prove, not
// which entry point produced them. The caller already bound the direct fork.
func comparisonInputReplacement(w pack.World, parent, child timeline.History, fork timeline.Event, left, right []timeline.Event, allowResearch bool) *comparisonReplacement {
	var change map[string]json.RawMessage
	if w.StepIntent == nil || json.Unmarshal(fork.Payload, &change) != nil || change == nil || len(change) != 0 ||
		!bytes.Equal(parent.States[fork.Step], child.ForkState(fork)) {
		return nil
	}
	result := &comparisonReplacement{}
	for i, step := range left {
		other := right[i]
		if !ordinaryInput(step.Payload) || !ordinaryInput(other.Payload) || (i > 0 && !bytes.Equal(step.Payload, other.Payload)) {
			return nil
		}
		old, oldErr := w.StepIntent(step.Step, parent.States[step.Step-1], step.Payload)
		next, nextErr := w.StepIntent(step.Step, child.States[step.Step-1], other.Payload)
		if oldErr != nil || nextErr != nil || old.Identity == "" || next.Identity == "" {
			return nil
		}
		if i > 0 {
			if result.research != nil && (old.Explicit || old.SingleUse || next.Explicit || next.SingleUse) {
				return nil
			}
			continue
		}
		if !isDifferentExplicitIntent(old.Identity, next) {
			return nil
		}
		if next.SingleUse {
			if !allowResearch || w.ReadResearchStep == nil || old.Explicit || old.SingleUse {
				return nil
			}
			result.research = &comparisonResearchCapture{read: w.ReadResearchStep, at: step.Step,
				old: old.Identity, external: next.Identity, catchment: w.ID == "catchment"}
			result.method = fmt.Sprintf("At step %d, external research input replaced the resident's original proposal; the resident did not choose it.", step.Step)
		} else {
			label := comparisonInputChoice(w, other.Payload, old.Identity, next.Identity)
			if label == "" {
				return nil
			}
			result.method = fmt.Sprintf("Step %d %s: direct parent %s; child explicitly selected %s.", step.Step, label, old.Identity, next.Identity)
		}
	}
	result.later = "The selected interval ends at the first step; there are no later advancement steps to compare."
	if len(left) > 1 {
		result.later = fmt.Sprintf("After the first step through step %d, corresponding advancement steps in both branches have identical recorded input bytes.", left[len(left)-1].Step)
	}
	return result
}

// Both resolved identities must belong to the enum actually selected by the
// child's one-field input; an arbitrary StepIntent string is not public data.
func comparisonInputChoice(w pack.World, raw []byte, old, next string) string {
	var fields map[string]string
	if object(raw) != nil || json.Unmarshal(raw, &fields) != nil || len(fields) != 1 ||
		!comparisonToken(old) || !comparisonToken(next) {
		return ""
	}
	for _, c := range w.Controls {
		if !c.AtStart && (c.Type == "string" || c.Type == "") && comparisonToken(c.Key) && fields[c.Key] == next &&
			slices.Contains(c.Choices, old) && slices.Contains(c.Choices, next) {
			return comparisonCatalogLabel(c.Key, c.Name, "")
		}
	}
	return ""
}

func comparisonShort(text string) string {
	sum := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%x", sum[:8])
}

func comparisonPublicChange(w pack.World, fork timeline.Event) ([]string, bool) {
	if w.AllowsFork(fork.Step, fork.Payload) != nil {
		return nil, false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(fork.Payload, &fields) != nil || len(fields) == 0 {
		return nil, false
	}
	var lines []string
	for _, c := range w.ForkControls() {
		raw, ok := fields[c.Key]
		if !ok {
			continue
		}
		if !comparisonToken(c.Key) {
			return nil, false
		}
		var value any
		if json.Unmarshal(raw, &value) != nil {
			return nil, false
		}
		label := comparisonCatalogLabel(c.Key, c.Name, "")
		switch v := value.(type) {
		case bool:
			lines = append(lines, fmt.Sprintf("%s=%t", label, v))
		case string:
			if !slices.Contains(c.Choices, v) || !comparisonToken(v) {
				return nil, false
			}
			lines = append(lines, label+"="+v)
		case float64:
			if c.Min >= c.Max || finite(v) == nil {
				return nil, false
			}
			lines = append(lines, fmt.Sprintf("%s=%g", label, v))
		default:
			return nil, false
		}
	}
	return lines, len(lines) == len(fields)
}

// These are snapshots at the selected step, not amounts for an interval.
type comparisonSelectedMetric struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Parent string `json:"parent"`
	Child  string `json:"child"`
	Delta  string `json:"delta"`
}

func selectedComparisonMetrics(metrics []pack.Metric, parent, child map[string]any) []comparisonSelectedMetric {
	var readings []comparisonSelectedMetric
	for _, metric := range metrics {
		x, left := number(parent[metric.Key])
		y, right := number(child[metric.Key])
		if comparisonToken(metric.Key) && left && right && finite(y-x) != nil {
			// Keep the labels, units and number text identical to the proposal.
			readings = append(readings, comparisonSelectedMetric{
				Key: metric.Key, Label: comparisonCatalogLabel(metric.Key, metric.Name, metric.Unit),
				Parent: fmt.Sprintf("%g", x), Child: fmt.Sprintf("%g", y), Delta: fmt.Sprintf("%g", y-x),
			})
		}
	}
	return readings
}

// Only built-in catalog labels reach this point. Also exclude separators,
// controls and paths before using one instead of the already checked key.
func comparisonCatalogLabel(key, name, unit string) string {
	if !comparisonLabelPart(name) || unit != "" && !comparisonLabelPart(unit) {
		return key
	}
	if unit == "" {
		return name
	}
	return name + " (" + unit + ")"
}

func comparisonLabelPart(label string) bool {
	if label == "" || len(label) > 64 || label != strings.TrimSpace(label) {
		return false
	}
	for _, c := range label {
		if !unicode.IsLetter(c) && !unicode.IsNumber(c) && !strings.ContainsRune(" _-%°", c) {
			return false
		}
	}
	return true
}

func comparisonToken(value string) bool {
	if len(value) == 0 || len(value) > 63 {
		return false
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}
