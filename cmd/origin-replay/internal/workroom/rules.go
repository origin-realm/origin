package workroom

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

// PlannerName is the single build-time display name (-ldflags -X).
// A commission keeps its original spelling if a later build changes it.
var PlannerName = "OH"
var planner = PlannerName

// The English archive has its own versioned vocabulary. Descriptive text
// in a record is evidence, not executable code.
const (
	owner = "Owner"
	desk  = "Workroom"

	workerPrefix      = "Codex · "
	workerPieceSuffix = " (piece %d)"

	proposed         = "proposed"
	approved         = "approved"
	done             = "done"
	adopted          = "adopted"
	failed           = "failed"
	discarded        = "discarded"
	writebackStopped = "writeback-stopped"
	interrupted      = "interrupted"
	superseded       = "superseded"

	confirmedPlan = "Owner confirmed the plan"
	startDirectly = "Owner chose to start immediately"
	writeOK       = "Owner chose to adopt"
	declined      = "Owner declined"
	stopWriteback = "Owner chose to stop local writeback only"
	changedTerms  = "Owner changed the request"
)

type phase string

const (
	requested   phase = "requested"
	inspecting  phase = "inspecting"
	awaiting    phase = "awaiting-approval"
	working     phase = "working"
	pieceFailed phase = "piece-failed"
	offered     phase = "offered"
	writing     phase = "writing"
	closed      phase = "closed"
)

type progress struct {
	Seq    int
	Phase  phase
	Worker string
	Pieces int
}

type recordedAction struct {
	Record Record `json:"record"`
}

func verb(v Record) spec.VerbID {
	switch v.Kind {
	case "intent":
		return commission
	case "inspect":
		return inspect
	case "plan":
		return plan
	case "allow":
		return approve
	case "piece_start":
		return claim
	case "command_execution", "file_change", "agent_message", "verify":
		return activity
	case "piece_end":
		return submit
	case "answer":
		return deliver
	case "apply":
		return requestWrite
	case "decision":
		switch v.State {
		case done:
			return deliver
		case adopted:
			return adopt
		case failed, interrupted, discarded, superseded, writebackStopped:
			return abandon
		}
	}
	return ""
}

func adjudicate(iv genesis.LawInvocation) (genesis.LawImplementationResult, error) {
	var action recordedAction
	if err := json.Unmarshal(iv.Prayer.Payload, &action); err != nil {
		return genesis.LawImplementationResult{}, err
	}
	var current progress
	encoded, err := json.Marshal(iv.Reads[progressPath])
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	if err := json.Unmarshal(encoded, &current); err != nil {
		return genesis.LawImplementationResult{}, err
	}
	roster, ok := iv.Reads[rosterPath].(map[string]any)
	if !ok {
		return genesis.LawImplementationResult{}, errors.New("invalid workroom participant roster")
	}
	v := action.Record
	if iv.Prayer.Origin != spec.OriginResidentWill || roster[string(iv.Subject.SelfID)] != v.Who || verb(v) != iv.Prayer.VerbID ||
		v.Seq != current.Seq+1 || v.Seq != int(iv.Moment)+1 || !current.accept(iv.Prayer.VerbID, v) {
		return genesis.LawImplementationResult{}, genesis.Refuse(genesis.DenialPreconditionUnsatisfied, "record does not fit the workroom's history")
	}
	current.Seq = v.Seq
	return genesis.LawImplementationResult{Values: map[string]any{progressPath: map[string]any{
		"Seq": current.Seq, "Phase": string(current.Phase), "Worker": current.Worker, "Pieces": current.Pieces,
	}}}, nil
}

func (p *progress) accept(action spec.VerbID, v Record) bool {
	if p.Phase == closed || action != requestWrite && len(v.Paths) != 0 {
		return false
	}
	switch action {
	case commission:
		return p.advance(p.Phase == "" && v.Who == owner && v.State == proposed, requested)
	case inspect:
		return p.advance(p.Phase == requested && v.Who == planner && v.State == approved, inspecting)
	case plan:
		return p.advance(p.Phase == inspecting && v.Who == planner && v.State == proposed, awaiting)
	case approve:
		return p.advance(p.Phase == awaiting && v.Who == owner && v.State == approved &&
			(v.ApprovedBy == confirmedPlan || v.ApprovedBy == startDirectly), working)
	case claim:
		// The worker name carries the index in the approved schedule. Moving
		// a whole start/end pair ahead of its slot is still out of order.
		model, isCodex := strings.CutPrefix(v.Who, workerPrefix)
		model, inOrder := strings.CutSuffix(model, fmt.Sprintf(workerPieceSuffix, p.Pieces+1))
		if p.Phase != working || p.Worker != "" || p.Pieces >= maxPieces || v.State != approved ||
			!isCodex || !inOrder || model == "" {
			return false
		}
		p.Worker = v.Who
		return true
	case activity:
		// The desk checks the original independently after planning and
		// after the workers stop, including when a piece itself failed.
		if v.Kind == "verify" {
			return v.Who == desk && (v.State == done || v.State == failed) &&
				(p.Phase == requested || p.Phase == inspecting || p.Phase == working || p.Phase == pieceFailed)
		}
		// Commands and messages are observations, including failed/denied
		// activity. They cannot advance a job to delivery or request a write.
		if !(p.Phase == inspecting && v.Who == planner || p.Phase == working && v.Who == p.Worker) {
			return false
		}
		return v.State == approved || v.State == done || v.State == failed || v.Kind == "agent_message" && v.State == proposed
	case submit:
		if p.Phase != working || v.Who != p.Worker || (v.State != done && v.State != failed) {
			return false
		}
		p.Worker = ""
		if v.State == failed {
			p.Phase = pieceFailed
		} else {
			p.Pieces++
		}
		return true
	case deliver:
		if v.Kind == "answer" {
			return p.advance(p.Phase == inspecting && v.Who == planner && (v.State == done || v.State == failed), closed)
		}
		return p.advance(p.Phase == working && p.Worker == "" && p.Pieces > 0 && v.Who == desk, offered)
	case requestWrite:
		return p.advance(p.Phase == offered && v.Who == desk && v.State == approved &&
			v.ApprovedBy == writeOK && projectPaths(v.Paths), writing)
	case adopt:
		return p.advance(p.Phase == writing && v.Who == desk && v.ApprovedBy == writeOK, closed)
	case abandon:
		if p.Phase == "" || v.Who != desk {
			return false
		}
		switch v.State {
		case failed, interrupted:
			return p.advance(p.Phase != offered && (p.Phase != writing || v.ApprovedBy == writeOK), closed)
		case discarded:
			return p.advance(p.Phase != writing && v.ApprovedBy == declined, closed)
		case writebackStopped:
			return p.advance(p.Phase == offered && v.ApprovedBy == stopWriteback, closed)
		case superseded:
			return p.advance(p.Phase != writing && v.ApprovedBy == changedTerms, closed)
		}
	}
	return false
}

func (p *progress) advance(ok bool, next phase) bool {
	if ok {
		p.Phase = next
		if next == closed {
			p.Worker = ""
		}
	}
	return ok
}

// Adoption paths are the slash-separated Git result paths, not paths parsed
// out of messages or commands. This is lexical only: no filesystem resolves
// a link, opens a project, or grants a real write during replay.
func projectPaths(paths []string) bool {
	if len(paths) == 0 {
		return false
	}
	for _, name := range paths {
		if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:\x00") {
			return false
		}
		for _, part := range strings.Split(name, "/") {
			if strings.EqualFold(strings.TrimRight(part, ". "), ".git") {
				return false
			}
			// Reject parent/current-directory aliases with trailing spaces on Windows.
			switch strings.TrimRight(part, " ") {
			case "", ".", "..":
				return false
			}
		}
	}
	return true
}

var errInvalidHistory = errors.New("invalid workroom history")
