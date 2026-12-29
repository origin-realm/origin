package house

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"unicode/utf8"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/worldpack/oh"
)

func printPacket(ctx context.Context, dir, id string, raw bool, output io.Writer) error {
	l, err := readJournal(dir, false)
	if err != nil {
		return err
	}
	claim, ok := l.last("packet-claim", id)
	if !ok {
		return errors.New("this task has no claim from which to reconstruct a packet")
	}
	if claim.Line <= 1 || l.rows[0].Kind != "volume" {
		return errors.New("the resident volume header is unavailable")
	}
	lib, err := openLibrary(dir, false)
	if err != nil {
		return err
	}
	var cfg volume
	if err := lib.get(ctx, l.rows[0].Ref, &cfg); err != nil {
		return err
	}
	var source []sourceFile
	if err := lib.get(ctx, cfg.Source, &source); err != nil {
		return err
	}
	data, err := rebuildClaimPacket(ctx, lib, cfg, source, claim, l.rows)
	if err != nil {
		return err
	}
	fmt.Fprintf(output, "%s (claim line %d), digest %s\n", id, claim.Line, claim.Ref)
	if raw {
		_, err = fmt.Fprintln(output, string(data))
	}
	return err
}

func rebuildClaimPacket(ctx context.Context, lib library, cfg volume, source []sourceFile, claim event, rows []event) ([]byte, error) {
	p, err := buildPacket(ctx, lib, cfg, source, claim, rows[:claim.Line-1])
	if err != nil {
		return nil, err
	}
	data, ref, err := packetBytes(p)
	if err != nil {
		return nil, err
	}
	if ref != claim.Ref {
		return nil, fmt.Errorf("the reconstructed packet digest does not match claim line %d", claim.Line)
	}
	return data, nil
}

// A reviewer needs the original question and evidence, not the author's note.
type reviewEvidence struct {
	Submission oh.Ref        `json:"submission_ticket"`
	Question   oh.Question   `json:"question"`
	Digest     bridge.Digest `json:"submission_digest"`
	Evidence   []citation    `json:"evidence"`
	Source     []sourceFile  `json:"source"`
	Conclusion string        `json:"conclusion,omitempty"`
}

func (h *host) reviewEvidence(row oh.Row, t task, answer work) reviewEvidence {
	return reviewEvidence{
		Submission: row.Ticket, Question: t.Question, Digest: bridge.Digest("sha256:" + string(row.Submission.CheckInput)),
		Evidence: answer.Evidence, Source: h.source, Conclusion: answer.Conclusion,
	}
}

func printPendingReview(ctx context.Context, dir, id string, output io.Writer) error {
	return withHost(ctx, options{dir: dir, reviewOnly: true}, output, func(h *host) error {
		row := h.rows()[id]
		if row.Status != oh.Pending || row.Submission == nil {
			return errors.New("this task has no submission pending review")
		}
		t, _ := findTask(h.config.Tasks, id)
		answer, err := h.submittedAnswer(ctx, t, *row.Submission)
		if err != nil {
			return err
		}
		p := struct {
			reviewEvidence
			Task   string   `json:"task"`
			Words  string   `json:"question_text"`
			Commit string   `json:"commit"`
			Tree   string   `json:"tree"`
			By     oh.Actor `json:"submitted_by"`
		}{h.reviewEvidence(row, t, answer), id, t.Question.Words, row.Submission.Commit, row.Submission.Tree, row.Submission.By}
		return json.NewEncoder(output).Encode(p)
	})
}

func packetBytes(p packet) ([]byte, bridge.Digest, error) {
	data, err := json.Marshal(p)
	return data, bridge.DigestBytes(data), err
}

func buildPacket(ctx context.Context, lib library, cfg volume, source []sourceFile, claim event, before []event) (packet, error) {
	rules := cfg.Rules
	if claim.Deep && rules == legacyHouseRules {
		rules = houseRules // New claims in an old volume use current rules; old claims stay exact.
	}
	p := packet{Rules: rules, Tools: cfg.Tools, Source: source, Who: claim.Who, Family: claim.Family, Model: claim.Model, Through: len(before), Present: cfg.Present}
	if cfg.Paged {
		p.Source, p.Index = nil, lineIndex(source)
	}
	if len(before) != 0 {
		p.Volume = before[0].Ref
	}
	t, ok := findTask(cfg.Tasks, claim.Task)
	if !ok {
		return p, errors.New("the claim does not identify an original question")
	}
	p.Task = t
	if cfg.WaitByTopic {
		for _, e := range before {
			if e.Kind == "wake" && e.Wake == claim.Wake && e.Who == claim.Who {
				p.WaitCandidates, p.Return = waitCandidates(cfg.Tasks, e.Picks, t.ID), e.Return
				break
			}
		}
	}
	latest := map[string]event{}
	handed := map[string]event{}
	var lastNote event
	for _, e := range before {
		switch e.Kind {
		case "wake":
			if e.Who == claim.Who {
				p.Wake++
			}
		case "submit":
			if e.Ref.Validate() == nil && e.Reason == "" {
				handed[e.Task] = e
				if e.Who == claim.Who {
					lastNote = e
				}
			}
		case "review", "return", "retract":
			if e.Task == claim.Task && e.Reason != "" {
				p.Previous = append(p.Previous, episode{e.Task, e.Kind, e.Reason})
			}
		}
		if e.Kind == "question" || e.Kind == "submit" || e.Kind == "review" || e.Kind == "return" || e.Kind == "retract" {
			latest[e.Task] = e
		}
	}
	if lastNote.Ref != "" {
		var answer work
		if err := lib.get(ctx, lastNote.Ref, &answer); err != nil {
			return p, err
		}
		p.Note = answer.Note
	}
	seen := map[string]bool{}
	for i := len(before) - 1; i >= 0 && len(p.Experience) < 8; i-- {
		e := before[i]
		if e.Kind != "packet-claim" || e.Who != claim.Who || e.Task == claim.Task || seen[e.Task] {
			continue
		}
		outcome := latest[e.Task]
		if outcome.Line <= e.Line || (outcome.Kind != "review" && outcome.Kind != "return" && outcome.Kind != "retract") {
			continue
		}
		seen[e.Task] = true
		p.Experience = append(p.Experience, episode{e.Task, outcome.Kind, outcome.Reason})
		item := handed[e.Task]
		if len(p.Skills) < 3 && outcome.Kind == "review" && outcome.Reason == "passed" && item.Who == claim.Who {
			dep, err := readDependence(ctx, lib, cfg, item)
			if err != nil {
				return p, err
			}
			p.Skills = append(p.Skills, dep)
		}
	}
	for _, dependency := range t.Question.Needs {
		found := handed[dependency]
		if latest[dependency].Kind != "review" || latest[dependency].Reason != "passed" || found.Ref.Validate() != nil {
			return p, fmt.Errorf("prerequisite %s has no verified original", dependency)
		}
		dep, err := readDependence(ctx, lib, cfg, found)
		if err != nil {
			return p, err
		}
		p.Uses = append(p.Uses, dep)
	}
	if claim.Handoff {
		var history []event
		for _, e := range before {
			if e.Kind == "submit" && e.Who == claim.Who && e.Ref.Validate() == nil && e.Reason == "" {
				history = append(history, e)
			}
		}
		if len(history) != 0 {
			p.Note, p.Skills = "", nil // Complete results replace duplicate excerpts.
		}
		var err error
		p.Handoff, p.Archived, err = FitHandoff(history, func(e event) (handoffResult, error) {
			return resultAt(ctx, lib, cfg, e)
		}, func(e event) int { return e.Line }, func(results []handoffResult, omitted []int) ([]byte, error) {
			p.Handoff, p.Archived = results, omitted
			return taskPromptBytes(p)
		})
		if err != nil {
			return p, err
		}
	}
	return p, nil
}

func resultAt(ctx context.Context, lib library, cfg volume, row event) (handoffResult, error) {
	t, ok := findTask(cfg.Tasks, row.Task)
	if !ok {
		return handoffResult{}, errors.New("the submission record has no original question")
	}
	var answer work
	err := lib.get(ctx, row.Ref, &answer)
	return handoffResult{row.Line, row.Ref, t, answer}, err
}

func readDependence(ctx context.Context, lib library, cfg volume, entry event) (dependence, error) {
	var answer work
	if err := lib.get(ctx, entry.Ref, &answer); err != nil {
		return dependence{}, err
	}
	t, _ := findTask(cfg.Tasks, entry.Task)
	return dependence{Task: entry.Task, Digest: entry.Ref, Evidence: answer.Evidence, Check: t.Question.Check, Conclusion: answer.Conclusion}, nil
}

func findTask(tasks []task, id string) (task, bool) {
	i := slices.IndexFunc(tasks, func(t task) bool { return t.ID == id })
	if i < 0 {
		return task{}, false
	}
	return tasks[i], true
}

func commonPrompt(p packet) ([]block, error) {
	v := struct {
		Rules  string       `json:"rules"`
		Tools  []tool       `json:"tools"`
		Source []sourceFile `json:"source,omitempty"`
		Index  []fileLines  `json:"index,omitempty"`
	}{p.Rules, p.Tools, p.Source, p.Index}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return []block{{Type: "text", Text: string(b), Cache: &cacheControl{Type: "ephemeral"}}}, nil
}

func proposalPrompt(notes []task, prior []event) (string, error) {
	type topic struct {
		ID, Words string
		Previous  string `json:"previous,omitempty"`
	}
	list := make([]topic, 0, len(notes))
	for _, candidate := range notes {
		list = append(list, topic{candidate.ID, candidate.Question.Words, lastSelectionOutcome(candidate.ID, prior)})
	}
	b, err := json.Marshal(list)
	return string(b), err
}

// TaskPreview bounds display text without substituting it for the original.
func TaskPreview(words string) string {
	const limit = 180 // JSON-encoded text, including escapes and the ellipsis.
	if data, _ := json.Marshal(words); len(data) <= limit {
		return words
	}
	end := min(len(words), limit-len("…")-2)
	for end < len(words) && !utf8.RuneStart(words[end]) {
		end--
	}
	for {
		preview := words[:end] + "…"
		if data, _ := json.Marshal(preview); len(data) <= limit {
			return preview
		}
		_, size := utf8.DecodeLastRuneInString(words[:end])
		end -= size
	}
}

func lastSelectionOutcome(id string, prior []event) string {
	for i := len(prior) - 1; i >= 0; i-- {
		row := prior[i]
		if row.Task != id {
			continue
		}
		switch row.Kind {
		case "retract":
			return "the previous attempt did not produce a submission"
		case "submit":
			return ""
		}
	}
	return ""
}

func taskPrompt(p packet) (string, error) {
	b, err := taskPromptBytes(p)
	if err == nil && len(b) > HandoffBytes {
		return "", errHandoffTooLarge
	}
	return string(b), err
}

func taskPromptBytes(p packet) ([]byte, error) {
	p.Source, p.Index, p.Rules, p.Tools = nil, nil, "", nil
	return json.Marshal(p)
}

func prompt(s string) message {
	return message{Role: "user", Content: []block{{Type: "text", Text: s}}}
}

func printArchivedResult(ctx context.Context, dir string, rows []event, line int, output io.Writer) error {
	if line <= 1 || line > len(rows) || rows[0].Kind != "volume" || rows[line-1].Kind != "submit" {
		return errors.New("that ledger line has no complete submission")
	}
	lib, err := openLibrary(dir, false)
	if err != nil {
		return err
	}
	var cfg volume
	if err := lib.get(ctx, rows[0].Ref, &cfg); err != nil {
		return err
	}
	result, err := resultAt(ctx, lib, cfg, rows[line-1])
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(result)
}

func stripDigest(ref bridge.Digest) oh.Ref { return oh.Ref(strings.TrimPrefix(string(ref), "sha256:")) }
