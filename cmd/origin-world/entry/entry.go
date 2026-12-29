// Package entry implements the same seven requests for the CLI and localhost.
package entry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/cmd/origin-world/internal/nativeio"
	"github.com/origin-realm/origin/worldpack/pack"
	"github.com/origin-realm/origin/worldpack/timeline"
)

type Row map[string]any
type Emit func(Row) error
type Request struct {
	World         string          `json:"world"`
	History       string          `json:"history"`
	Name          string          `json:"name"`
	Other         string          `json:"other"`
	Where         string          `json:"where"`
	Level         string          `json:"level"`
	Keys          string          `json:"keys"`
	At            *int            `json:"at"`
	From          *int            `json:"from"`
	To            *int            `json:"to"`
	Interval      int             `json:"interval_ms"`
	Input         json.RawMessage `json:"input"`
	Change        json.RawMessage `json:"change"`
	BorrowActions json.RawMessage `json:"borrow_actions"`
	ReplaceInput  json.RawMessage `json:"replace_input"`
	SourceDigest  *string         `json:"source_digest"`
	SeenParent    json.RawMessage `json:"seen_parent"`
	Seat          string          `json:"seat"`
	Provider      string          `json:"provider"`
	Model         string          `json:"model"`
	Limit         string          `json:"limit_usd"`
	Commit        bool            `json:"commit"`
}

type Engine struct {
	Root              string
	sessions          map[string]sessionBinding
	Worlds            []func() pack.World // explicit rules; non-nil replaces the host registry
	WorldDirs         map[string]string   // local directories registered by the host
	Residences        Residences          // host-mounted, read-only Oh volumes
	LocalWinterRuleID string              // explicitly trusted by the local CLI, never by package intake
	LocalTaskRuleID   string              // set only by the CLI task-v1 host adapter
	installedWorlds   []CompiledWorld
	cachedInstalled   bool
	sharedWork        *sharedWork
}

type problem struct{ code, msg, next string }

func (p problem) Error() string { return p.msg }
func bad(s string) error {
	return problem{"invalid", s, "Use list to view worlds, configurable options, and existing histories, then check the parameters."}
}
func Failure(err error) Row {
	p := problem{}
	var localProblem nativeio.Problem
	switch {
	case errors.As(err, &p):
	case errors.As(err, &localProblem):
		p = problem{localProblem.Code, localProblem.Message, localProblem.Next}
	default:
		message := strings.ReplaceAll(err.Error(), "solar ledger: ", "")
		switch {
		case errors.Is(err, chronos.ErrJournalLockTimeout):
			return Row{"v": 1, "type": "error", "ok": false, "code": "busy", "message": "Could not acquire the history lock after one second.", "next": "Please try again later."}
		case errors.Is(err, chronos.ErrJournalOwned):
			return Row{"v": 1, "type": "error", "ok": false, "code": "busy", "message": "This history is running; stop it before verifying the ledger or creating a branch.", "next": "The step just written is available to inspect; use stop to request a stop, then try again."}
		case strings.Contains(message, "parent") && strings.Contains(message, "verify"):
			message = "Parent ledger failed verification: " + message
		case strings.Contains(message, "prefix root differs"):
			message = "Committed ledger content does not match its digest."
		case strings.Contains(message, "truncated"):
			message = "The committed ledger is incomplete."
		case strings.Contains(message, "cut") || strings.Contains(message, "moment"):
			message = "Cannot determine where the complete step was committed: " + message
		case errors.Is(err, os.ErrNotExist):
			message = "History or required data file does not exist: " + message
		}
		p = problem{"history", message, "Use list to check the last committed step. If writing is in progress, check again later. After an interruption, use run to resume; if the ledger is damaged, preserve it and restore from a trusted backup."}
	}
	return Row{"v": 1, "type": "error", "ok": false, "code": p.code, "message": p.msg, "next": p.next}
}

var nativeRootPattern = regexp.MustCompile(nativeio.NativeRootPattern)

func valid(s string) bool { return nativeio.ValidName(s) }
func nonce() string {
	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func strict(b []byte, out any) error { return nativeio.DecodeStrict(b, out) }

// Reject duplicate keys as well as non-object controls. Last-wins would let
// a displayed change and the one accepted by a rule disagree.
func object(b []byte) error {
	d := json.NewDecoder(bytes.NewReader(b))
	t, err := d.Token()
	if err != nil || t != json.Delim('{') {
		return bad("Parameters must be a JSON object, for example {}")
	}
	seen := map[string]bool{}
	for d.More() {
		k, e := d.Token()
		key, ok := k.(string)
		if e != nil || !ok || seen[key] || d.Decode(new(json.RawMessage)) != nil {
			return bad("Duplicate JSON fields or invalid format")
		}
		seen[key] = true
	}
	if _, err = d.Token(); err != nil || d.Decode(new(any)) != io.EOF {
		return bad("Incomplete JSON object or trailing content")
	}
	return nil
}

// CompiledWorld selects a complete law from the host catalogue. Scoped
// and resident capabilities are not fields on a copyable pack.World.
type CompiledWorld struct {
	program func() worldProgram
}

type worldProgram struct {
	world          pack.World
	law            timeline.ScopedLaw
	seat           pack.LocalDecisionSeat
	newIntent      func() pack.IntentFunc
	replayQuestion pack.ReplayQuestionFactory
}

// The fixed installed catalogue binds the reader, parked writer and
// capability declarations to the same factory result.
type sessionBinding struct {
	program      *worldProgram
	reader       *timeline.Session
	parkedWriter *timeline.Session
}

func (p worldProgram) newReader() *timeline.Session {
	return scopedSession(p.world, nil, p.law.ReplayFactory())
}

func (p worldProgram) newWriter() *timeline.Session {
	return scopedSession(p.world, p.law.WriterFactory(), p.law.ReplayFactory())
}

func OrdinaryWorld(create func() pack.World) CompiledWorld {
	return CompiledWorld{program: func() worldProgram {
		return worldProgram{world: create()}
	}}
}

// ScopedWorld takes its projections from one authored law. An ordinary
// Advance already set on the world takes precedence and receives neither
// scoped capability: this entrance never moves a wrapper aside.
func ScopedWorld(create func() (pack.World, timeline.ScopedLaw)) CompiledWorld {
	return CompiledWorld{program: func() worldProgram {
		world, law := create()
		if world.Advance != nil {
			return worldProgram{world: world}
		}
		return bindWorldProgram(world, law, pack.LocalDecisionSeat{}, pack.IntentLaw{})
	}}
}

// ResidentWorld selects a trusted Go program's law and local seat together.
// The ordinary projection alone does not carry that seat.
func ResidentWorld(create func() (pack.World, timeline.ScopedLaw, pack.LocalDecisionSeat)) CompiledWorld {
	return CompiledWorld{program: func() worldProgram {
		world, law, seat := create()
		return bindWorldProgram(world, law, seat, pack.IntentLaw{})
	}}
}

// ResidentIntentWorld registers the author's optional command-local intent law
// alongside the existing resident program. A normal world projection retains
// only the ordinary, independently callable intent check.
func ResidentIntentWorld(create func() (pack.World, timeline.ScopedLaw, pack.LocalDecisionSeat, pack.IntentLaw)) CompiledWorld {
	return CompiledWorld{program: func() worldProgram {
		return bindWorldProgram(create())
	}}
}

// ResidentReplayQuestionWorld opts one native program into a paired replay
// and question only when both were left for the factory to supply. An authored
// override wins; the other projection, if missing, stays standalone.
func ResidentReplayQuestionWorld(create func() (pack.World, timeline.ScopedLaw, pack.LocalDecisionSeat, pack.ReplayQuestionFactory)) CompiledWorld {
	return CompiledWorld{program: func() worldProgram {
		world, law, seat, factory := create()
		if factory == nil || world.Advance != nil {
			return bindWorldProgram(world, law, seat, pack.IntentLaw{})
		}
		missingReplay, missingQuestion := law.ReplayFactory() == nil, seat.Question == nil
		if missingReplay {
			law = law.WithReplay(func() timeline.AdvanceFunc {
				replay, _ := factory(0)
				return replay
			})
		}
		if missingQuestion {
			_, seat.Question = factory(0)
		}
		program := bindWorldProgram(world, law, seat, pack.IntentLaw{})
		if missingReplay && missingQuestion && program.seat.NativeRecord && program.seat.Question != nil {
			program.replayQuestion = factory
		}
		return program
	}}
}

func (p worldProgram) forCommand() worldProgram {
	if p.newIntent != nil {
		if intent := p.newIntent(); intent != nil {
			p.world.StepIntent = intent
		}
		p.newIntent = nil
	}
	return p
}

func bindWorldProgram(world pack.World, law timeline.ScopedLaw, seat pack.LocalDecisionSeat, intent pack.IntentLaw) worldProgram {
	if law.Ordinary() != nil || law.ReplayFactory() != nil {
		if world.Advance != nil {
			return worldProgram{world: world}
		}
		world.Advance = law.Ordinary()
	}
	var newIntent func() pack.IntentFunc
	if world.Advance == nil {
		seat = pack.LocalDecisionSeat{}
	} else if world.StepIntent == nil && intent.Ordinary != nil {
		world.StepIntent, newIntent = intent.Ordinary, intent.New
	}
	return worldProgram{world: world, law: law, seat: seat, newIntent: newIntent}
}

func (registered CompiledWorld) open() (pack.World, timeline.ScopedLaw) {
	program := registered.program()
	return program.world, program.law
}

// New is the compatible standalone projection of the registered world.
func (registered CompiledWorld) New() pack.World {
	world, _ := registered.open()
	return world
}

// NewCompiledEngine installs complete rule selections, including any explicit
// writer and replay capabilities. The ordinary law remains usable on its own.
func NewCompiledEngine(root string, residences Residences, worlds []CompiledWorld) Engine {
	return Engine{Root: root, Residences: residences, installedWorlds: slices.Clone(worlds)}
}

// NewInstalledEngine registers the host's compiled factories. An explicit
// rule override never inherits their public comparison provenance.
func NewInstalledEngine(root string, residences Residences, factories []func() pack.World) Engine {
	var worlds []CompiledWorld
	if factories != nil {
		worlds = make([]CompiledWorld, len(factories))
	}
	for i, create := range factories {
		worlds[i] = OrdinaryWorld(create)
	}
	return Engine{Root: root, Residences: residences, installedWorlds: worlds}
}

func (e Engine) worldFactories() (factories []func() pack.World, installed bool) {
	if e.Worlds != nil {
		return e.Worlds, false
	}
	if e.installedWorlds == nil {
		return nil, false
	}
	factories = make([]func() pack.World, len(e.installedWorlds))
	for i, world := range e.installedWorlds {
		factories[i] = world.New
	}
	return factories, len(factories) != 0
}

// WorldFactories gives the desktop the same catalogue as the command engine.
func (e Engine) WorldFactories() []func() pack.World {
	factories, _ := e.worldFactories()
	return slices.Clone(factories)
}

// Cached shares verified snapshots for the fixed installed catalogue.
// A public Worlds override can change in place, so it always verifies with
// the rule selected for the current operation.
func (e Engine) Cached() Engine {
	if e.Worlds != nil {
		e.sessions = nil
		return e
	}
	return e.cacheFixedWorlds(false)
}

// cacheFixedWorlds also serves BindHandler, which binds its explicit catalogue
// for the life of the desktop and HTTP pair.
func (e Engine) cacheFixedWorlds(parkRuns bool) Engine {
	e.Worlds = slices.Clone(e.Worlds)
	e.sessions = map[string]sessionBinding{}
	e.cachedInstalled = e.Worlds == nil
	bind := func(program worldProgram) {
		id := program.world.ID
		// World selection uses the first matching registration.
		if _, exists := e.sessions[id]; exists {
			return
		}
		binding := sessionBinding{reader: program.newReader()}
		if e.cachedInstalled {
			binding.program = &program
			if parkRuns && program.law.WriterFactory() != nil {
				binding.parkedWriter = program.newWriter().WithParkedWriter()
			}
		}
		e.sessions[id] = binding
	}
	if e.Worlds != nil {
		for _, create := range e.Worlds {
			bind(worldProgram{world: create()})
		}
	} else {
		for _, registered := range e.installedWorlds {
			bind(registered.program())
		}
	}
	return e
}
func (e Engine) cachedBinding(id string) sessionBinding {
	if e.cachedInstalled == (e.Worlds == nil) {
		return e.sessions[id]
	}
	return sessionBinding{}
}

func (e Engine) cachedSession(id string) *timeline.Session {
	return e.cachedBinding(id).reader
}

func (e Engine) session(w pack.World) *timeline.Session {
	if s := e.cachedSession(w.ID); s != nil {
		return s
	}
	return timeline.NewSession(rule(w))
}

// withSession binds only this operation, without replacing the shared cache.
func (e Engine) withSession(id string, session *timeline.Session) Engine {
	binding := e.cachedBinding(id)
	binding.reader = session
	e.cachedInstalled = e.Worlds == nil
	e.sessions = map[string]sessionBinding{id: binding}
	return e
}

func (e Engine) withDeclaredReader(program worldProgram) Engine {
	if program.law.ReplayFactory() == nil {
		return e
	}
	return e.withSession(program.world.ID, program.newReader())
}

func (e Engine) find(id string) (pack.World, error) {
	w, _, err := e.selectWorld(id)
	return w, err
}

func (e Engine) selectWorld(id string) (pack.World, timeline.ScopedLaw, error) {
	program, err := e.selectProgram(id)
	return program.world, program.law, err
}

func (e Engine) selectProgram(id string) (worldProgram, error) {
	if e.Worlds == nil && valid(id) {
		if program := e.cachedBinding(id).program; program != nil {
			return *program, nil
		}
	}
	if e.Worlds != nil {
		for _, makeWorld := range e.Worlds {
			w := makeWorld()
			if w.ID == id && valid(id) {
				return worldProgram{world: w}, nil
			}
		}
	} else {
		for _, registered := range e.installedWorlds {
			program := registered.program()
			if program.world.ID == id && valid(id) {
				return program, nil
			}
		}
	}
	return worldProgram{}, e.Unknown(id)
}

// Unknown names what is installed; a mistyped world must not open something else.
func (e Engine) Unknown(id string) error {
	factories, _ := e.worldFactories()
	names := make([]string, len(factories))
	for i, makeWorld := range factories {
		names[i] = makeWorld().ID
	}
	return bad(fmt.Sprintf("No such world. Available worlds: %s (received %q)", strings.Join(names, ", "), id))
}

func (e Engine) Do(ctx context.Context, op string, r Request, send Emit) error {
	return e.do(ctx, op, r, nil, nil, send)
}

// ShowWithNativePosition includes the native position digest for a single
// historical step without replacing the independently verified head digest.
func (e Engine) ShowWithNativePosition(ctx context.Context, r Request, send Emit) error {
	return e.dispatch(ctx, "show", r, commandCall{shellHistoryDigest: true}, send)
}

// RunWithExpectedRoot is a local host gate, not a field on transport requests.
func (e Engine) RunWithExpectedRoot(ctx context.Context, r Request, expectedRoot string, send Emit) error {
	if !nativeRootPattern.MatchString(expectedRoot) {
		return bad("expected-root must be the full-history ledger root verified by inspect")
	}
	return e.dispatch(ctx, "run", r, commandCall{runExpectedRoot: expectedRoot}, send)
}

// RunWithCheckedRecovery is a local host gate for an existing authored history.
// The verified root is not accepted as a field on a transport request.
func (e Engine) RunWithCheckedRecovery(ctx context.Context, r Request, verifiedRoot string, send Emit) error {
	if !nativeRootPattern.MatchString(verifiedRoot) {
		return bad("Checked recovery requires a verified history root")
	}
	return e.dispatch(ctx, "run", r, commandCall{runRecoveryRoot: verifiedRoot}, send)
}

func (e Engine) do(ctx context.Context, op string, r Request, residentFork *LocalTaskFork, localShow localTaskForkShow, send Emit) error {
	return e.doWithWorld(ctx, op, r, residentFork, localShow, nil, send)
}

// doWithWorld keeps the normal command checks when a compound operation has
// already selected a law and bound its own session.
func (e Engine) doWithWorld(ctx context.Context, op string, r Request, residentFork *LocalTaskFork, localShow localTaskForkShow, selected *pack.World, send Emit) error {
	return e.doWithGenesisImport(ctx, op, r, residentFork, localShow, selected, nil, send)
}

func (e Engine) doWithGenesisImport(ctx context.Context, op string, r Request, residentFork *LocalTaskFork, localShow localTaskForkShow, selected *pack.World, experience *LocalGenesisImport, send Emit) error {
	return e.dispatch(ctx, op, r, commandCall{
		residentFork: residentFork, localShow: localShow, selected: selected, experience: experience,
	}, send)
}

// commandCall keeps host-only inputs out of the versioned command request.
type commandCall struct {
	residentFork       *LocalTaskFork
	localShow          localTaskForkShow
	selected           *pack.World
	experience         *LocalGenesisImport
	recentSourceMatch  string
	shellHistoryDigest bool
	shellSceneRoot     string
	runExpectedRoot    string
	runRecoveryRoot    string
}

func (e Engine) dispatch(ctx context.Context, op string, r Request, call commandCall, send Emit) error {
	residentFork, localShow := call.residentFork, call.localShow
	selected, experience := call.selected, call.experience
	if e.Root == "" {
		return bad("Local library directory must not be empty")
	}
	borrowing := r.BorrowActions != nil
	if borrowing && (op != "fork" || r.History == "") {
		return bad("borrow_actions can only be used with branch and requires an explicitly selected direct-parent history")
	}
	pairedShow := op == "show" && r.Other != ""
	if pairedShow {
		if err := r.validatePairedShow(); err != nil {
			return err
		}
		if localShow != nil {
			return bad("Local-origin reads do not support paired views at the same step.")
		}
	}
	if r.History == "" {
		if op == "compare" && r.At != nil {
			return bad("When explicitly selecting a comparison step, you must specify the direct-parent history and child history in other")
		}
		r.History = "main"
	}
	if !valid(r.History) {
		return bad("History names use 1–63 lowercase letters, digits, underscores, or hyphens, and must start with a letter or digit")
	}
	replacing := r.ReplaceInput != nil
	if replacing && op != "fork" {
		return bad("replace_input is only for branch")
	}
	if r.SourceDigest != nil && (!replacing || !nativeRootPattern.MatchString(*r.SourceDigest)) {
		return bad("source_digest is only for replace_input and must be the full original root at the parent ledger's endpoint")
	}
	var seen *seenParentWitness
	if r.SeenParent != nil {
		if op != "fork" || replacing || borrowing || residentFork != nil || experience != nil ||
			call.recentSourceMatch != "" ||
			r.Model != "" || r.Seat != "" || r.Provider != "" || r.Limit != "" || r.Commit {
			return bad("seen_parent is only for a regular native branch and cannot be combined with other branch modes")
		}
		var err error
		seen, err = parseSeenParent(r.SeenParent)
		if err != nil {
			return err
		}
		if r.At == nil || seen.Through < *r.At {
			return bad("seen_parent requires a verified parent-history step at or after at and the full original root")
		}
	}
	if op == "fork" && r.To == nil && r.Interval != 0 {
		return bad("interval_ms is not needed when creating a branch without advancing it; specify to to advance it")
	}
	if op == "list" {
		return e.list(r.World, func(row Row) error { row["v"] = 1; row["ok"] = true; return send(row) })
	}
	var program worldProgram
	var err error
	if selected != nil {
		program.world = *selected
	} else {
		program, err = e.selectProgram(r.World)
		if err != nil {
			return err
		}
		w := program.world
		if program.law.WriterFactory() != nil && (op == "run" || op == "fork") {
			var session *timeline.Session
			if op == "run" && e.cachedInstalled && e.Worlds == nil {
				session = e.cachedBinding(w.ID).parkedWriter
			}
			if session == nil {
				session = program.newWriter()
			}
			// The shared read cache keeps its own verifier.
			e = e.withSession(w.ID, session)
		} else if e.cachedSession(w.ID) == nil {
			e = e.withDeclaredReader(program)
		}
	}
	// Do not put command-local intent state into a generic selection: a
	// bundle, handoff, or cached catalogue can outlive this operation.
	if replacing || (op == "compare" && r.At != nil) {
		program = program.forCommand()
	}
	w := program.world
	if seen != nil && (w.ID == e.LocalTaskRuleID || w.ID == e.LocalWinterRuleID) {
		return bad("seen_parent is only for a regular native branch, not an explicitly selected local rule")
	}
	emit := func(row Row) error {
		row["v"] = 1
		row["ok"] = true
		row["world"] = w.ID
		if row["history"] == nil {
			row["history"] = r.History
		}
		return send(row)
	}
	for _, n := range []*int{r.From, r.At, r.To} {
		if n != nil && (*n < 0 || *n > w.Steps) {
			return bad(fmt.Sprintf("Step number must be between 0 and %d", w.Steps))
		}
	}
	if seen != nil && seen.Through > w.Steps {
		return bad("seen_parent.through cannot exceed the world's step count")
	}
	if r.Interval < 0 || r.Interval > 86400000 {
		return bad("Step interval must be between 0 and 86400000 milliseconds")
	}
	d := filepath.Join(e.Root, w.ID, r.History)
	if err = cleanPath(e.Root, w.ID, r.History); err != nil {
		return err
	}
	switch op {
	case "stop":
		if err := cleanPath(filepath.Dir(d), ".control", r.History); err != nil {
			return err
		}
		return stop(d, emit)
	case "show":
		if call.shellSceneRoot != "" {
			return e.showSceneWindow(d, w, r, call.shellSceneRoot, emit)
		}
		if pairedShow {
			return e.showPair(d, w, r, emit)
		}
		if localShow != nil {
			return localShow(d, w, r, emit)
		}
		return e.show(d, program, r, call.shellHistoryDigest, emit)
	case "compare":
		return e.compare(d, w, r, emit)
	case "connect":
		return modelUnavailable
	case "run":
		if err := w.Allows(r.Input); err != nil {
			return bad(err.Error())
		}
		return released(d, "run", emit, func(ticket string, emit Emit) error {
			return e.run(ctx, d, ticket, w, r, emit, nativeRunInput{
				expectedRoot: call.runExpectedRoot, recoveryRoot: call.runRecoveryRoot,
			})
		})
	case "fork":
		if kind, _ := timeline.Kind(d); kind != "" {
			if _, old := w.Legacy[kind]; old {
				return bad("Legacy native ledgers can be viewed, verified, and resumed; their creation rules do not support generic branching, and they cannot accept new-version changes")
			}
		}
		if !valid(r.Name) || r.At == nil {
			return bad("Branching requires --at with the number of completed steps and --name with the new history name")
		}
		if err = cleanPath(e.Root, w.ID, r.Name); err != nil {
			return err
		}
		if replacing {
			if r.To == nil || *r.To <= *r.At {
				return bad("replace_input requires an explicitly selected at and a to strictly greater than at")
			}
			if r.Change != nil || r.Input != nil || residentFork != nil || w.ID == e.LocalTaskRuleID ||
				r.Model != "" || r.Seat != "" || r.Provider != "" || r.Limit != "" || r.Commit {
				return bad("replace_input cannot be used with change, input, task, or model parameters")
			}
			if w.StepIntent == nil {
				return bad("This world does not enable replace_input")
			}
		}
		if borrowing {
			if replacing || r.Change != nil || r.Input != nil || r.To != nil || residentFork != nil ||
				r.Model != "" || r.Seat != "" || r.Provider != "" || r.Limit != "" || r.Commit {
				return bad("borrow_actions infers the endpoint from the selected range and cannot be combined with to, change, a replacement step, input, task, or model parameters")
			}
			if w.BorrowInput == nil || w.StepIntent == nil || w.ID == e.LocalWinterRuleID || w.ID == e.LocalTaskRuleID {
				return bad("This built-in world does not enable borrow_actions")
			}
		}
		if len(r.Change) == 0 {
			r.Change = json.RawMessage("{}")
		}
		if w.ID == e.LocalTaskRuleID && isRecordedResidentFork(r.Change) {
			return bad("A plain change cannot specify a resident-initiated branch source; the local receipt-verification entry point must validate it")
		}
		if err := errors.Join(program.allowsOrdinaryFork(*r.At, r.Change), w.Allows(r.Input)); err != nil {
			return bad(err.Error())
		}
		dst := filepath.Join(e.Root, w.ID, r.Name)
		if r.To != nil && *r.To < *r.At {
			return bad("The branch endpoint cannot precede its cut point")
		}
		var native nativeRunInput
		if residentFork != nil || replacing || borrowing || experience != nil {
			session := e.session(w)
			if e.cachedSession(w.ID) == nil {
				e = e.withSession(w.ID, session)
			}
			switch {
			case experience != nil:
				native, err = prepareGenesisImport(ctx, program, session, d, *experience)
			case borrowing:
				native, err = prepareActionBorrow(ctx, session, d, w, r)
			case replacing && call.recentSourceMatch != "":
				native, err = call.prepareInputReplacement(ctx, session, d, w, r)
			case replacing:
				native, err = prepareInputReplacement(ctx, session, d, w, r)
			default:
				native, err = prepareResidentTaskFork(ctx, session, d, w, r, *residentFork)
			}
			if err != nil {
				return err
			}
			if borrowing {
				r.To = &native.borrow.to
			}
		}
		op, last := "fork", "fork"
		if r.To != nil {
			op, last = "run", "end"
		}
		send := func(row Row) error {
			row["history"] = r.Name
			return emit(row)
		}
		write := func() error {
			return releasedAt(dst, op, last, replacing || borrowing, send, func(ticket string, emit Emit) error {
				r.History = r.Name
				return e.drive(ctx, dst, ticket, w, r, emit, d, native)
			})
		}
		if seen == nil {
			return write()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		until := *r.At
		if r.To != nil {
			until = *r.To
		}
		err := e.session(w).WithBranchRunFromSeenParent(d, dst, *r.At, until, seen.Through, seen.Digest, r.Change,
			func(commit func(timeline.Options) (timeline.History, error)) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				native.seenFork = commit
				return write()
			})
		if errors.Is(err, timeline.ErrRootChanged) {
			return forkParentChanged
		}
		return err
	}
	return bad("Command must be one of list, run, stop, show, fork, compare, or connect")
}
func cleanPath(root string, parts ...string) error {
	for _, p := range parts {
		root = filepath.Join(root, p)
		fi, err := os.Lstat(root)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return bad("World and history must be ordinary directories in the local library")
		}
	}
	return nil
}
func rule(w pack.World) timeline.Rule {
	r := w.Rule()
	r.Advance = recordedAdvance(w, w.Advance)
	if w.BorrowInput != nil {
		r.Change = func(at int, previous, change []byte) ([]byte, error) {
			selection, err := decodeActionBorrow(w, at, change)
			if err != nil {
				return nil, err
			}
			if selection != nil {
				change = []byte("{}")
			}
			return w.Change(at, previous, change)
		}
	}
	return r
}

func scopedSession(w pack.World, writer timeline.WriterAdvanceFactory, replay timeline.ReplayAdvanceFactory) *timeline.Session {
	boundWriter := writer
	if writer != nil {
		boundWriter = func() timeline.AdvanceFunc { return recordedAdvance(w, writer()) }
	}
	boundReplay := replay
	if replay != nil {
		boundReplay = func() timeline.AdvanceFunc { return recordedAdvance(w, replay()) }
	}
	return timeline.NewScopedSession(rule(w), boundWriter, boundReplay)
}

func recordedAdvance(w pack.World, advance timeline.AdvanceFunc) timeline.AdvanceFunc {
	return func(step int, prev, input []byte) ([]byte, error) {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(input, &m); err != nil {
			return nil, err
		}
		if _, ok := m["model"]; ok {
			var a decision
			if strict(input, &a) != nil || a.Model == "" || !slices.Contains(w.Seats, a.Seat) || a.Request == "" || object(a.Input) != nil {
				return nil, bad("Model record is incomplete")
			}
			input = a.Input
		}
		return advance(step, prev, input)
	}
}

func (e Engine) list(id string, emit Emit) error {
	worlds := []Row{}
	factories, _ := e.worldFactories()
	for _, newWorld := range factories {
		w := newWorld()
		if id != "" && w.ID != id {
			continue
		}
		if err := cleanPath(e.Root, w.ID); err != nil {
			return err
		}
		root := filepath.Join(e.Root, w.ID)
		items, err := os.ReadDir(root)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		histories := []Row{}
		for _, f := range items {
			if !f.IsDir() || !valid(f.Name()) {
				continue
			}
			d := filepath.Join(root, f.Name())
			step, err := timeline.Head(d)
			if err := cleanPath(root, ".control", f.Name()); err != nil {
				return err
			}
			owner := writer(d)
			delete(owner, "ticket")
			row := Row{"name": f.Name(), "step": step, "writer": owner}
			kind, _ := timeline.Kind(d)
			if _, ok := w.Legacy[kind]; ok {
				row["legacy"] = true
				row["can_fork"] = false
			}
			if err != nil {
				row["step"] = nil
				row["error"] = "Cannot read the committed step; use show to verify or run to recover"
			}
			histories = append(histories, row)
		}
		if w.Controls == nil {
			w.Controls = []pack.Control{}
		}
		if w.Seats == nil {
			w.Seats = []string{}
		}
		item := Row{"id": w.ID, "name": w.Name, "steps": w.Steps, "step_unit": w.StepUnit, "controls": w.Controls, "metrics": w.Metrics, "seats": w.Seats, "histories": histories, "count": len(histories)}
		item["picture"] = w.View != nil
		if w.StepIntent != nil {
			item["replace_input"] = true
			if w.ReplacementOptions != nil {
				item["replace_input_cli"] = "actions"
			}
			if w.BorrowInput != nil {
				item["borrow_actions"] = true
			}
		}
		for key, value := range w.DeclarationCatalog() {
			item[key] = value
		}
		worlds = append(worlds, item)
	}
	if len(worlds) == 0 {
		return e.Unknown(id)
	}
	return emit(Row{"type": "catalog", "worlds": worlds})
}

// Process ownership lives in a Chronos file handle, not in a PID file. A kill
// releases it. A ticket keeps a late stop from stopping a different writer.
func meta(dir, name string) string {
	return filepath.Join(filepath.Dir(dir), ".control", filepath.Base(dir), name)
}
func put(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// released runs fn as the history's writer and sends its closing row only after
// the history has been given back, so a caller told "done" can go on at once.
func released(d, op string, send Emit, fn func(string, Emit) error) error {
	return releasedAt(d, op, "end", false, send, fn)
}
func releasedAt(d, op, closing string, closeOnError bool, send Emit, fn func(string, Emit) error) error {
	var held Row
	err := owned(d, op, func(ticket string) error {
		return fn(ticket, func(row Row) error {
			if row["type"] == closing {
				held = row
				return nil
			}
			return send(row)
		})
	})
	if held == nil || err != nil && !closeOnError {
		return err
	}
	sendErr := send(held)
	if err == nil {
		return sendErr
	}
	return errors.Join(err, sendErr)
}
func owned(d, op string, fn func(string) error) (err error) {
	if err = cleanPath(filepath.Dir(d), ".control", filepath.Base(d)); err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(meta(d, "lock")), 0700); err != nil {
		return err
	}
	lock, err := chronos.OpenPersistentLedger(meta(d, "lock"))
	if err != nil {
		return problem{"busy", "Could not acquire write access to the history.", "Use ls to identify the writer or check local library permissions."}
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	ticket := nonce()
	if err = put(meta(d, "writer"), Row{"pid": os.Getpid(), "ticket": ticket, "op": op}); err != nil {
		return err
	}
	defer os.Remove(meta(d, "writer"))
	defer os.Remove(meta(d, ticket))
	return fn(ticket)
}
func writer(d string) Row {
	if !errors.Is(chronos.WithJournalReadOwnership(meta(d, "lock"), func() error { return nil }), chronos.ErrJournalOwned) {
		return nil
	}
	b, err := os.ReadFile(meta(d, "writer"))
	var row Row
	if err != nil || json.Unmarshal(b, &row) != nil {
		return Row{"op": "busy"}
	}
	return row
}
func stop(d string, emit Emit) error {
	row := writer(d)
	ticket, _ := row["ticket"].(string)
	requested := row["op"] == "run" && len(ticket) == 48 && valid(ticket)
	if requested {
		if err := os.WriteFile(meta(d, ticket), nil, 0600); err != nil {
			return err
		}
	}
	return emit(Row{"type": "stop", "requested": requested})
}

var stopped = errors.New("stopped")
var finished = errors.New("world finished")

func wait(ctx context.Context, d, ticket string, delay time.Duration) error {
	end := time.Now().Add(delay)
	for {
		if ctx.Err() != nil {
			return stopped
		}
		_, err := os.Stat(meta(d, ticket))
		if err == nil {
			return stopped
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if left := time.Until(end); left <= 0 {
			return nil
		} else {
			time.Sleep(min(left, 25*time.Millisecond))
		}
	}
}

// nativeRunInput carries gates prepared by the entry layer, never by callers.
type nativeRunInput struct {
	expectedRoot string
	recoveryRoot string
	prepare      func([]byte) ([]byte, error) // native encoding after ordinary action admission

	seenFork           func(timeline.Options) (timeline.History, error)
	expectedForkPrefix string
	expectedForkHead   string
	forkChange         []byte
	forkParent         os.FileInfo
	genesisSourceRoot  string
	replacement        *inputReplacement
	borrow             *actionBorrow
}

func (n nativeRunInput) replay() *inputReplay {
	if n.replacement != nil {
		return &n.replacement.inputReplay
	}
	if n.borrow != nil {
		return &n.borrow.inputReplay
	}
	return nil
}

func (e Engine) run(ctx context.Context, d, ticket string, w pack.World, r Request, emit Emit, native nativeRunInput) error {
	if _, err := os.Stat(meta(d, "seat.json")); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return modelUnavailable
	}
	if len(r.Input) > 0 {
		var m map[string]any
		if json.Unmarshal(r.Input, &m) != nil {
			return bad("Input must be a JSON object")
		}
		if _, ok := m["model"]; ok {
			return bad("Model attribution in input is not supported in this version")
		}
	}
	return e.drive(ctx, d, ticket, w, r, emit, "", native)
}
func (e Engine) drive(ctx context.Context, d, ticket string, w pack.World, r Request, emit Emit, src string, native nativeRunInput) error {
	to := w.Steps
	if src != "" {
		to = *r.At
	}
	if r.To != nil {
		to = *r.To
	}
	checkFinished := func(state []byte) error {
		if w.Finished == nil {
			return nil
		}
		done, err := w.Finished(state)
		if err == nil && done {
			return finished
		}
		return err
	}
	replay := native.replay()
	first := true
	opts := timeline.Options{
		Before: func(step int, prev []byte) ([]byte, error) {
			var delay time.Duration
			if !first {
				delay = time.Duration(r.Interval) * time.Millisecond
			}
			if err := wait(ctx, d, ticket, delay); err != nil {
				return nil, err
			}
			if err := checkFinished(prev); err != nil {
				return nil, err
			}
			if replay != nil {
				first = false
				return replay.input(w, step, prev)
			}
			manual := first && len(r.Input) > 0
			first = false
			if manual {
				// Only the door asks; a replayed step takes its input as recorded.
				if err := w.AllowsInput(step, prev, r.Input); err != nil {
					return nil, bad(err.Error())
				}
				if native.prepare != nil {
					return native.prepare(r.Input)
				}
				return r.Input, nil
			}
			return []byte("{}"), nil
		},
		After: func(step, pos int, state []byte) error {
			if replay != nil {
				replay.step, replay.position = step, pos
			}
			view, err := answerState(w, state)
			if err != nil {
				return err
			}
			if err := emit(Row{"type": "step", "step": step, "position": pos, "state": view}); err != nil {
				return err
			}
			return checkFinished(state)
		},
	}
	var err error
	if src != "" {
		opts.AfterFork = func(v timeline.Event, b []byte) error {
			if replay != nil {
				replay.step, replay.position = v.Step, v.Position
				replay.fork = v
				if !bytes.Equal(replay.base, b) {
					return errors.New("State differs before and after an empty-change branch; no child-ledger inputs were reapplied")
				}
			}
			state, err := answerState(w, b)
			if err != nil {
				return err
			}
			row := Row{"type": "fork", "history": r.Name, "parent": v.Parent, "step": v.Step, "change": r.Change, "parent_digest": v.Digest, "position": v.Position, "state": state}
			if native.borrow != nil {
				row["borrow_actions"] = &native.borrow.selection
			}
			if native.genesisSourceRoot != "" {
				row["lesson_source_root"] = native.genesisSourceRoot
			} else if native.expectedForkPrefix != "" && replay == nil {
				_, source, err := DecodeRecordedTaskFork(v.Payload)
				if err != nil {
					return err
				}
				row["source"] = source
			}
			return emit(row)
		}
		session := e.session(w)
		var book timeline.History
		if native.seenFork != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
			_, err = native.seenFork(opts)
		} else if native.expectedForkPrefix != "" {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := localSameBook(src, native.forkParent); err != nil {
				return err
			}
			if native.expectedForkHead != "" {
				book, err = session.BranchRunWithExpectedHead(src, d, *r.At, to, native.expectedForkPrefix, native.expectedForkHead, native.forkChange, opts)
				if errors.Is(err, timeline.ErrRootChanged) {
					return recentReplacementChanged
				}
			} else {
				book, err = session.BranchRunWithExpectedPrefix(src, d, *r.At, to, native.expectedForkPrefix, native.forkChange, opts)
			}
		} else {
			_, err = session.BranchRun(src, d, *r.At, to, r.Change, opts)
		}
		if native.replacement != nil {
			return native.replacement.finish(session, d, book, err, emit)
		}
		if borrow := native.borrow; borrow != nil {
			return replay.finish(session, d, book, err, emit, "borrow_actions", Row{
				"selection": &borrow.selection, "target_from": borrow.at + 1, "target_to": borrow.to,
			})
		}
		if r.To == nil {
			return err
		}
	} else {
		kind, readErr := timeline.Kind(d)
		if readErr != nil {
			return readErr
		}
		if kind != "" && w.Finished != nil {
			// Even a no-op run must not open a law-switched cut without its file.
			head, err := timeline.Head(d)
			if err == nil && head == to {
				if _, err := e.session(w).Verify(d); err != nil {
					return err
				}
			}
		}
		if kind == "" && len(r.Input) > 0 && to > 0 {
			// Ask before there is a book: a refused first step must not leave one.
			start, err := w.Initial()
			if err != nil {
				return err
			}
			if err := w.AllowsInput(1, start, r.Input); err != nil {
				return bad(err.Error())
			}
		}
		if legacy, ok := w.Legacy[kind]; ok {
			if native.recoveryRoot != "" {
				return bad("Checked recovery requires the selected modern authored history")
			}
			var previous []byte
			// Resume replays the original law. Keep only the immediately preceding
			// physics frame so a projected legacy stream uses the correct units.
			before, after := opts.Before, opts.After
			opts.Before = func(step int, prev []byte) ([]byte, error) { previous = prev; return before(step, prev) }
			opts.After = func(step, pos int, state []byte) error {
				if legacy.Project != nil {
					projected, err := legacy.Project(previous, state, false)
					if err != nil {
						return err
					}
					state = projected
				}
				return after(step, pos, state)
			}
			_, err = timeline.RunWith(d, legacy.Rule, to, opts)
		} else {
			session := e.session(w)
			switch {
			case native.recoveryRoot != "":
				_, err = session.RunWithCheckedRecovery(d, to, native.recoveryRoot, opts)
			case native.expectedRoot != "":
				_, err = session.RunWithExpectedRoot(d, to, native.expectedRoot, opts)
			default:
				_, err = session.RunWith(d, to, opts)
			}
		}
	}
	reason := "reached"
	if errors.Is(err, stopped) {
		reason = "stopped"
	} else if errors.Is(err, finished) {
		reason = "done"
	} else if err != nil {
		return err
	}
	step, err := timeline.Head(d)
	if err != nil {
		return err
	}
	return emit(Row{"type": "end", "step": step, "reason": reason})
}
func Invalid(text string) error { return bad(text) }
