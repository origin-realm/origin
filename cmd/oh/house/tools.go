package house

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

type tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"input_schema"`
	Strict      bool            `json:"strict,omitempty"`
}

const (
	handIn       = "hand_in"
	handInMisses = 3 // Rejected hand-ins before the wake is given up.
)

// New volumes hand in through a tool. Old volumes keep their own stored list,
// including run_check, and the final JSON message.
func handsIn(list []tool) bool {
	return slices.ContainsFunc(list, func(t tool) bool { return t.Name == handIn })
}

var tools = []tool{
	{"search", "Search a directory, file, or the entire volume using a regular expression. Return paths, line numbers, and original text for up to 60 matches.", json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"},"path":{"type":"string"},"glob":{"type":"string"}},"required":["pattern"],"additionalProperties":false}`), false},
	{"list_dir", "List directory entries. Use . for the volume root.", json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"],"additionalProperties":false}`), false},
	{"read_file", "Read original text by volume-relative file path and line range, up to 400 lines per call.", json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"start":{"type":"integer"},"end":{"type":"integer"}},"required":["path"],"additionalProperties":false}`), false},
	{handIn, "Submit your work. Provide only the conclusion and citations (path, line number, and the whole original line). Stop once the submission is accepted. If it is rejected, correct the reported problem and resubmit. Call this tool by itself in a single reply. Limit the conclusion to 2,000 bytes and provide 1–16 citations.", json.RawMessage(`{"type":"object","properties":{"conclusion":{"type":"string"},"evidence":{"type":"array","minItems":1,"items":{"type":"object","properties":{"path":{"type":"string"},"line":{"type":"integer"},"quote":{"type":"string"}},"required":["path","line","quote"],"additionalProperties":false}}},"required":["conclusion","evidence"],"additionalProperties":false}`), true},
}

type fileRange struct {
	Path  string `json:"path"`
	Start int    `json:"start"`
	End   int    `json:"end"`
}

func runTool(source []sourceFile, t task, name string, input json.RawMessage, paged bool) (string, error) {
	switch name {
	case "search":
		var req struct{ Pattern, Path, Glob string }
		if err := decode(input, &req); err != nil || req.Pattern == "" || len(req.Pattern) > 256 || (req.Path != "" && !safePath(req.Path)) {
			return "", errors.New("invalid search arguments")
		}
		rx, err := regexp.Compile(req.Pattern)
		if err != nil {
			return "", errors.New("invalid search regular expression")
		}
		if _, err := path.Match(req.Glob, ""); err != nil {
			return "", errors.New("invalid filename glob")
		}
		var hits []string
		total := 0
		for _, f := range source {
			if req.Path != "" && req.Path != "." && !inScope(f.Path, []string{req.Path}) {
				continue
			}
			a, _ := path.Match(req.Glob, path.Base(f.Path))
			b, _ := path.Match(req.Glob, f.Path)
			if req.Glob != "" && !a && !b {
				continue
			}
			for i, line := range strings.Split(f.Text, "\n") {
				if rx.MatchString(line) {
					total++
					if len(hits) < 60 {
						hits = append(hits, fmt.Sprintf("%s:%d: %s", f.Path, i+1, clip(strings.TrimSuffix(line, "\r"), 300)))
					}
				}
			}
		}
		return strings.Join(hits, "\n") + fmt.Sprintf("\n%d matches total, showing %d", total, len(hits)), nil
	case "list_dir":
		var req struct{ Path string }
		if err := decode(input, &req); err != nil || !safePath(req.Path) {
			return "", errors.New("invalid directory arguments")
		}
		prefix := strings.TrimSuffix(req.Path, "/") + "/"
		if req.Path == "." {
			prefix = ""
		}
		names := map[string]bool{}
		for _, f := range source {
			if below, ok := strings.CutPrefix(f.Path, prefix); ok {
				base, _, dir := strings.Cut(below, "/")
				if dir {
					base += "/"
				}
				names[base] = true
			}
		}
		if len(names) == 0 {
			return "", errors.New("directory not found")
		}
		sorted := make([]string, 0, len(names))
		for name := range names {
			sorted = append(sorted, name)
		}
		slices.Sort(sorted)
		return strings.Join(sorted[:min(500, len(sorted))], "\n"), nil
	case "read_file":
		var req fileRange
		if err := decode(input, &req); err != nil || !safePath(req.Path) {
			return "", errors.New("invalid file-reading arguments")
		}
		text := sourceText(source, req.Path)
		if text == "" {
			return "", errors.New("no nonempty original exists at this path")
		}
		lines, width := fileText(text), 500
		if paged {
			width = pagedLine
		}
		start := max(1, req.Start)
		end := req.End
		if end == 0 {
			end = start + 399
		}
		if start > len(lines) || end < start {
			return "", errors.New("line number is outside the original")
		}
		end = min(end, start+399, len(lines))
		var result strings.Builder
		for i := start; i <= end; i++ {
			fmt.Fprintf(&result, "%d\t%s\n", i, clip(strings.TrimSuffix(lines[i-1], "\r"), width))
			if result.Len() >= 24<<10 {
				fmt.Fprintf(&result, "(output limit reached at line %d)", i)
				return result.String(), nil
			}
		}
		fmt.Fprintf(&result, "(lines %d–%d of %d)", start, end, len(lines))
		return result.String(), nil
	case "run_check":
		var answer struct{ Evidence []citation }
		if err := decode(input, &answer); err != nil {
			return "", errors.New("the checker accepts citations only, not a separate command")
		}
		if err := checkEvidence(source, t, work{Evidence: answer.Evidence}); err != nil {
			return "exit 1: " + err.Error(), err
		}
		return fmt.Sprintf("exit 0: checked %d quotations verbatim", len(answer.Evidence)), nil
	default:
		return "", errors.New("unknown tool")
	}
}

// receive checks a hand-in on the spot. The error text goes back to the resident.
func receive(source []sourceFile, t task, input json.RawMessage) (work, error) {
	var answer work
	if err := decode(input, &answer); err != nil {
		return work{}, errors.New("invalid submission fields")
	}
	return validateHandIn(source, t, answer)
}

func (h *host) receiveFromWake(wake event, t task, input json.RawMessage) (work, error) {
	if !h.config.WaitByTopic {
		return receive(h.source, t, input)
	}
	var handIn struct {
		work
		NextWait json.RawMessage `json:"next_wait"`
	}
	if err := decode(input, &handIn); err != nil {
		return work{}, errors.New("invalid submission fields")
	}
	answer := handIn.work
	if len(handIn.NextWait) != 0 {
		choice, err := receiveWait(handIn.NextWait, t.ID, wake.Picks)
		if err != nil {
			return work{}, err
		}
		answer.NextWait = &choice
	}
	return validateHandIn(h.source, t, answer)
}

func validateHandIn(source []sourceFile, t task, answer work) (work, error) {
	if strings.TrimSpace(answer.Conclusion) == "" || len(answer.Conclusion) > 2000 || len(answer.Note) > 2000 {
		return work{}, errors.New("the conclusion must contain 1–2,000 bytes")
	}
	for i, e := range answer.Evidence {
		if err := checkEvidence(source, t, work{Evidence: []citation{e}}); err != nil {
			return work{}, fmt.Errorf("citation %d, %s:%d: %w%s", i+1, clip(e.Path, 200), e.Line, err, elsewhere(source, e))
		}
	}
	return answer, checkEvidence(source, t, answer)
}

func elsewhere(source []sourceFile, e citation) string {
	if strings.TrimSpace(e.Quote) == "" {
		return ""
	}
	for i, line := range strings.Split(sourceText(source, e.Path), "\n") {
		if strings.TrimSuffix(line, "\r") == e.Quote {
			return fmt.Sprintf("; this exact line appears at line %d", i+1)
		}
	}
	return ""
}

func clip(text string, runeLimit int) string {
	for index := range text {
		if runeLimit == 0 {
			return text[:index] + "…"
		}
		runeLimit--
	}
	return text
}
