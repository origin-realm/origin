// Package precedent makes read-only, opt-in hints from an authorized Oh volume.
package precedent

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"

	"github.com/origin-realm/origin/lab00/counter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const maxCandidates = 16

// Hint points at a current case without carrying material text or a verdict
// for the receiving task. ReceiptType marks a native verification entry;
// the legacy untyped Receipt is an external report's material reference.
type Hint struct {
	Kind         string `json:"kind"`
	Task         string `json:"task"`
	Ticket       oh.Ref `json:"ticket"`
	Receipt      oh.Ref `json:"receipt"`
	ReceiptType  string `json:"receiptType,omitempty"`
	Conditions   string `json:"conditions"`
	Construction string `json:"construction"`
	Boundary     string `json:"boundary"`
}

var taskID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)
var legacyCounterInvocation = regexp.MustCompile(`(?i)^(?:[A-Z]:)?(?:[/\\]?[A-Z0-9._-]+[/\\])*counter(?:\.exe)? check -$`)

// Find looks only in the explicitly authorized shared volume. The caller
// supplies the snapshot for the surrounding handoff. A native read of dir
// must match it; the hints use the newly verified snapshot, never its records.
func Find(ctx context.Context, dir string, s oh.Snapshot, task string) ([]Hint, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if dir == "" || task == "" {
		return nil, errors.New("Precedent search requires an explicit shared volume and current task ID")
	}
	if s.HistoricalRefusal() != "" {
		return nil, errors.New("The shared volume contains a historical verdict that cannot be trusted")
	}
	volume := currentVolume{dir: dir}
	s, err := volume.read(ctx, s)
	if err != nil {
		return nil, err
	}
	rows := s.Rows()
	byTask := make(map[string]oh.Row, len(rows))
	for _, row := range rows {
		byTask[row.Task] = row
	}
	target, ok := byTask[task]
	if !ok {
		return nil, errors.New("The current task does not exist in the shared volume")
	}
	if !targetQuestion(target.Question) || target.Status == oh.Blocked || target.Status == oh.Expired {
		return nil, nil
	}
	archive, err := resident.Open(dir)
	if err != nil {
		return nil, err
	}
	receiving, err := archive.Detail(ctx, s, target)
	if err != nil {
		return nil, err
	}
	machine, ok := receivingMachine(receiving)
	if !ok {
		return nil, nil
	}
	problemTarget := resident.IsProblemRule(target.Question)
	excluded := map[string]bool{task: true}
	needs := append([]string(nil), target.Question.Needs...)
	for len(needs) > 0 {
		id := needs[len(needs)-1]
		needs = needs[:len(needs)-1]
		if !excluded[id] {
			excluded[id] = true
			needs = append(needs, byTask[id].Question.Needs...)
		}
	}

	var candidates []oh.Row
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if excluded[row.Task] || !taskID.MatchString(row.Task) || !sourceCandidate(row) ||
			row.Submission == nil || row.Ticket == "" || row.Claim != nil {
			continue
		}
		if len(candidates) == maxCandidates {
			return nil, errSearchBudget
		}
		candidates = append(candidates, row)
	}
	if _, err := resident.Check(ctx, dir, s); err != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("The shared volume's resident originals or tickets could not be verified")
	}
	var hints []Hint
	for _, row := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		detail, err := archive.Detail(ctx, s, row)
		if err != nil {
			return nil, err
		}
		if hint, ok := sourceHint(s, detail, machine, problemTarget); ok {
			hints = append(hints, hint)
		}
	}
	if _, err := volume.read(ctx, s); err != nil {
		return nil, err
	}
	return hints, nil
}

func manualCounter(q oh.Question) bool {
	contract, err := resident.QuestionContract(q)
	return err == nil && resident.OnlyMaterial(q) && q.Checker == "" && q.MaterialChecker == "" &&
		(contract == "" || contract == resident.CounterCheck)
}

func targetQuestion(q oh.Question) bool {
	if resident.IsProblemRule(q) {
		return true
	}
	contract, err := resident.QuestionContract(q)
	return err == nil && contract == resident.CounterCheck && manualCounter(q)
}

func receivingMachine(d resident.Detail) (string, bool) {
	if resident.IsProblemRule(d.Task.Question) {
		machine, err := counter.ProblemMachine([]byte(d.Original))
		return machine, err == nil
	}
	return targetMachine(d.Original)
}

func sourceCandidate(row oh.Row) bool {
	return row.Status == oh.Passed && nativeRuleQuestion(row.Question) ||
		(row.Status == oh.Failed || row.Status == oh.Passed) && manualCounter(row.Question)
}

func sourceHint(s oh.Snapshot, d resident.Detail, machine string, problemTarget bool) (Hint, bool) {
	switch {
	case nativeRuleQuestion(d.Task.Question):
		return checkedNativeRule(s, d, machine, problemTarget)
	case d.Task.Status == oh.Passed:
		return checkedRule(d, machine)
	default:
		return formatRefusal(d, machine)
	}
}

func targetMachine(original string) (string, bool) {
	fields := exactObject(original, 512, "contract", "machine")
	machine, ok := jsonString(fields["machine"])
	if !ok || !sameString(fields["contract"], resident.CounterCheck) || !validMachine(machine) {
		return "", false
	}
	return machine, true
}

func formatRefusal(d resident.Detail, target string) (Hint, bool) {
	r := d.Receipt
	if !currentReceipt(d) || r.Approved || r.Exit != 0 || !formatDiagnostic(d.Stdout) {
		return Hint{}, false
	}
	source, ok := statisticsMachine(d.Original)
	if !ok || source == target || !boundToOriginal(d) {
		return Hint{}, false
	}
	out, err := counter.Check([]byte(d.Original))
	if !errors.Is(err, counter.ErrRejected) || !formatDiagnostic(string(out)) {
		return Hint{}, false
	}
	return Hint{
		Kind:         "counter-format-refusal",
		Task:         d.Task.Task,
		Ticket:       d.Task.Ticket,
		Receipt:      d.ReceiptRef,
		Conditions:   "The material is a run summary, not a certificate. Even with an exit code of zero, its structured report can still say accepted=false and code=format.",
		Construction: "Check the candidate certificate bytes for this task with the local counter.Check. Treat them as a certificate ready for review only if accepted=true, the verdict meets this task's requirement, and the machine matches. Keep the run summary separate; do not submit it as a certificate.",
		Boundary:     "The prior case independently reproduced only the format rejection of the run summary. An external receipt is not a native check, and an exit code does not contradict that rejection. Neither determines anything about this task's machine. Do not apply this format finding to a different check contract or to material that is already a certificate.",
	}, true
}

func boundToOriginal(d resident.Detail) bool {
	if d.Submission.Body == d.OriginalRef {
		return true
	}
	// The legacy case submitted a report about the original, not the original
	// bytes. Verify its precise input and outcome against the admitted materials;
	// no code, locations or free text from the report are used.
	f := exactObject(d.Body, 8192, "task", "baselineCommit", "command", "stdinSource",
		"originalSha256", "exitCode", "timedOut", "diagnostic", "stderr", "rawStdout",
		"rawStdoutSha256", "ingestionRecommendation", "basis", "evidenceFiles")
	invocation, _ := jsonString(f["command"])
	return legacyCounterInvocation.MatchString(invocation) &&
		sameString(f["task"], d.Task.Task) &&
		sameString(f["baselineCommit"], d.Task.Submission.Commit) &&
		sameString(f["originalSha256"], string(d.OriginalRef)) &&
		sameString(f["rawStdoutSha256"], string(d.Receipt.Stdout)) &&
		sameString(f["rawStdout"], d.Stdout) &&
		string(f["exitCode"]) == "0" && string(f["timedOut"]) == "false" &&
		formatDiagnostic(string(f["diagnostic"]))
}

// Archive.Detail already verifies the journal and referenced materials. Keep
// the exact relationship of the bytes to the receipt visible at the use site.
func currentReceipt(d resident.Detail) bool {
	r := d.Receipt
	return r != nil && d.Submission != nil && d.Task.Submission != nil &&
		d.ReceiptRef != "" && d.Task.Ticket != "" &&
		(r.Contract == "" || r.Contract == resident.CounterCheck) &&
		r.Task == d.Task.Task && r.Submission == d.Task.Ticket &&
		r.Commit == d.Task.Submission.Commit && r.Tree == d.Task.Submission.Tree &&
		r.Input == d.Task.Submission.CheckInput && r.Stdout == oh.BytesDigest([]byte(d.Stdout)) &&
		d.Submission.Original == d.OriginalRef && d.OriginalRef == oh.BytesDigest([]byte(d.Original)) &&
		d.Submission.Body == oh.BytesDigest([]byte(d.Body))
}

func formatDiagnostic(raw string) bool {
	f := exactObject(raw, 256, "accepted", "code")
	return string(f["accepted"]) == "false" && sameString(f["code"], "format")
}

func validMachine(machine string) bool {
	if len(machine) > 155 {
		return false
	}
	_, err := counter.Parse(machine)
	return err == nil
}

func jsonString(raw json.RawMessage) (string, bool) {
	var value string
	ok := len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &value) == nil
	return value, ok
}

func sameString(raw json.RawMessage, want string) bool {
	value, ok := jsonString(raw)
	return ok && value == want
}
