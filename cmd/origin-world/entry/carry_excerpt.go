package entry

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/oh/resident"
)

// LocalTaskExcerpt explicitly selects one string path within the native
// task view and a closed interval. Quote, if supplied, selects only exact
// contiguous text in that field at one step. No additional source is resolved.
type LocalTaskExcerpt struct {
	Field       []string
	First, Last int
	Quote       *string
}

func CarryLocalTaskExcerpt(ctx context.Context, options LocalTaskCarry, excerpt LocalTaskExcerpt) (published string, carryErr error) {
	var quote string
	if excerpt.Quote != nil {
		// Existing source and publisher diagnostics can include local paths
		// or source identifiers. Do not return them from the quote mode.
		defer func() {
			if carryErr != nil {
				carryErr = ctx.Err()
				if carryErr == nil {
					carryErr = bad("No excerpt was generated; verify the committed step, contiguous original text in the explicitly selected field, and new output location.")
				}
			}
		}()
		quote = *excerpt.Quote
		if quote == "" || !utf8.ValidString(quote) || excerpt.First != excerpt.Last {
			return "", bad("The quote must be nonempty, contiguous within one step, and valid UTF-8 original text.")
		}
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if !valid(options.History) || len(options.RulePaths) != 1 || len(options.Parents) != 0 ||
		options.WorkRoot != "" || options.ReferencesOnly || options.OpenRule == nil || options.CompileRule == nil {
		return "", bad("An excerpt can be carried only from one explicitly selected task-v1 rule and an unbranched history; successors, parent histories, work books, and full-carry options are not accepted.")
	}
	if len(excerpt.Field) == 0 || excerpt.First < 0 || excerpt.Last < excerpt.First || excerpt.Last > maxExcerptStep {
		return "", bad("Explicitly select the work field path and a closed range, for example --excerpt-field key --excerpt-steps 0..4.")
	}
	for _, key := range excerpt.Field {
		if key == "" || !utf8.ValidString(key) {
			return "", bad("Each excerpt-field segment must be a nonempty UTF-8 object key.")
		}
	}
	rule := options.RulePaths[0]
	if err := cleanCarryLocations(&options.Root, &options.Output, &rule); err != nil {
		return "", err
	}
	source, info, err := options.OpenRule(rule)
	if err != nil {
		return "", err
	}
	engine, _, err := options.CompileRule(options.Root, [][]byte{source})
	if err != nil {
		return "", err
	}
	world, err := engine.find(engine.LocalTaskRuleID)
	if err != nil {
		return "", err
	}
	books := filepath.Join(options.Root, world.ID)
	session := engine.session(world)
	// The modern native capture also handles a committed step 0. Without
	// a supplied parent name it refuses a fork rather than accessing it.
	selection := carrySelection{names: []string{options.History}, lineage: true}
	captured, err := selection.capture(session, books)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", bad("Could not verify the explicitly selected committed, unbranched task-v1 history; no work excerpt was generated.")
	}
	book := captured[0].History()
	if excerpt.Last >= len(book.States) {
		return "", bad("The excerpt's final step is beyond the committed head of the original history; no work excerpt was generated.")
	}
	payload := excerptBundle{Version: excerptBundleVersion, First: excerpt.First}
	for at := excerpt.First; at <= excerpt.Last; at++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		state, err := world.View(book.States[at])
		if err != nil {
			return "", bad(fmt.Sprintf("Could not read the native view at step %d; no work excerpt was generated.", at))
		}
		view, ok := state["view"].(json.RawMessage)
		text, found := excerptText(view, excerpt.Field)
		if !ok || !found || !utf8.ValidString(text) || len(text) > maxExcerptText {
			return "", bad(fmt.Sprintf("The explicitly selected view field at step %d is missing or is not a portable string; no work excerpt was generated.", at))
		}
		if quote != "" {
			offset := strings.Index(text, quote)
			if offset < 0 || !utf8.Valid(view) {
				return "", bad("The explicitly selected field contains no quote that can be carried exactly.")
			}
			payload.Version = quoteBundleVersion
			text = text[offset : offset+len(quote)]
		}
		payload.Texts = append(payload.Texts, text)
	}
	return resident.PublishBundle(options.Output, selection.sourcePaths(books), func(stage string) error {
		if err := writeExcerptBundle(ctx, stage, payload); err != nil {
			return err
		}
		if err := selection.recheckSource(session, books, captured); err != nil {
			return err
		}
		current, currentInfo, err := options.OpenRule(rule)
		if err != nil || !os.SameFile(info, currentInfo) || !bytes.Equal(source, current) {
			return bad("The explicitly selected rule changed during carry; no work excerpt was generated.")
		}
		return ctx.Err()
	})
}

func excerptText(view json.RawMessage, field []string) (string, bool) {
	for _, key := range field {
		var object map[string]json.RawMessage
		if json.Unmarshal(view, &object) != nil {
			return "", false
		}
		view = object[key]
		if len(view) == 0 {
			return "", false
		}
	}
	var text *string // A literal empty string is valid; null is not.
	if json.Unmarshal(view, &text) != nil || text == nil {
		return "", false
	}
	return *text, true
}
