package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const separateGuestLockName = ".separate-guest.lock"

type separateGuestWire struct {
	Page     string         `json:"page"`
	Action   string         `json:"action"`
	Decision map[string]any `json:"decision"`
}

func runTaskSeparateGuest(ctx context.Context, dir string, in io.Reader, out io.Writer) error {
	return runTaskSeparateGuestWithWait(ctx, dir, 0, in, out, waitSeparateChange)
}

func replySeparateGuest(ctx context.Context, dir, dirID string, snapshot separateGuestSnapshot, in io.Reader, out io.Writer, gateDeadline time.Time) error {
	page, view, old := snapshot.page, snapshot.view, snapshot.old
	hadAnswer := snapshot.answer == separateGuestOldAnswer
	actions, drafts := snapshot.actions, snapshot.drafts

	reader := bufio.NewReaderSize(in, entry.LocalReplyLimit+2)
	selected, err := chooseSeparateGuestAction(ctx, reader, out, actions)
	var wire separateGuestWire
	if err == nil {
		wire, err = editSeparateGuestDraft(ctx, reader, out, page.Page, actions[selected], drafts[selected])
	}
	if errors.Is(err, errSitLeave) {
		_, err := fmt.Fprintln(out, "Left the seat. Nothing was sent this time.")
		return err
	}
	if err != nil {
		return err
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	// Editing never borrows the waiting clock. After explicit confirmation
	// only the unspent part of the original window may be used for contention.
	if time.Now().Before(gateDeadline) {
		bounded, cancel := context.WithDeadline(ctx, gateDeadline)
		defer cancel()
		ctx = separateGateWindow{bounded}
	}
	if currentID, err := entry.LocalTaskDirectoryID(dir); err != nil || currentID != dirID {
		return errors.New("The channel changed. Nothing was sent. Check this seat's page again")
	}
	if _, err := readSeparateFile(dir, separateGuestLockName, 0); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errors.New("Could not verify this seat's reply lock. Nothing was sent")
	}
	lock, err := chronos.OpenPersistentLedger(filepath.Join(dir, separateGuestLockName))
	if err != nil {
		return errors.New("Could not acquire this seat's reply lock exclusively. Nothing was sent. Wait for the other terminal to finish, then check again")
	}
	defer lock.Release()

	// The lock coordinates guest CLIs only. The byte checks also catch most
	// edits by a host or model, but are not a filesystem CAS.
	currentID, dirErr := entry.LocalTaskDirectoryID(dir)
	currentView, viewErr := readSeparateMessage(ctx, dir, separateViewName, 128<<10)
	currentAnswer, answerErr := readSeparateMessage(ctx, dir, separateAnswerName, entry.LocalReplyLimit)
	if separateGateBusy(viewErr) || separateGateBusy(answerErr) || ctx.Err() != nil {
		return errors.New("The transfer gate is busy or the wait has ended. Nothing was sent")
	}
	answerUnchanged := hadAnswer && answerErr == nil && bytes.Equal(old, currentAnswer) ||
		!hadAnswer && errors.Is(answerErr, os.ErrNotExist)
	if dirErr != nil || currentID != dirID || viewErr != nil || !bytes.Equal(view, currentView) || !answerUnchanged {
		return errors.New("The channel, page, or reply changed. Nothing was sent. Check this seat's page again")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := writeSeparateFileContext(ctx, dir, separateAnswerName, wire); err != nil {
		if separateGateBusy(err) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return errors.New("The transfer gate is busy or the wait has ended. Nothing was sent")
		}
		return errors.New("Could not send the reply to this seat's channel. Check the page again; do not resend the same reply")
	}
	_, err = fmt.Fprintln(out, "Sent to this seat's channel. The world has not necessarily accepted the reply. Check this seat's page again after the host checks for replies.")
	return err
}

func separateGuestPage(raw []byte) (separatePage, map[string]json.RawMessage, error) {
	var page separatePage
	bad := errors.New("This seat's page does not match the public channel format")
	fields, err := separateObject(raw)
	if err != nil || json.Unmarshal(fields["page"], &page.Page) != nil || len(page.Page) != 32 ||
		json.Unmarshal(fields["actions"], &page.Actions) != nil || page.Actions == nil ||
		string(fields["done"]) != "true" && string(fields["done"]) != "false" {
		return page, nil, bad
	}
	page.Done = string(fields["done"]) == "true"
	seen := make(map[string]bool, len(page.Actions))
	for _, action := range page.Actions {
		if action == "" || seen[action] {
			return page, nil, bad
		}
		seen[action] = true
	}
	page.Common = fields["common"]
	if notice := fields["notice"]; notice != nil && (notice[0] != '"' || json.Unmarshal(notice, &page.Notice) != nil) {
		return page, nil, bad
	}
	scene, err := separateObject(fields["scene"])
	if err != nil {
		return page, nil, bad
	}
	return page, scene, nil
}

func writeSeparateGuestPage(out io.Writer, page separatePage, scene map[string]json.RawMessage) error {
	var display strings.Builder
	if instruction := scene["instruction"]; len(instruction) > 0 && instruction[0] == '"' {
		var words string
		if json.Unmarshal(instruction, &words) == nil {
			fmt.Fprintln(&display, "Author's note:", escapeTaskTerminal(words))
		}
	}
	for _, key := range separateGuestKeys(scene) {
		value := scene[key]
		if key != "instruction" || value[0] != '"' {
			fmt.Fprintf(&display, "%q: %s\n", key, escapeTaskTerminal(string(value)))
		}
	}
	if len(scene) == 0 {
		fmt.Fprintln(&display, "Scene for this seat: {}")
	}
	if page.Common != nil {
		fmt.Fprintln(&display, "Shared view:", escapeTaskTerminal(string(page.Common)))
	}
	if page.Notice != "" {
		fmt.Fprintln(&display, "Channel notice:", escapeTaskTerminal(page.Notice))
	}
	if page.Done {
		fmt.Fprintln(&display, "This is the final page.")
	}
	fmt.Fprintf(&display, "Actions on this page: %q\n", page.Actions)
	_, err := io.WriteString(out, display.String())
	return err
}

func separateGuestKeys[V any](object map[string]V) []string {
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

type separateGuestField struct {
	object          map[string]any
	key, path, hint string
}

type separateGuestDraft struct {
	decision map[string]any
	fields   []separateGuestField
	empty    []string
}

func newSeparateGuestDraft(page, action string, raw json.RawMessage) (separateGuestDraft, bool) {
	var draft separateGuestDraft
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return draft, false
	}
	var ok bool
	draft.decision, ok = separateGuestFormObject(decoder)
	if !ok {
		return draft, false
	}
	// Check the smallest possible wire answer before expanding paths. Labels
	// are not answer values and do not count against the reply's byte limit.
	minimum, err := separateJSONLine(separateGuestWire{page, action, separateGuestMinimum(draft.decision)})
	if err != nil || len(minimum) > entry.LocalReplyLimit {
		return draft, false
	}
	draft.collect(draft.decision, nil)
	return draft, true
}

func separateGuestMinimum(declaration map[string]any) map[string]any {
	minimum := make(map[string]any, len(declaration))
	for key, value := range declaration {
		if child, ok := value.(map[string]any); ok {
			minimum[key] = separateGuestMinimum(child)
		} else {
			minimum[key] = ""
		}
	}
	return minimum
}

// Each declaration must be entirely text leaves and objects. Consume tokens
// once, and don't silently collapse duplicate keys into a different form.
func separateGuestFormObject(decoder *json.Decoder) (map[string]any, bool) {
	object := make(map[string]any)
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || object[key] != nil {
			return nil, false
		}
		token, err = decoder.Token()
		if err != nil {
			return nil, false
		}
		if label, ok := token.(string); ok {
			object[key] = label
		} else if token == json.Delim('{') {
			child, ok := separateGuestFormObject(decoder)
			if !ok {
				return nil, false
			}
			object[key] = child
		} else {
			return nil, false
		}
	}
	token, err := decoder.Token()
	return object, err == nil && token == json.Delim('}')
}

func (draft *separateGuestDraft) collect(object map[string]any, path []string) {
	if len(object) == 0 {
		draft.empty = append(draft.empty, separateGuestFieldPath(path))
	}
	for _, key := range separateGuestKeys(object) {
		next := append(path, key)
		switch item := object[key].(type) {
		case string:
			draft.fields = append(draft.fields, separateGuestField{object, key, separateGuestFieldPath(next), item})
			delete(object, key)
		case map[string]any:
			draft.collect(item, next)
		}
	}
}

func separateGuestFieldPath(keys []string) string {
	var path strings.Builder
	path.WriteString("$")
	for _, key := range keys {
		fmt.Fprintf(&path, "[%q]", key)
	}
	return path.String()
}

func chooseSeparateGuestAction(ctx context.Context, reader *bufio.Reader, out io.Writer, actions []string) (int, error) {
	for index, action := range actions {
		if _, err := fmt.Fprintf(out, "  %d. %q\n", index+1, action); err != nil {
			return 0, err
		}
	}
	for {
		line, err := sitAnswer(ctx, reader, out, "Enter the number of an action you can complete, or press Enter to leave.")
		if err != nil {
			return 0, err
		}
		if index := separateGuestIndex(line, len(actions)); index >= 0 {
			return index, nil
		}
	}
}

func separateGuestIndex(line string, count int) int {
	number, err := strconv.Atoi(line)
	if err != nil || number < 1 || number > count || strconv.Itoa(number) != line {
		return -1
	}
	return number - 1
}

func editSeparateGuestDraft(ctx context.Context, reader *bufio.Reader, out io.Writer, page, action string, draft separateGuestDraft) (separateGuestWire, error) {
	wire := separateGuestWire{page, action, draft.decision}
	for {
		allFilled := true
		var preview strings.Builder
		fmt.Fprintf(&preview, "Draft (not sent) · Action %q\n", action)
		for index, field := range draft.fields {
			fmt.Fprintf(&preview, "  %d. %s · %s", index+1, field.path, escapeTaskTerminal(field.hint))
			if value, ok := field.object[field.key]; ok {
				fmt.Fprintf(&preview, " = %q\n", value)
			} else {
				fmt.Fprintln(&preview, "(blank)")
				allFilled = false
			}
		}
		for _, path := range draft.empty {
			fmt.Fprintln(&preview, " ", path, "= {}")
		}
		canSend := false
		if allFilled {
			encoded, err := separateJSONLine(wire)
			if err != nil {
				return wire, errors.New("Could not encode this draft")
			}
			canSend = len(encoded) <= entry.LocalReplyLimit
			if !canSend {
				fmt.Fprintf(&preview, "The encoded draft is %d bytes, above the %d-byte limit. Shorten it and review it again.\n", len(encoded), entry.LocalReplyLimit)
			}
		}
		prompt := "Enter a field number to fill in or edit that field, or press Enter to leave."
		if canSend {
			prompt = "Review the draft, then enter 'send'. To edit a field, enter its number. Press Enter to leave."
		}
		if _, err := io.WriteString(out, preview.String()); err != nil {
			return wire, err
		}
		line, err := sitAnswer(ctx, reader, out, prompt)
		if err != nil {
			return wire, err
		}
		if canSend && line == "send" {
			return wire, nil
		}
		if index := separateGuestIndex(line, len(draft.fields)); index >= 0 {
			field := draft.fields[index]
			value, err := sitPrompt(ctx, reader, out, field.path+": Enter one line of text. Press Enter to leave it blank, or Ctrl+C to discard the entire draft.")
			if errors.Is(err, io.EOF) {
				return wire, errSitLeave
			}
			if err != nil {
				return wire, err
			}
			field.object[field.key] = value
		}
	}
}
