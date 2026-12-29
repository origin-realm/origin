package resident

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	ResidentDiffMaxChanges = 12
	ResidentDiffMaxExcerpt = 384
	residentDiffMaxBytes   = 3072
	residentDiffMaxEdits   = 96
	residentDiffMaxWork    = 8 << 20
)

type ResidentDiffChange struct {
	Kind     string           `json:"kind"`
	Previous ResidentDiffSpan `json:"previous"`
	Current  ResidentDiffSpan `json:"current"`
}

type ResidentDiffSpan struct {
	StartLine int    `json:"startLine"`
	EndLine   int    `json:"endLine"`
	StartByte int    `json:"startByte"`
	EndByte   int    `json:"endByte"`
	Text      string `json:"text,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

type residentDiffRange struct {
	oldStart, oldEnd int
	newStart, newEnd int
}

type ResidentTextDiff struct {
	Same      bool
	Summary   string
	Changes   []ResidentDiffChange
	Truncated bool
}

// CompareResidentText returns the bounded byte-exact revision display. It
// does not interpret attachments or receipts; callers supply the display text.
func CompareResidentText(old, current string, show bool) ResidentTextDiff {
	return compareResidentText(old, current, show, nil)
}

// A non-nil budget caps the work across all alignment passes rather than
// separately per pass, and only shows known unmatched text on fallback.
func compareResidentText(old, current string, show bool, budget *int) ResidentTextDiff {
	var d ResidentTextDiff
	if old == current {
		d.Same = true
		d.Summary = "The submission body is unchanged."
		return d
	}
	d.Summary = fmt.Sprintf("The submission body changed: %d bytes before, %d bytes after. Line numbers start at 1; byte ranges start at 0 and exclude the end offset.", len(old), len(current))

	oldLines := residentDiffLines(old)
	newLines := residentDiffLines(current)
	ranges, lineAligned := residentDiffRanges(oldLines, newLines, budget)
	bytesLeft := residentDiffMaxBytes
	for _, r := range ranges {
		oldPart := old[r.oldStart:r.oldEnd]
		newPart := current[r.newStart:r.newEnd]
		prefix, oldEnd, newEnd := trimResidentDiff(oldPart, newPart)
		oldBase, newBase := r.oldStart+prefix, r.newStart+prefix
		oldPart, newPart = oldPart[prefix:oldEnd], newPart[prefix:newEnd]
		pieces, aligned := residentDiffRanges(residentDiffSequence{text: oldPart}, residentDiffSequence{text: newPart}, budget)
		d.Truncated = d.Truncated || !aligned
		for _, p := range pieces {
			if len(d.Changes) == ResidentDiffMaxChanges {
				d.Truncated = true
				break
			}
			before := oldLines.span(oldBase+p.oldStart, oldBase+p.oldEnd)
			after := newLines.span(newBase+p.newStart, newBase+p.newEnd)
			change := ResidentDiffChange{Kind: "replacement", Previous: before, Current: after}
			switch {
			case !aligned && !lineAligned:
				change.Kind = "changed range (individual changes not aligned)"
			case !aligned:
				change.Kind = "changed lines (characters not aligned)"
			case before.StartByte == before.EndByte:
				change.Kind = "insertion"
			case after.StartByte == after.EndByte:
				change.Kind = "deletion"
			}
			if show {
				// Outside the alignment budget only the first unmatched rune is
				// known here; displaying more could expose unchanged lines.
				limit := ResidentDiffMaxExcerpt
				if !aligned && (!lineAligned || budget != nil) {
					limit = 0
				}
				change.Previous.excerpt(old, &bytesLeft, limit)
				change.Current.excerpt(current, &bytesLeft, limit)
				d.Truncated = d.Truncated || change.Previous.Truncated || change.Current.Truncated
			}
			d.Changes = append(d.Changes, change)
		}
		if len(d.Changes) == ResidentDiffMaxChanges && d.Truncated {
			break
		}
	}
	if d.Truncated {
		d.Summary += " Some changes are not shown or aligned in full."
	}
	return d
}

func (s *ResidentDiffSpan) excerpt(text string, bytesLeft *int, limit int) {
	part := text[s.StartByte:s.EndByte]
	if limit == 0 {
		_, limit = utf8.DecodeRuneInString(part)
	}
	end := min(len(part), limit, *bytesLeft)
	if end < len(part) {
		s.Truncated = true
		for end > 0 && !utf8.RuneStart(part[end]) {
			end--
		}
		if end > 0 && part[end-1] == '\r' && part[end] == '\n' {
			end--
		}
	}
	s.Text = strings.Clone(part[:end])
	*bytesLeft -= end
}

// Trim shared edges before tokenizing bytes as runes, especially for single
// long lines. Keep whole code points even if the first differing byte is not
// the first byte of a rune.
func trimResidentDiff(old, current string) (prefix, oldEnd, newEnd int) {
	oldEnd, newEnd = len(old), len(current)
	for prefix < min(oldEnd, newEnd) && old[prefix] == current[prefix] {
		prefix++
	}
	for prefix > 0 && prefix < oldEnd && !utf8.RuneStart(old[prefix]) {
		prefix--
	}
	for oldEnd > prefix && newEnd > prefix && old[oldEnd-1] == current[newEnd-1] {
		oldEnd--
		newEnd--
	}
	for oldEnd < len(old) && !utf8.RuneStart(old[oldEnd]) {
		oldEnd++
		newEnd++
	}
	return prefix, oldEnd, newEnd
}

type residentDiffSequence struct {
	text    string
	offsets []int32 // line boundaries; nil means runes indexed by byte, without a table
}

func residentDiffLines(text string) residentDiffSequence {
	// At most one boundary per byte plus the two edges. Resident bodies
	// are limited by the archive, so these 32-bit positions cannot wrap.
	offsets := make([]int32, 1, strings.Count(text, "\n")+2)
	for from := 0; from < len(text); {
		end := strings.IndexByte(text[from:], '\n')
		if end < 0 {
			offsets = append(offsets, int32(len(text)))
			break
		}
		from += end + 1
		offsets = append(offsets, int32(from))
	}
	return residentDiffSequence{text: text, offsets: offsets}
}

func (s residentDiffSequence) end() int {
	if s.offsets == nil {
		return len(s.text)
	}
	return len(s.offsets) - 1
}

func (s residentDiffSequence) byteAt(i int) int {
	if s.offsets == nil {
		return i
	}
	return int(s.offsets[i])
}

func (s residentDiffSequence) next(i int) int {
	if s.offsets == nil {
		_, width := utf8.DecodeRuneInString(s.text[i:])
		return i + width
	}
	return i + 1
}

func (s residentDiffSequence) prev(i int) int {
	if s.offsets == nil {
		_, width := utf8.DecodeLastRuneInString(s.text[:i])
		return i - width
	}
	return i - 1
}

func (s residentDiffSequence) between(from, to int) string {
	return s.text[s.byteAt(from):s.byteAt(to)]
}

func (s residentDiffSequence) span(start, end int) ResidentDiffSpan {
	line := func(at int) int {
		limit := len(s.offsets)
		// There is no additional line after EOF unless LF starts one.
		if limit > 1 && !strings.HasSuffix(s.text, "\n") {
			limit--
		}
		return sort.Search(limit, func(i int) bool { return int(s.offsets[i]) > at })
	}
	return ResidentDiffSpan{StartLine: line(start), EndLine: line(max(start, end-1)), StartByte: start, EndByte: end}
}

type residentDiffPath struct {
	old, current int // end of the equal run after this edit
	oldCut       int // end of the edit, before that equal run
	newCut       int
	prev         *residentDiffPath
}

// Use a bounded shortest edit path, first over lines and then over runes in
// replaced ranges. The furthest path on each diagonal is enough. Shared edges
// cost no trace memory, and a large unmatched middle has an honest fallback.
func residentDiffRanges(old, current residentDiffSequence, budget *int) ([]residentDiffRange, bool) {
	oldStart, newStart := 0, 0
	oldEnd, newEnd := old.end(), current.end()
	for oldStart < oldEnd && newStart < newEnd {
		a, b := old.next(oldStart), current.next(newStart)
		if old.between(oldStart, a) != current.between(newStart, b) {
			break
		}
		oldStart, newStart = a, b
	}
	for oldEnd > oldStart && newEnd > newStart {
		a, b := old.prev(oldEnd), current.prev(newEnd)
		if old.between(a, oldEnd) != current.between(b, newEnd) {
			break
		}
		oldEnd, newEnd = a, b
	}
	byteRange := func(a, b, c, d int) residentDiffRange {
		return residentDiffRange{old.byteAt(a), old.byteAt(b), current.byteAt(c), current.byteAt(d)}
	}
	middle := []residentDiffRange{byteRange(oldStart, oldEnd, newStart, newEnd)}
	if oldEnd == oldStart || newEnd == newStart {
		if oldEnd == oldStart && newEnd == newStart {
			return nil, true
		}
		return middle, true
	}

	frontier := []residentDiffPath{{old: oldStart, current: newStart}}
	if budget == nil {
		work := residentDiffMaxWork
		budget = &work
	}
	for edits := 1; edits <= residentDiffMaxEdits; edits++ {
		next := make([]residentDiffPath, len(frontier)+1)
		for i := range next {
			var p residentDiffPath
			if i > 0 {
				prior := &frontier[i-1]
				if (prior.prev != nil || edits == 1) && prior.old < oldEnd {
					p.old, p.current, p.prev = old.next(prior.old), prior.current, prior
				}
			}
			if i < len(frontier) {
				prior := &frontier[i]
				if (prior.prev != nil || edits == 1) && prior.current < newEnd && (p.prev == nil || prior.old > p.old) {
					p.old, p.current, p.prev = prior.old, current.next(prior.current), prior
				}
			}
			if p.prev == nil {
				continue
			}
			p.oldCut, p.newCut = p.old, p.current
			for p.old < oldEnd && p.current < newEnd {
				x, y := old.next(p.old), current.next(p.current)
				a, b := old.between(p.old, x), current.between(p.current, y)
				*budget--
				if len(a) == len(b) {
					*budget -= len(a)
				}
				if *budget < 0 {
					return middle, false
				}
				if a != b {
					break
				}
				p.old, p.current = x, y
			}
			if p.old == oldEnd && p.current == newEnd {
				var changes []residentDiffRange
				for at := &p; at.prev != nil; at = at.prev {
					changes = append(changes, byteRange(at.prev.old, at.oldCut, at.prev.current, at.newCut))
				}
				slices.Reverse(changes)
				return joinResidentDiffRanges(changes), true
			}
			next[i] = p
		}
		frontier = next
	}
	return middle, false
}

func joinResidentDiffRanges(changes []residentDiffRange) []residentDiffRange {
	n := 0
	for _, c := range changes {
		if n > 0 && changes[n-1].oldEnd == c.oldStart && changes[n-1].newEnd == c.newStart {
			changes[n-1].oldEnd, changes[n-1].newEnd = c.oldEnd, c.newEnd
			continue
		}
		changes[n] = c
		n++
	}
	return changes[:n]
}
