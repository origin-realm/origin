package workroom

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Archive is the verified history as recorded, without changing the actors'
// original display names or interpreting descriptive fields as instructions.
type Archive struct {
	State    string            `json:"state"`
	Verified int               `json:"verified"`
	Steps    []json.RawMessage `json:"steps"`
}

const archiveSchema = "origin.workroom/2"

// The stored shapes include the display-only fields because the old cold
// reader rejected a wrong JSON type even when replay did not use that field.
type jobMetadata struct {
	Schema     string    `json:"schema"`
	ID         string    `json:"id"`
	IntentID   string    `json:"intent_id"`
	Text       string    `json:"text"`
	Model      string    `json:"model"`
	WorldGap   bool      `json:"world_gap"`
	WorldBound bool      `json:"world_bound"`
	Project    string    `json:"project"`
	State      string    `json:"state"`
	Steps      int       `json:"steps"`
	Mode       string    `json:"mode"`
	Next       string    `json:"next"`
	Previous   string    `json:"previous"`
	Base       string    `json:"base"`
	StartedAt  time.Time `json:"started_at"`
	Baseline   string    `json:"baseline"`
	Context    string    `json:"planning_context"`
	Residents  []struct {
		Name  string `json:"name"`
		Doing string `json:"doing"`
	} `json:"residents"`
}

type storedPiece struct {
	Model   string `json:"model"`
	Task    string `json:"task"`
	Effort  string `json:"effort"`
	Minutes int    `json:"minutes"`
	Why     string `json:"why"`
}

type storedStep struct {
	Seq        int           `json:"seq"`
	LedgerNo   int           `json:"ledger_no"`
	StartedSeq int           `json:"started_seq"`
	EventID    string        `json:"event_id"`
	CausedBy   string        `json:"caused_by"`
	Leader     string        `json:"leader"`
	Who        string        `json:"who"`
	Kind       string        `json:"kind"`
	State      string        `json:"state"`
	Read       string        `json:"read"`
	Want       string        `json:"want"`
	ApprovedBy string        `json:"approved_by"`
	Accepted   []storedPiece `json:"accepted"`
	Answer     string        `json:"answer"`
	Next       string        `json:"next"`
	Command    string        `json:"command"`
	Reason     string        `json:"reason"`
	At         time.Time     `json:"at"`
	Plan       *struct {
		Mode     string        `json:"mode"`
		Answer   string        `json:"answer"`
		Fallback bool          `json:"fallback"`
		Say      string        `json:"say"`
		Unknowns []string      `json:"unknowns"`
		Pieces   []storedPiece `json:"pieces"`
	} `json:"plan"`
	Desk *struct {
		Schema      string   `json:"schema"`
		Action      string   `json:"action"`
		Job         string   `json:"job_id"`
		At          string   `json:"occurred_at"`
		Patch       string   `json:"patch_sha256"`
		Attempts    []string `json:"attempts"`
		Next        string   `json:"next_job_id"`
		Unavailable bool     `json:"unavailable"`
	} `json:"desk_event"`
}

type storedFile struct {
	Path   string `json:"path"`
	Change string `json:"change"`
	Diff   string `json:"diff"`
}

type storedResult struct {
	State  string       `json:"state"`
	Mode   string       `json:"mode"`
	Answer string       `json:"answer"`
	Files  []storedFile `json:"files"`
	Note   string       `json:"note"`
	Patch  string       `json:"patch_sha256"`
}

// OpenArchive checks a stopped origin.workroom/2 job. It checks job and
// step linkage, approved schedules and displayed patches, then replays the
// recorded sequence under the version 2 rules. It reads only the ledger and
// fixed siblings, never appends a recovery step, and never visits the project
// or performs the work recorded in the ledger.
func OpenArchive(ctx context.Context, path string) (Archive, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Archive{}, err
	}
	dir := filepath.Clean(path)
	if !info.IsDir() {
		if filepath.Base(dir) != "steps.jsonl" {
			return Archive{}, fmt.Errorf("expected a job directory or steps.jsonl")
		}
		dir = filepath.Dir(dir)
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return Archive{}, err
	}
	var meta jobMetadata
	metadata, err := readArchiveFile(dir, "job.json")
	if err != nil {
		return Archive{}, err
	}
	if err := json.Unmarshal(metadata, &meta); err != nil {
		return Archive{}, fmt.Errorf("job.json: %w", err)
	}
	if err := checkArchiveSchema(metadata, meta.Schema); err != nil {
		return Archive{}, fmt.Errorf("job.json: %w", err)
	}
	if meta.ID != filepath.Base(dir) || meta.IntentID != "" && meta.IntentID != jobIntentID(meta) {
		return Archive{}, fmt.Errorf("job.json: inconsistent job identity")
	}
	b, err := readArchiveFile(dir, "steps.jsonl")
	if err != nil {
		return Archive{}, err
	}
	if len(b) == 0 || b[len(b)-1] != '\n' {
		return Archive{}, fmt.Errorf("steps.jsonl: missing history or incomplete last line")
	}
	if count := bytes.Count(b, []byte{'\n'}); count > maxRecords {
		return Archive{}, fmt.Errorf("steps.jsonl: more than %d steps", maxRecords)
	}
	lines := bytes.Split(b[:len(b)-1], []byte{'\n'})
	steps := make([]storedStep, len(lines))
	archive := Archive{Steps: make([]json.RawMessage, len(lines))}
	state, mode, next := meta.State, meta.Mode, meta.Next
	var answer string
	for i, line := range lines {
		if err := ctx.Err(); err != nil {
			return Archive{}, err
		}
		v := &steps[i]
		if json.Unmarshal(line, v) != nil || v.Seq != i+1 || v.LedgerNo != v.Seq || !v.belongsTo(meta) {
			return Archive{}, fmt.Errorf("step %d: invalid stored step or job linkage", i+1)
		}
		if v.Plan != nil && !intactPieces(v.Plan.Pieces) || v.Accepted != nil && !intactPieces(v.Accepted) {
			return Archive{}, fmt.Errorf("step %d: invalid stored schedule", i+1)
		}
		archive.Steps[i] = line
		if next != "" {
			continue
		}
		if v.Kind == "decision" && v.State == superseded {
			next = v.Next
		}
		if v.Plan != nil {
			mode = "do"
		}
		if v.Kind == "answer" {
			mode, answer = "ask", v.Answer
		}
		switch v.Kind {
		case "intent", "allow", "apply", "decision", "answer":
			state = v.State
		}
	}
	if steps[0].Kind != "intent" || state == "" {
		return Archive{}, fmt.Errorf("steps.jsonl: no opening intent or job state")
	}
	if state == proposed || state == approved {
		return Archive{}, fmt.Errorf("job has not stopped; no recovery step was written")
	}

	var files []storedFile
	if mode == "ask" {
		if state == done && strings.TrimSpace(answer) == "" {
			return Archive{}, fmt.Errorf("completed answer is missing")
		}
	} else {
		var result storedResult
		if readArchiveJSON(dir, "result.json", &result) == nil {
			files = result.Files
		} else if state == done {
			state = interrupted
		}
	}
	if err := verifyStoredSteps(ctx, dir, steps, files); err != nil {
		return Archive{}, err
	}
	archive.State, archive.Verified = state, len(steps)
	return archive, nil
}

// Require an exact discriminator before opening any steps. The typed JSON
// decoder alone would also accept case variants and repeated keys.
func checkArchiveSchema(metadata []byte, schema string) error {
	decoder := json.NewDecoder(bytes.NewReader(metadata))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return errors.New("expected a workroom metadata object")
	}
	seen := false
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		if strings.EqualFold(key.(string), "schema") {
			if seen || key != "schema" {
				return errors.New("expected a single workroom schema key spelled schema")
			}
			seen = true
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return err
		}
	}
	if !seen || schema == "origin.workroom/1" {
		return fmt.Errorf("classic workroom archives require the original version-matched reader; this release expects schema %q", archiveSchema)
	}
	if schema != archiveSchema {
		return fmt.Errorf("unsupported workroom schema %q; this release expects %q", schema, archiveSchema)
	}
	return nil
}

func verifyStoredSteps(ctx context.Context, dir string, steps []storedStep, files []storedFile) error {
	paths := make([]string, 0, len(files))
	for _, file := range files {
		paths = append(paths, file.Path)
	}
	leader := steps[0].Leader
	if leader == "" {
		leader = PlannerName
	}
	records := make([]Record, 0, len(steps))
	var accepted []storedPiece
	started := 0
	for _, v := range steps {
		if v.StartedSeq != 0 {
			if v.StartedSeq < 1 || v.StartedSeq >= v.Seq {
				return fmt.Errorf("step %d: invalid starting step", v.Seq)
			}
			start := steps[v.StartedSeq-1]
			if start.Who != v.Who || start.Kind != v.Kind && !(start.Kind == "apply" && v.Kind == "decision") {
				return fmt.Errorf("step %d: does not match its starting step", v.Seq)
			}
		}
		switch v.Kind {
		case "allow":
			if !intactPieces(v.Accepted) {
				return fmt.Errorf("step %d: approved schedule is missing or invalid", v.Seq)
			}
			accepted = v.Accepted
		case "piece_start":
			if started >= len(accepted) || v.Who != residentName(accepted[started], started+1) || v.Want != accepted[started].Task {
				return fmt.Errorf("step %d: actor or task does not match the approved schedule", v.Seq)
			}
			started++
		case "decision":
			if v.State == done && (started == 0 || started != len(accepted) || len(paths) == 0) {
				return fmt.Errorf("step %d: completed work lacks approved pieces or result paths", v.Seq)
			}
		}
		who := v.Who
		if leader != "" && who == leader && v.Kind != "intent" {
			who = PlannerName
		}
		record := Record{Seq: v.Seq, Who: who, Kind: v.Kind, State: v.State, Read: v.Read, Want: v.Want, ApprovedBy: v.ApprovedBy, EventID: v.EventID, CausedBy: v.CausedBy}
		if v.Kind == "apply" {
			if len(paths) == 0 {
				return fmt.Errorf("step %d: application lacks result paths", v.Seq)
			}
			record.Paths = paths
		}
		records = append(records, record)
	}
	if steps[len(steps)-1].State == adopted {
		if err := verifyStoredPatch(dir, files); err != nil {
			return err
		}
	}
	return Verify(ctx, records)
}

func verifyStoredPatch(dir string, files []storedFile) error {
	if len(files) == 0 {
		return fmt.Errorf("result.json: adopted patch has no files")
	}
	var shown bytes.Buffer
	for _, file := range files {
		if file.Diff == "" {
			return fmt.Errorf("result.json: adopted patch has an empty diff")
		}
		shown.WriteString(file.Diff)
	}
	patch, err := readArchiveFile(dir, "changes.patch")
	if err != nil {
		return err
	}
	if !bytes.Equal(shown.Bytes(), patch) {
		return fmt.Errorf("changes.patch: differs from the result shown for adoption")
	}
	return nil
}

func jobIntentID(meta jobMetadata) string {
	b, _ := json.Marshal([]string{archiveSchema, meta.ID, meta.Text, meta.Model})
	return fmt.Sprintf("job-%x", sha256.Sum256(b))
}

func (v storedStep) belongsTo(meta jobMetadata) bool {
	if meta.IntentID == "" {
		return v.EventID == "" && v.CausedBy == ""
	}
	if v.Seq == 1 {
		return v.Kind == "intent" && v.Who == owner && v.Want == meta.Text && v.EventID == meta.IntentID && v.CausedBy == ""
	}
	return v.Kind != "intent" && v.EventID == "" && v.CausedBy == meta.IntentID
}

func intactPieces(pieces []storedPiece) bool {
	if len(pieces) < 1 || len(pieces) > maxPieces {
		return false
	}
	for _, piece := range pieces {
		if strings.Trim(piece.Model, "-") == "" {
			return false
		}
	}
	return true
}

func residentName(piece storedPiece, number int) string {
	model := strings.TrimRight(piece.Model, "-")
	name := model[strings.LastIndexByte(model, '-')+1:]
	return workerPrefix + strings.ToUpper(name[:1]) + name[1:] + fmt.Sprintf(workerPieceSuffix, number)
}

func readArchiveJSON(dir, name string, dst any) error {
	b, err := readArchiveFile(dir, name)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, dst); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	return nil
}

func readArchiveFile(dir, name string) ([]byte, error) {
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: expected a regular archive file", name)
	}
	return os.ReadFile(path)
}
