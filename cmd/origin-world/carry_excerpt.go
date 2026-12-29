package main

import (
	"context"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const excerptCarryUsage = "Work excerpt: carry --trusted-rule absolute-rule-path.star --root absolute-history-library-path --history unbranched-history-name --excerpt-field key [--excerpt-field inner-key ...] --excerpt-steps step-number or first..last [--excerpt-quote contiguous-original-text] --out new-absolute-directory. Without the quote flag, the complete field for every step in the selected range is carried; with the flag, only an exact string from one step may be selected, and the excerpt cannot be used to infer the original meaning or endorsement."

func carryExcerpt(ctx context.Context, options entry.LocalTaskCarry, rule string, field []string, steps, quote string, emit entry.Emit) error {
	firstText, lastText, rangeSelected := strings.Cut(steps, "..")
	if !rangeSelected {
		lastText = firstText
	}
	first, firstErr := strconv.Atoi(firstText)
	last, lastErr := strconv.Atoi(lastText)
	if len(field) == 0 || firstErr != nil || lastErr != nil ||
		strconv.Itoa(first) != firstText || strconv.Itoa(last) != lastText || first < 0 || last < first {
		return entry.Invalid(excerptCarryUsage)
	}
	options.RulePaths = []string{rule}
	options.OpenRule = openCarryRule
	options.CompileRule = compileCarryTask
	excerpt := entry.LocalTaskExcerpt{Field: field, First: first, Last: last}
	if quote != "" {
		excerpt.Quote = &quote
	}
	path, err := entry.CarryLocalTaskExcerpt(ctx, options, excerpt)
	if err != nil {
		return err
	}
	if excerpt.Quote != nil {
		return emit(entry.Row{"v": 1, "ok": true, "type": "carried", "kind": "quote", "path": path})
	}
	return emit(entry.Row{"v": 1, "ok": true, "type": "carried", "kind": "excerpt", "path": path, "first": first, "last": last})
}
