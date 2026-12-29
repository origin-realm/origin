package entry

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

type forecastRequest struct {
	Against         json.RawMessage `json:"against"`
	Metric          string          `json:"metric"`
	Direction       string          `json:"direction"`
	Prior           *float64        `json:"prior"`
	LearnFrom       []string        `json:"learn_from"`
	BorrowPreview   bool            `json:"borrow_preview"`
	ExpectSourceCut string          `json:"expect_source_cut"`
	Verify          bool            `json:"verify"`
}

type forecastGoal struct {
	Metric    string `json:"metric"`
	Unit      string `json:"unit"`
	Direction string `json:"direction"`
	At        int    `json:"at"`
	To        int    `json:"to"`
}

type forecastCut struct {
	Position int    `json:"position"`
	Digest   string `json:"digest"`
}

type forecastEvidence struct {
	Case    string `json:"case"`
	Plan    string `json:"plan"`
	State   string `json:"source_state"`
	Outcome string `json:"outcome"`
}

type forecastPlan struct {
	Version     int                `json:"version"`
	ID          string             `json:"id"`
	World       string             `json:"world"`
	Source      string             `json:"source"`
	Name        string             `json:"name"`
	Research    string             `json:"research"`
	SourceCut   forecastCut        `json:"source_cut"`
	SourceState string             `json:"source_state"`
	Before      float64            `json:"source_value"`
	Goal        forecastGoal       `json:"goal"`
	Change      json.RawMessage    `json:"change"`
	Against     json.RawMessage    `json:"against"`
	Prior       float64            `json:"prior"`
	Probability float64            `json:"p_change_wins"`
	Selected    string             `json:"selected"`
	Evidence    []forecastEvidence `json:"evidence"`
}

const (
	forecastChange         = "change"
	forecastAgainst        = "against"
	forecastTie            = "tie"
	forecastResearchPrefix = "forecast.alt."
)

// Forecast is the opt-in forecast form of fork. It never changes the source
// history or the input delivered to either world.
func (e Engine) Forecast(ctx context.Context, r Request, raw json.RawMessage, send Emit) error {
	if r.SeenParent != nil {
		return bad("seen_parent is not used to forecast a branch")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.BorrowActions != nil || r.ReplaceInput != nil || r.SourceDigest != nil {
		return bad("forecast does not accept borrow_actions, replace_input, or source_digest")
	}
	var options forecastRequest
	if err := object(raw); err != nil {
		return err
	}
	if err := strict(raw, &options); err != nil {
		return bad("Invalid forecast parameters: " + err.Error())
	}
	if e.Root == "" || !valid(r.Name) {
		return bad("forecast requires a local library directory and a valid --name")
	}
	program, err := e.selectProgram(r.World)
	if err != nil {
		return err
	}
	w := program.world
	if err := cleanPath(e.Root, w.ID); err != nil {
		return err
	}
	// Each native book gets its own writer or independent replay. Only
	// byte-matched views already verified in this request can be reused.
	e = e.withSession(w.ID, program.newWriter())
	emit := func(kind string, p forecastPlan, value any) error {
		return send(Row{"v": 1, "ok": true, "type": kind, "world": w.ID, "history": p.Name,
			"case": p.ID, "research": p.Research, "forecast": value})
	}
	if options.Verify {
		if len(options.Against) != 0 || options.Metric != "" || options.Direction != "" ||
			options.Prior != nil || len(options.LearnFrom) != 0 ||
			options.BorrowPreview || options.ExpectSourceCut != "" {
			return bad("When verifying a closed forecast, --forecast accepts only verify")
		}
		p, result, err := e.readForecast(w, r.Name)
		if err != nil {
			return err
		}
		if err := p.bindVerification(r); err != nil {
			return err
		}
		return emit("forecast_verified", p, result)
	}
	if r.History == "" {
		r.History = "main"
	}
	if !valid(r.History) || r.History == r.Name || r.At == nil || r.To == nil ||
		*r.At < 0 || *r.At >= *r.To || *r.To > w.Steps {
		return bad("forecast requires different source and new history names, and 0 <= at < to <= total steps")
	}
	if len(r.Input) != 0 || r.Interval < 0 || r.Interval > 86400000 {
		return bad("forecast does not accept resident input; the step interval must be between 0 and 86400000 milliseconds")
	}
	if options.Direction == "" {
		options.Direction = "max"
	}
	if options.Direction != "max" && options.Direction != "min" {
		return bad("forecast direction must be max or min")
	}
	if len(options.LearnFrom) > 32 {
		return bad("forecast may reference at most 32 closed cases")
	}
	var goal forecastGoal
	var declaredRange []float64
	for _, quantity := range w.Quantities() {
		if quantity.Key == options.Metric {
			goal = forecastGoal{quantity.Key, quantity.Unit, options.Direction, *r.At, *r.To}
			declaredRange = quantity.Range
			break
		}
	}
	if goal.Metric == "" {
		return bad("forecast metric must be a readable metric declared by the world")
	}
	change, err := forecastOperation(r.Change)
	if err != nil {
		return err
	}
	against, err := forecastOperation(options.Against)
	if err != nil {
		return err
	}
	if bytes.Equal(change, against) {
		return bad("forecast must compare two different changes")
	}
	for _, op := range []json.RawMessage{change, against} {
		if err := program.allowsOrdinaryFork(goal.At, op); err != nil {
			return bad(err.Error())
		}
	}
	prior := 0.5
	if options.Prior != nil {
		prior = *options.Prior
		if prior < 0 || prior > 1 {
			return bad("forecast prior must be a win probability in [0,1]")
		}
	}
	p := forecastPlan{Version: 1, World: w.ID, Source: r.History, Name: r.Name,
		Goal: goal, Change: change, Against: against, Prior: prior}
	base := filepath.Join(e.Root, w.ID)
	if err := cleanPath(base, p.Source); err != nil {
		return err
	}
	source := filepath.Join(base, p.Source)
	kind, err := timeline.Kind(source)
	if err != nil {
		return err
	}
	if kind != rule(w).Kind {
		return bad("forecast accepts only a completed native source ledger from the current version")
	}

	prepare := func() ([]forecastLearningCase, error) {
		h, err := e.session(w).Verify(source)
		if err != nil {
			return nil, err
		}
		if len(h.States)-1 != goal.At {
			return nil, bad("A forecast can only be made from the current completed last step, not an earlier cut point whose future has already been observed")
		}
		position, digest, _, _ := answerAnchor(h, goal.At)
		if options.ExpectSourceCut != "" && options.ExpectSourceCut != digest {
			return nil, bad("The current source cut does not match the selected preview; run the borrow preview again")
		}
		p.SourceCut = forecastCut{position, digest}
		p.SourceState = forecastDigest(h.States[goal.At])
		p.Before, err = forecastMetric(w, h.States[goal.At], goal.Metric)
		if err != nil {
			return nil, err
		}
		cases, err := e.forecastLearningCases(w, p, options.LearnFrom)
		if err != nil {
			return nil, err
		}
		p.Evidence = make([]forecastEvidence, len(cases))
		for i, learned := range cases {
			p.Evidence[i] = learned.evidence
		}
		p.Probability, p.Selected = forecastChoice(p.Prior, p.Evidence)
		return cases, nil
	}

	// Preview reads the current cut and independently verified old cases only.
	// In particular, do not acquire owned's writer lock or reserve a new case.
	if options.BorrowPreview {
		cases, err := prepare()
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return send(Row{"v": 1, "ok": true, "type": "forecast_borrow_preview", "world": w.ID,
			"proposed_history": p.Name, "committed": false, "forecast": p.borrowPreview(declaredRange, cases)})
	}

	p.ID = nonce()
	p.Research = forecastResearchPrefix + p.ID
	return owned(source, "forecast", func(_ string) error {
		for _, name := range []string{p.Name, p.Research} {
			if err := forecastVacant(filepath.Join(base, name)); err != nil {
				return err
			}
		}
		if _, err := prepare(); err != nil {
			return err
		}
		dir, err := e.forecastFolder(w.ID, p.Name)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(dir), 0700); err != nil {
			return err
		}
		if err := os.Mkdir(dir, 0700); err != nil {
			return fmt.Errorf("forecast: cannot claim new case %q: %w", p.Name, err)
		}
		for _, ancestor := range []string{filepath.Dir(dir), base} {
			if err := syncForecastDirectory(ancestor); err != nil {
				return err
			}
		}
		pin, err := writeForecast(filepath.Join(dir, "prediction.json"), p)
		if err != nil {
			return err
		}
		if err := emit("forecast_prediction", p, Row{"plan": p, "plan_digest": pin}); err != nil {
			return err
		}
		for _, arm := range []string{p.Selected, forecastOther(p.Selected)} {
			if err := ctx.Err(); err != nil {
				return err
			}
			name, operation := p.option(arm)
			branch := r
			branch.Name, branch.Change = name, operation
			check := func(row Row) error {
				if row["type"] == "fork" && (row["parent_digest"] != p.SourceCut.Digest ||
					row["parent"] != p.Source || row["step"] != goal.At) {
					return errors.New("forecast: fork inherited a different cut")
				}
				if row["type"] == "end" && row["step"] != goal.To {
					return errors.New("forecast: fork stopped before settlement")
				}
				return nil
			}
			if err := e.forecastBranch(ctx, w, branch, source, arm == p.Selected, check); err != nil {
				return err
			}
			receipt, err := e.forecastReceipt(w, p, pin, arm, true)
			if err != nil {
				return err
			}
			if _, err := writeForecast(filepath.Join(dir, arm+".json"), receipt); err != nil {
				return err
			}
		}
		result, err := e.forecastSettlement(w, dir, p, pin)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := writeForecast(filepath.Join(dir, "settlement.json"), result); err != nil {
			return err
		}
		return emit("forecast_settled", p, result)
	})
}

func (p forecastPlan) bindVerification(r Request) error {
	if (r.History != "" && r.History != p.Source) || (r.At != nil && *r.At != p.Goal.At) ||
		(r.To != nil && *r.To != p.Goal.To) || len(r.Input) != 0 {
		return bad("Verification parameters do not match the source history or window in the closed case; verification does not accept resident input")
	}
	if len(r.Change) != 0 {
		change, err := forecastOperation(r.Change)
		if err != nil || !bytes.Equal(change, p.Change) {
			return bad("Change does not match the change in the closed case")
		}
	}
	return nil
}

func (e Engine) forecastBranch(ctx context.Context, w pack.World, branch Request, source string, selected bool, emit Emit) error {
	if selected {
		return e.doWithWorld(ctx, "fork", branch, nil, nil, &w, emit)
	}
	// The generated name is never accepted by ordinary history operations.
	// BranchRun nevertheless requires it to be a native sibling of its source.
	if err := cleanPath(e.Root, w.ID, branch.Name); err != nil {
		return err
	}
	branch.History = branch.Name
	dst := filepath.Join(e.Root, w.ID, branch.Name)
	return released(dst, "run", emit, func(ticket string, emit Emit) error {
		return e.drive(ctx, dst, ticket, w, branch, emit, source, nativeRunInput{})
	})
}

func forecastOperation(raw json.RawMessage) (json.RawMessage, error) {
	if err := object(raw); err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

func forecastChoice(prior float64, evidence []forecastEvidence) (float64, string) {
	// Two pseudo-observations represent the caller's prior. A tie is not a
	// strict win for change, even though it has no realized utility difference.
	wins := 0
	for _, priorCase := range evidence {
		if priorCase.Outcome == forecastChange {
			wins++
		}
	}
	p := (2*prior + float64(wins)) / float64(2+len(evidence))
	if p < 0.5 {
		return p, forecastAgainst
	}
	return p, forecastChange
}

func forecastOther(arm string) string {
	if arm == forecastChange {
		return forecastAgainst
	}
	return forecastChange
}

func (p forecastPlan) option(arm string) (string, json.RawMessage) {
	name := p.Research
	if arm == p.Selected {
		name = p.Name
	}
	if arm == forecastChange {
		return name, p.Change
	}
	return name, p.Against
}

func forecastVacant(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return bad("forecast will not overwrite an existing history: " + filepath.Base(path))
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (e Engine) forecastLearningCases(w pack.World, p forecastPlan, names []string) ([]forecastLearningCase, error) {
	// Two target names on the same starting state are controls, not two samples.
	seen := map[string]bool{p.SourceState: true}
	cases := make([]forecastLearningCase, 0, len(names))
	for _, name := range names {
		if !valid(name) || name == p.Name {
			return nil, bad("learn_from may name only other closed cases in this world")
		}
		prior, settled, err := e.readForecast(w, name)
		if err != nil {
			return nil, fmt.Errorf("forecast: cannot learn from %q: %w", name, err)
		}
		if prior.Goal != p.Goal || !bytes.Equal(prior.Change, p.Change) ||
			!bytes.Equal(prior.Against, p.Against) || seen[prior.SourceState] {
			return nil, bad("learn_from cases are duplicated, match the current source state, or differ in target, window, or change: " + name)
		}
		seen[prior.SourceState] = true
		cases = append(cases, forecastLearningCase{
			evidence: forecastEvidence{name, settled.Plan, prior.SourceState, settled.Outcome},
			source:   prior.Source, cut: prior.SourceCut, before: prior.Before,
			changeEnd: settled.Change.EndValue, againstEnd: settled.Against.EndValue,
		})
	}
	return cases, nil
}

func forecastMetric(w pack.World, raw []byte, key string) (float64, error) {
	view, err := answerState(w, raw)
	if err != nil {
		return 0, err
	}
	value, ok := number(view[key])
	if !ok || finite(value) == nil {
		return 0, bad("The selected metric has no available value at this world cut: " + key)
	}
	return value, nil
}

func (p forecastPlan) valid(w pack.World, name string) bool {
	_, invalidID := hex.DecodeString(p.ID)
	if p.Version != 1 || p.World != w.ID || p.Name != name || !valid(p.Source) ||
		p.Source == name || len(p.ID) != 48 || invalidID != nil || p.Research != forecastResearchPrefix+p.ID ||
		p.Goal.At < 0 || p.Goal.At >= p.Goal.To ||
		p.Goal.To > w.Steps || p.SourceCut.Position < 1 || p.Prior < 0 || p.Prior > 1 ||
		(p.Goal.Direction != "min" && p.Goal.Direction != "max") || len(p.Evidence) > 32 ||
		!slices.ContainsFunc(w.Quantities(), func(q pack.Quantity) bool {
			return q.Key == p.Goal.Metric && q.Unit == p.Goal.Unit
		}) {
		return false
	}
	change, err := forecastOperation(p.Change)
	if err != nil || !bytes.Equal(change, p.Change) {
		return false
	}
	against, err := forecastOperation(p.Against)
	if err != nil || !bytes.Equal(against, p.Against) || bytes.Equal(change, against) {
		return false
	}
	seen := map[string]bool{p.SourceState: true}
	for _, prior := range p.Evidence {
		if !valid(prior.Case) || prior.Case == name || seen[prior.State] ||
			(prior.Outcome != forecastTie && prior.Outcome != forecastChange && prior.Outcome != forecastAgainst) {
			return false
		}
		seen[prior.State] = true
	}
	prob, selected := forecastChoice(p.Prior, p.Evidence)
	return prob == p.Probability && selected == p.Selected
}
