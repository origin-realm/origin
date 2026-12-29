// Package patchreview reads line coordinates from an existing unified UTF-8
// text patch. It does not open the named files, run Git, apply changes, or
// authenticate claims about the source texts.
// Parse maps declared coordinates; Verify also checks independently supplied
// sources before callers cite any coordinates as evidence. The coordinate
// rules come from ORIGIN's Firmament text-patch example.
package patchreview

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A Patch describes text edits in the order in which the patch lists them.
type Patch struct {
	Files   []File
	Added   int
	Removed int
}

// A File's paths are labels, not filesystem permissions. An empty OldPath or
// NewPath represents the literal /dev/null on that side of the patch.
type File struct {
	OldPath string
	NewPath string
	Hunks   []Hunk
	Added   int
	Removed int
}

// A Hunk preserves the declared ranges. HeaderLine is a one-based patch line.
type Hunk struct {
	HeaderLine         int
	OldStart, OldCount int
	NewStart, NewCount int
	Lines              []Line
}

// Kind identifies the hunk's body marker.
type Kind byte

const (
	Context Kind = ' '
	Remove  Kind = '-'
	Add     Kind = '+'
)

// A Line contains text without the leading patch marker or framing newline.
// On a row followed by the no-newline marker, Text preserves a single terminal
// literal carriage return when the patch framing distinguishes it from CRLF.
// Coordinates are one-based; 0 means that line is absent on that side.
// NoNewline applies to all populated sides of the row.
type Line struct {
	Kind                        Kind
	PatchLine, OldLine, NewLine int
	Text                        string
	NoNewline                   bool
}

var (
	hunkHeader  = regexp.MustCompile("^@@ -([0-9]+)(?:,([0-9]+))? \\+([0-9]+)(?:,([0-9]+))? @@(?: .*)?$")
	gitMetadata = regexp.MustCompile("^(?:index [a-f0-9]+\\.\\.[a-f0-9]+(?: [0-7]{6})?|(?:new file mode|deleted file mode|old mode|new mode) [0-7]{6})$")
)

const noNewline = "\\ No newline at end of file"

type parser struct {
	input string
	line  int // Number of lines consumed.
}

// Parse maps a plain unified text patch or the Git subset produced with
// --no-renames. It rejects binary, combined, metadata-only, and Git rename
// or copy sections (even with text edits), as well as incomplete patches.
// Equal gaps are required on the two sides. Interior or repeated literal
// carriage returns are outside the subset. A single terminal literal carriage
// return is supported before a no-newline marker in unambiguous framing.
func Parse(text string) (Patch, error) {
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return Patch{}, fmt.Errorf("expected a UTF-8 text patch without NUL bytes")
	}
	input := strings.TrimPrefix(text, "\ufeff")
	p := parser{input: input}
	var patch Patch
	seen := map[string]bool{}
	for p.input != "" {
		file, err := p.file()
		if err != nil {
			return Patch{}, err
		}
		name := file.NewPath
		if name == "" {
			name = file.OldPath
		}
		if seen[name] {
			return Patch{}, fmt.Errorf("duplicate file section for %q", name)
		}
		seen[name] = true
		patch.Added += file.Added
		patch.Removed += file.Removed
		patch.Files = append(patch.Files, file)
	}
	if len(patch.Files) == 0 {
		return Patch{}, fmt.Errorf("no text patch found")
	}
	return patch, nil
}

func (p *parser) peek() string {
	line, _, ended := strings.Cut(p.input, "\n")
	return withoutCRLF(line, ended)
}

func withoutCRLF(raw string, hasLF bool) string {
	if hasLF {
		return strings.TrimSuffix(raw, "\r")
	}
	return raw
}

func (p *parser) skip() {
	_, p.input, _ = strings.Cut(p.input, "\n")
	p.line++
}

func (p *parser) fail(reason string) error {
	return fmt.Errorf("patch line %d: %s", p.line+1, reason)
}

func (p *parser) file() (File, error) {
	var git string
	var create, delete bool
	if header, ok := strings.CutPrefix(p.peek(), "diff --git "); ok {
		git = header
		if git == "" {
			return File{}, p.fail("missing Git file labels")
		}
		p.skip()
		for meta := p.peek(); gitMetadata.MatchString(meta); meta = p.peek() {
			create = create || strings.HasPrefix(meta, "new file mode ")
			delete = delete || strings.HasPrefix(meta, "deleted file mode ")
			p.skip()
		}
	}

	left, oldPath, err := p.path("--- ")
	if err != nil {
		return File{}, err
	}
	right, newPath, err := p.path("+++ ")
	if err != nil {
		return File{}, err
	}
	if (oldPath == "" && newPath == "") || (create && oldPath != "") || (delete && newPath != "") {
		return File{}, p.fail("file labels and creation/deletion metadata disagree")
	}
	if git != "" && !gitLabelsMatch(git, left, right, oldPath, newPath) {
		return File{}, p.fail("Git file labels disagree with the unified headers")
	}

	file := File{OldPath: oldPath, NewPath: newPath}
	var state fileState
	for strings.HasPrefix(p.peek(), "@@ ") {
		hunk, err := p.hunk(&file, &state)
		if err != nil {
			return File{}, err
		}
		file.Hunks = append(file.Hunks, hunk)
	}
	if len(file.Hunks) == 0 {
		return File{}, p.fail("missing text hunk")
	}
	return file, nil
}

func (p *parser) path(prefix string) (raw, label string, err error) {
	value, ok := strings.CutPrefix(p.peek(), prefix)
	if !ok {
		return "", "", p.fail("expected a " + strings.TrimSpace(prefix) + " text file header")
	}
	raw, _, _ = strings.Cut(value, "\t") // A plain unified header can include a timestamp.
	label, err = decodeLabel(raw)
	if err != nil {
		return "", "", p.fail(err.Error())
	}
	p.skip()
	return raw, label, nil
}

func decodeLabel(raw string) (string, error) {
	if raw == "/dev/null" {
		return "", nil
	}
	label := raw
	if strings.HasPrefix(raw, "\"") {
		if len(raw) < 2 || !strings.HasSuffix(raw, "\"") {
			return "", fmt.Errorf("invalid quoted file label")
		}
		body := raw[1 : len(raw)-1]
		var decoded strings.Builder
		for j := 0; j < len(body); {
			char := body[j]
			j++
			switch char {
			case '"':
				return "", fmt.Errorf("unescaped quote in file label")
			case '\\':
				if j < len(body) && (body[j] == '\\' || body[j] == '"') {
					decoded.WriteByte(body[j])
					j++
					continue
				}
				if j+3 > len(body) {
					return "", fmt.Errorf("incomplete octal escape in file label")
				}
				escape := body[j : j+3]
				if escape[0] < '0' || escape[0] > '3' || escape[1] < '0' || escape[1] > '7' || escape[2] < '0' || escape[2] > '7' {
					return "", fmt.Errorf("invalid octal escape in file label")
				}
				value := (escape[0]-'0')*64 + (escape[1]-'0')*8 + (escape[2] - '0')
				decoded.WriteByte(value)
				j += 3
				continue
			}
			decoded.WriteByte(char)
		}
		label = decoded.String()
	}
	if !utf8.ValidString(label) || strings.TrimSpace(label) == "" || strings.HasSuffix(label, "/") ||
		strings.ContainsFunc(label, unicode.IsControl) {
		return "", fmt.Errorf("invalid file label")
	}
	return label, nil
}

func gitLabelsMatch(git, left, right, oldPath, newPath string) bool {
	switch {
	case oldPath == "":
		return git == right+" "+right || (strings.HasPrefix(newPath, "b/") && git == otherSide(right, 'a')+" "+right)
	case newPath == "":
		return git == left+" "+left || (strings.HasPrefix(oldPath, "a/") && git == left+" "+otherSide(left, 'b'))
	default:
		return git == left+" "+right
	}
}

func otherSide(raw string, side byte) string {
	offset := 0
	if strings.HasPrefix(raw, "\"") {
		offset = 1
	}
	if len(raw) <= offset || (raw[offset] != 'a' && raw[offset] != 'b') {
		return raw // No additional prefixed spelling is recognized.
	}
	return raw[:offset] + string(side) + raw[offset+1:]
}

type fileState struct {
	oldEnd, newEnd int
	oldEOF, newEOF bool
}

func (p *parser) hunk(file *File, state *fileState) (Hunk, error) {
	match := hunkHeader.FindStringSubmatch(p.peek())
	if match == nil {
		return Hunk{}, p.fail("invalid hunk coordinates")
	}
	oldStart, oldCount, oldBefore, oldEnd, err := hunkRange(match[1], match[2])
	if err != nil {
		return Hunk{}, p.fail(err.Error())
	}
	newStart, newCount, newBefore, newEnd, err := hunkRange(match[3], match[4])
	if err != nil {
		return Hunk{}, p.fail(err.Error())
	}
	if oldBefore < state.oldEnd || newBefore < state.newEnd || oldBefore-state.oldEnd != newBefore-state.newEnd ||
		(oldCount == 0 && newCount == 0) {
		return Hunk{}, p.fail("hunk ranges overlap, have inconsistent gaps, or are empty")
	}
	if (file.OldPath == "" && oldEnd != 0) || (file.NewPath == "" && newEnd != 0) {
		return Hunk{}, p.fail("the absent side of a creation or deletion must stay at zero")
	}
	if (state.oldEOF && oldEnd != state.oldEnd) || (state.newEOF && newEnd != state.newEnd) {
		return Hunk{}, p.fail("hunk continues past an end-of-file marker")
	}

	hunk := Hunk{HeaderLine: p.line + 1, OldStart: oldStart, OldCount: oldCount, NewStart: newStart, NewCount: newCount}
	header, _, _ := strings.Cut(p.input, "\n")
	crlf := strings.HasSuffix(header, "\r")
	p.skip()
	var edited bool
	old, current := oldBefore, newBefore
	for old < oldEnd || current < newEnd {
		raw, next, hasLF := strings.Cut(p.input, "\n")
		row := withoutCRLF(raw, hasLF)
		marker, _, markerHasLF := strings.Cut(next, "\n")
		marked := withoutCRLF(marker, markerHasLF) == noNewline
		if marked && strings.HasSuffix(raw, "\r") {
			// Git adds a framing LF even after a source line with no LF.
			// Use syntax rows, not the body row, to distinguish CRLF
			// transport from a literal terminal CR in the source.
			if markerHasLF && strings.HasSuffix(marker, "\r") != crlf {
				return Hunk{}, p.fail("ambiguous carriage return before no-newline marker in mixed framing")
			}
			if !crlf {
				row = raw
			}
		}
		lineEndingCheck := row
		if marked {
			lineEndingCheck = strings.TrimSuffix(row, "\r")
		}
		if row == "" || strings.ContainsRune(lineEndingCheck, '\r') {
			return Hunk{}, p.fail("missing hunk body or unsupported literal carriage return")
		}
		change := Line{Kind: Kind(row[0]), PatchLine: p.line + 1, Text: row[1:]}
		switch {
		case change.Kind == Context && old < oldEnd && current < newEnd:
			old++
			current++
			change.OldLine, change.NewLine = old, current
		case change.Kind == Remove && old < oldEnd:
			old++
			change.OldLine = old
			file.Removed++
			edited = true
		case change.Kind == Add && current < newEnd:
			current++
			change.NewLine = current
			file.Added++
			edited = true
		default:
			return Hunk{}, p.fail("hunk body marker disagrees with the declared ranges")
		}
		p.skip()
		if marked {
			change.NoNewline = true
			state.oldEOF = state.oldEOF || change.OldLine != 0
			state.newEOF = state.newEOF || change.NewLine != 0
			if (state.oldEOF && old < oldEnd) || (state.newEOF && current < newEnd) {
				return Hunk{}, p.fail("end-of-file marker precedes another line on that side")
			}
			p.skip()
		}
		hunk.Lines = append(hunk.Lines, change)
	}
	if !edited {
		return Hunk{}, p.fail("hunk has no additions or removals")
	}
	state.oldEnd, state.newEnd = oldEnd, newEnd
	return hunk, nil
}

func hunkRange(startRaw, countRaw string) (start, count, before, end int, err error) {
	// Match the historical signed 32-bit coordinate limit on every platform.
	startNumber, err := strconv.ParseUint(startRaw, 10, 31)
	if err != nil {
		return 0, 0, 0, 0, fmt.Errorf("hunk start exceeds the coordinate limit")
	}
	countNumber := uint64(1)
	if countRaw != "" {
		countNumber, err = strconv.ParseUint(countRaw, 10, 31)
		if err != nil {
			return 0, 0, 0, 0, fmt.Errorf("hunk count exceeds the coordinate limit")
		}
	}
	start, count = int(startNumber), int(countNumber)
	before = linesBeforeHunk(start, count)
	if before < 0 || count > (1<<31-1)-before {
		return 0, 0, 0, 0, fmt.Errorf("hunk range exceeds the coordinate limit")
	}
	return start, count, before, before + count, nil
}

func linesBeforeHunk(start, count int) int {
	if count == 0 {
		return start
	}
	return start - 1
}
