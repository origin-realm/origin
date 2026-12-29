package patchreview

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

// Labels identify the two sides exactly as Parse reports them. They are
// lookup keys in caller-supplied data, never locations to open.
type Labels struct {
	Old string
	New string
}

// Sources are independently acquired originals. A /dev/null side must be
// represented by an empty string; Verify does not attest filesystem absence.
type Sources struct {
	Before string
	After  string
}

// Verify binds every file in an existing text patch to its two supplied
// originals. Each hunk row must match its source coordinate and end-of-file
// marker, and every unshown gap, prefix and tail must be byte-for-byte equal.
// The keys must enumerate the complete expected change set, acquired
// independently of the patch. They must not be derived from Parse: a
// patch cannot supply evidence that it did not omit an entire file.
//
// Shown edit rows compare text without the LF or CRLF source separator;
// this is not byte identity for newline style. A terminal CR on a marked
// no-LF source line is literal and compared exactly. Context and omitted
// rows retain their exact bytes. Git metadata and authorship are not verified.
// A failure returns no verified coordinates, even when earlier files match.
func Verify(text string, originals map[Labels]Sources) (Patch, error) {
	patch, err := Parse(text)
	if err != nil {
		return Patch{}, err
	}
	if len(originals) != len(patch.Files) {
		return Patch{}, fmt.Errorf("patch file count %d differs from independent source pair count %d", len(patch.Files), len(originals))
	}
	for _, file := range patch.Files {
		labels := Labels{Old: file.OldPath, New: file.NewPath}
		pair, ok := originals[labels]
		if !ok {
			return Patch{}, fmt.Errorf("patch file %q -> %q has no pair in the independent source inventory", labels.Old, labels.New)
		}
		if err := verifyFile(file, pair); err != nil {
			return Patch{}, fmt.Errorf("%q -> %q: %w", labels.Old, labels.New, err)
		}
	}
	return patch, nil
}

func verifyFile(file File, pair Sources) error {
	if (file.OldPath == "" && pair.Before != "") || (file.NewPath == "" && pair.After != "") {
		return fmt.Errorf("a /dev/null side was supplied with source text")
	}
	if !sourceText(pair.Before) || !sourceText(pair.After) {
		return fmt.Errorf("expected UTF-8 source texts without NUL bytes")
	}
	old, current := sourceLines(pair.Before), sourceLines(pair.After)
	oldEnd, newEnd := 0, 0
	for _, hunk := range file.Hunks {
		oldBefore := linesBeforeHunk(hunk.OldStart, hunk.OldCount)
		newBefore := linesBeforeHunk(hunk.NewStart, hunk.NewCount)
		if oldBefore > len(old) || newBefore > len(current) {
			return fmt.Errorf("patch line %d: hunk starts outside the supplied sources", hunk.HeaderLine)
		}
		if !slices.Equal(old[oldEnd:oldBefore], current[newEnd:newBefore]) {
			return fmt.Errorf("patch line %d: unshown source prefix or gap differs", hunk.HeaderLine)
		}
		for _, line := range hunk.Lines {
			if line.OldLine != 0 && !lineMatches(line, old, line.OldLine) {
				return fmt.Errorf("patch line %d: old source line %d differs", line.PatchLine, line.OldLine)
			}
			if line.NewLine != 0 && !lineMatches(line, current, line.NewLine) {
				return fmt.Errorf("patch line %d: new source line %d differs", line.PatchLine, line.NewLine)
			}
			if line.Kind == Context && old[line.OldLine-1] != current[line.NewLine-1] {
				return fmt.Errorf("patch line %d: context line endings differ", line.PatchLine)
			}
		}
		oldEnd, newEnd = oldBefore+hunk.OldCount, newBefore+hunk.NewCount
	}
	if !slices.Equal(old[oldEnd:], current[newEnd:]) {
		return fmt.Errorf("unshown source tail differs")
	}
	return nil
}

func sourceText(text string) bool {
	return utf8.ValidString(text) && !strings.ContainsRune(text, 0)
}

// Keep the original separators: even an omitted CRLF-to-LF edit must be
// refused. Only lineMatches strips separators to compare an explicit edit.
func sourceLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.SplitAfter(text, "\n")
	if lines[len(lines)-1] == "" {
		return lines[:len(lines)-1]
	}
	return lines
}

func lineMatches(line Line, source []string, number int) bool {
	if number > len(source) {
		return false
	}
	text, newline := strings.CutSuffix(source[number-1], "\n")
	if newline {
		text = strings.TrimSuffix(text, "\r")
	}
	return line.NoNewline != newline && line.Text == text
}
