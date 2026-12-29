package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/nativeio"
	"github.com/origin-realm/origin/worldpack/timeline"
)

const previewActionUsage = "Local preview (does not write to the ledger): preview-action --root <absolute-ledger-root> --world <full-task-ID> --history <history-name> --trusted-rule <original-rule.star> [--trusted-fork <successor.star> [--trusted-next <successor.star>…]] --at <current-head> --digest <full-ledger-head-fingerprint> --action <action> --data '<nonempty single-line JSON object>'; the author must explicitly select result signals and public fields. This is a conditional preview, not permission or a receipt."

const previewActionMarker = "# origin-world: preview-action-v1"

var previewActionUnavailable = entry.Invalid("Preview unavailable: no uncommitted result is available for public display. Check that the author made an explicit selection, then re-read the current ledger head.")

type previewActionTarget struct {
	root, world, history, rule, fork string
	next                             []string
	head                             int
	digest, action, data             string
}

func parsePreviewActionTarget(args []string) (previewActionTarget, error) {
	var t previewActionTarget
	t.head = -1
	flags := flag.NewFlagSet("preview-action", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	for name, dst := range map[string]*string{
		"root": &t.root, "world": &t.world, "history": &t.history,
		"trusted-rule": &t.rule, "trusted-fork": &t.fork,
		"digest": &t.digest, "action": &t.action, "data": &t.data,
	} {
		flags.Func(name, "", func(value string) error {
			if *dst != "" || value == "" {
				return previewActionUnavailable
			}
			*dst = value
			return nil
		})
	}
	flags.Func("trusted-next", "", collectTrustedNext(&t.next))
	flags.Func("at", "", func(value string) error {
		head, err := strconv.Atoi(value)
		if t.head >= 0 || err != nil || head < 0 || head >= taskMaxSteps {
			return previewActionUnavailable
		}
		t.head = head
		return nil
	})
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) && len(args) == 1 {
		return t, err
	}
	if err != nil || flags.NArg() != 0 || !filepath.IsAbs(t.root) || t.rule == "" ||
		!strings.HasPrefix(t.world, "task-") || !nativeio.ValidName(t.world) || !nativeio.ValidName(t.history) ||
		t.head < 0 || !nativeio.ValidNativeRoot(t.digest) || t.action == "" || t.data == "" ||
		t.fork == "" && len(t.next) != 0 {
		return t, entry.Invalid(previewActionUsage)
	}
	return t, nil
}

func runPreviewAction(ctx context.Context, args []string, emit entry.Emit) error {
	target, err := parsePreviewActionTarget(args)
	if errors.Is(err, flag.ErrHelp) {
		return emit(entry.Row{"v": 1, "ok": true, "type": "help", "message": previewActionUsage})
	}
	if err != nil {
		return err
	}
	row, err := target.preview(ctx)
	if err != nil {
		// Neither host diagnostics, evaluations, nor field-existence checks
		// are a public channel. All unavailable projections look alike.
		return previewActionUnavailable
	}
	return emit(row)
}

func (t previewActionTarget) preview(ctx context.Context) (entry.Row, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source, err := readTrustedSource(t.rule)
	if err != nil {
		return nil, err
	}
	// Only the explicitly selected pure task host is constructed here. In
	// particular there is no winter fallback, registry, server, or write path.
	host, err := loadTaskHost(source, t.fork, t.next, readTrustedSource)
	if err != nil {
		return nil, err
	}
	if t.world != host.laws[0].id {
		return nil, previewActionUnavailable
	}
	dir, sameBook, err := entry.PinLocalTaskBook(t.root, t.world, t.history)
	if err != nil {
		return nil, err
	}
	w := host.bind(entry.Engine{}).Worlds[0]()
	reader := timeline.NewSession(w.Rule())
	book, err := reader.Verify(dir)
	if err != nil || !t.matches(book) || sameBook() != nil || ctx.Err() != nil {
		return nil, previewActionUnavailable
	}
	previous := book.States[t.head]
	current, index, err := host.saved(previous)
	if err != nil || current.Done {
		return nil, previewActionUnavailable
	}
	// Do not try the action before looking up the rule active at this exact
	// head. An earlier or later selected law cannot authorize for it.
	keys := host.laws[index].previewActionKeys(t.action)
	if len(keys) == 0 {
		return nil, previewActionUnavailable
	}
	choice := entry.LocalTaskChoice{Action: t.action, Data: []byte(t.data)}
	input, err := choice.NativeInput(current.Actions)
	if err != nil || w.Allows(input) != nil {
		return nil, previewActionUnavailable
	}
	before, ok := previewActionFields(current.View, keys)
	if !ok {
		return nil, previewActionUnavailable
	}
	// This is exactly the effect-free task acceptance kernel used by direct.
	// It has no access to a ledger or any ambient capability.
	raw, err := host.advance(t.head+1, previous, input)
	if err != nil {
		return nil, err
	}
	next, _, err := host.saved(raw)
	if err != nil {
		return nil, err
	}
	after, ok := previewActionFields(next.View, keys)
	if !ok {
		return nil, previewActionUnavailable
	}
	// Returns a pinned snapshot only, not a reservation. Recheck the selected
	// book last; no lock is held during evaluation or carried into a write.
	latest, err := reader.Verify(dir)
	if err != nil || !t.matches(latest) || sameBook() != nil || ctx.Err() != nil {
		return nil, previewActionUnavailable
	}
	return entry.Row{
		"v": 1, "ok": true, "type": "preview-action", "committed": false,
		"basis":  entry.Row{"world": t.world, "history": t.history, "head": t.head, "digest": t.digest, "law": current.Law, "action": t.action},
		"before": before, "after": after,
	}, nil
}

func (t previewActionTarget) matches(book timeline.History) bool {
	return len(book.States)-1 == t.head && book.Digest == t.digest
}

func previewActionFields(view json.RawMessage, keys []string) (map[string]json.RawMessage, bool) {
	var public map[string]json.RawMessage
	if json.Unmarshal(view, &public) != nil {
		return nil, false
	}
	result := make(map[string]json.RawMessage, len(keys))
	for _, key := range keys {
		value, ok := public[key]
		if !ok {
			return nil, false
		}
		result[key] = value
	}
	return result, true
}

func (law taskLaw) previewActionKeys(action string) []string {
	lines := strings.Split(law.source, "\n")
	line := 1
	if len(lines) > line && strings.TrimSuffix(lines[line], "\r") == "# origin-world: sit-v1" {
		line++
	}
	if len(lines) <= line {
		return nil
	}
	for i, other := range lines {
		if i != line && strings.HasPrefix(strings.TrimSpace(other), previewActionMarker) {
			return nil
		}
	}
	raw, ok := strings.CutPrefix(strings.TrimSuffix(lines[line], "\r"), previewActionMarker+" ")
	if !ok || !strings.HasPrefix(raw, "{") || !strings.HasSuffix(raw, "}") {
		return nil
	}
	// Check unique names at every object level and reject malformed Unicode.
	// The canonical form is never substituted for the source or the action.
	if _, err := bridge.CanonicalJSON([]byte(raw)); err != nil {
		return nil
	}
	var permissions map[string]map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &permissions) != nil {
		return nil
	}
	var selected []string
	for name, permission := range permissions {
		var keys []string
		if name == "" || len(permission) != 2 || !bytes.Equal(permission["outcome"], []byte("true")) ||
			json.Unmarshal(permission["view"], &keys) != nil || len(keys) == 0 {
			return nil
		}
		seen := make(map[string]bool, len(keys))
		for _, key := range keys {
			if key == "" || seen[key] {
				return nil
			}
			seen[key] = true
		}
		if name == action {
			selected = keys
		}
	}
	return selected
}
