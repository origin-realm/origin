package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

func runTaskSeparateGuestCLI(ctx context.Context, dir string, stdin *os.File, out, errOut io.Writer) int {
	return runTaskSeparateGuestWaitCLI(ctx, dir, 0, stdin, out, errOut)
}

func runTaskSeparateGuestWaitCLI(ctx context.Context, dir string, wait time.Duration, stdin *os.File, out, errOut io.Writer) int {
	var input io.Reader
	if stdout, ok := out.(*os.File); ok && stdout != nil && stdin != nil && sitTerminal(stdout) && sitTerminal(stdin) {
		input = stdin
	}
	if wait > 0 && input != nil {
		if err := checkSeparateWaitGate(ctx, dir); err != nil {
			fmt.Fprintln(errOut, "separate --guest:", err)
			return 1
		}
	}
	if err := runTaskSeparateGuestWithWait(ctx, dir, wait, input, out, waitSeparateChange); err != nil {
		fmt.Fprintln(errOut, "separate --guest:", escapeTaskTerminal(err.Error()))
		return 1
	}
	return 0
}

type separateGuestPoll func(context.Context, time.Duration, func() (bool, error)) (bool, error)

func runTaskSeparateGuestWithWait(ctx context.Context, dir string, wait time.Duration, in io.Reader, out io.Writer, poll separateGuestPoll) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir = filepath.Clean(filepath.FromSlash(dir))
	if !filepath.IsAbs(dir) {
		return errors.New("Select this seat's channel by its absolute directory path")
	}
	dirID, err := entry.LocalTaskDirectoryID(dir)
	if err != nil {
		return errors.New("This seat's channel must be an existing regular directory")
	}
	waiting := wait > 0 && in != nil
	var gateDeadline time.Time
	var snapshot separateGuestSnapshot
	first := true
	inspect := func(inspectCtx context.Context) (bool, error) {
		if err := inspectCtx.Err(); err != nil {
			return false, err
		}
		if current, err := entry.LocalTaskDirectoryID(dir); err != nil || current != dirID {
			return false, errors.New("This seat's channel changed. Nothing was sent")
		}
		if err := inspectCtx.Err(); err != nil {
			return false, err
		}
		current, err := readSeparateGuestSnapshot(inspectCtx, dir, snapshot, in != nil, waiting)
		if err != nil {
			return false, err
		}
		if err := inspectCtx.Err(); err != nil {
			return false, err
		}
		if id, err := entry.LocalTaskDirectoryID(dir); err != nil || id != dirID {
			return false, errors.New("This seat's channel changed. Nothing was sent")
		}
		if err := inspectCtx.Err(); err != nil {
			return false, err
		}
		if err := current.show(out, snapshot, first, in != nil, waiting); err != nil {
			return false, err
		}
		ready := current.page.Done || current.canReply()
		if first && waiting && !ready {
			if _, err := fmt.Fprintln(out, "Waiting for this seat's page to accept input or become final. Press Ctrl+C to stop waiting."); err != nil {
				return false, err
			}
		}
		snapshot, first = current, false
		return ready, nil
	}
	if waiting {
		waitCtx, cancel := context.WithTimeout(ctx, wait)
		gateDeadline, _ = waitCtx.Deadline()
		ready, err := poll(waitCtx, separateWaitInterval, func() (bool, error) { return inspect(separateGateWindow{waitCtx}) })
		if err == nil {
			err = waitCtx.Err()
		}
		cancel()
		if parentErr := ctx.Err(); parentErr != nil {
			return parentErr
		}
		if errors.Is(err, context.DeadlineExceeded) {
			_, err := fmt.Fprintln(out, "The wait timed out. Nothing was sent this time.")
			return err
		}
		if err != nil || !ready {
			return err
		}
	} else if _, err := inspect(ctx); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if !snapshot.canReply() {
		return nil
	}
	// The waiting deadline never becomes the interactive editing deadline.
	return replySeparateGuest(ctx, dir, dirID, snapshot, in, out, gateDeadline)
}

type separateGuestAnswerState int

const (
	separateGuestNoAnswer separateGuestAnswerState = iota
	separateGuestSameAnswer
	separateGuestOldAnswer
	separateGuestUnreadableAnswer
)

type separateGuestSnapshot struct {
	page              separatePage
	scene             map[string]json.RawMessage
	view, old         []byte
	answer            separateGuestAnswerState
	actions, readOnly []string
	drafts            []separateGuestDraft
}

func (s separateGuestSnapshot) canReply() bool {
	return len(s.drafts) != 0 && (s.answer == separateGuestNoAnswer || s.answer == separateGuestOldAnswer)
}

func readSeparateGuestSnapshot(ctx context.Context, dir string, previous separateGuestSnapshot, interactive, waiting bool) (separateGuestSnapshot, error) {
	view, err := readSeparateMessage(ctx, dir, separateViewName, 128<<10)
	if waiting && errors.Is(err, os.ErrNotExist) {
		return separateGuestSnapshot{}, nil
	}
	if err != nil {
		return separateGuestSnapshot{}, errors.New("Could not read this seat's page")
	}
	s := previous
	if s.view == nil || !bytes.Equal(view, s.view) {
		page, scene, err := separateGuestPage(view)
		if err != nil {
			return separateGuestSnapshot{}, err
		}
		s = separateGuestSnapshot{view: view, page: page, scene: scene}
		if interactive && !page.Done {
			forms, _ := separateObject(scene["forms"])
			for _, action := range page.Actions {
				if draft, ok := newSeparateGuestDraft(page.Page, action, forms[action]); ok {
					s.actions, s.drafts = append(s.actions, action), append(s.drafts, draft)
				} else {
					s.readOnly = append(s.readOnly, action)
				}
			}
		}
	}
	if interactive && !s.page.Done && (waiting || len(s.page.Actions) != 0) {
		if err := ctx.Err(); err != nil {
			return separateGuestSnapshot{}, err
		}
		s.old, s.answer = readSeparateGuestAnswer(ctx, dir, s.page.Page)
	}
	return s, nil
}

func readSeparateGuestAnswer(ctx context.Context, dir, page string) ([]byte, separateGuestAnswerState) {
	raw, err := readSeparateMessage(ctx, dir, separateAnswerName, entry.LocalReplyLimit)
	if errors.Is(err, os.ErrNotExist) {
		return nil, separateGuestNoAnswer
	}
	answer, parseErr := parseSeparateAnswer(raw)
	if err != nil || parseErr != nil {
		return nil, separateGuestUnreadableAnswer
	}
	if answer.page == page {
		return nil, separateGuestSameAnswer
	}
	return raw, separateGuestOldAnswer
}

func (s separateGuestSnapshot) show(out io.Writer, previous separateGuestSnapshot, first, interactive, waiting bool) error {
	changed := first || !bytes.Equal(s.view, previous.view)
	if s.view == nil {
		if changed {
			_, err := fmt.Fprintln(out, "No public page is available for this seat yet.")
			return err
		}
		return nil
	}
	if changed {
		if err := writeSeparateGuestPage(out, s.page, s.scene); err != nil {
			return err
		}
	}
	if s.page.Done || !changed && s.answer == previous.answer {
		return nil
	}
	if !interactive {
		if len(s.page.Actions) != 0 {
			_, err := fmt.Fprintln(out, "This is read-only output. You cannot enter or send a reply here.")
			return err
		}
		return nil
	}
	statusChanged := first || s.answer != previous.answer
	var status string
	switch s.answer {
	case separateGuestSameAnswer:
		if statusChanged {
			status = "This seat already has a reply for this page. It has not been verified that the host processed or accepted it. The reply is read-only here and will not be overwritten."
		}
	case separateGuestUnreadableAnswer:
		if statusChanged {
			status = "Could not confirm which page the existing reply belongs to. It is read-only here and will not be overwritten."
		}
	default:
		if len(s.readOnly) != 0 {
			if _, err := fmt.Fprintf(out, "These actions are displayed here but cannot be completed from this entry point: %q\n", s.readOnly); err != nil {
				return err
			}
		}
		if s.answer == separateGuestOldAnswer && (waiting && statusChanged || !waiting && s.canReply()) {
			status = "The reply to the previous page remains. Leaving will not withdraw it. Do not resend it."
		} else if waiting && !s.canReply() && s.answer == separateGuestNoAnswer &&
			(previous.view == nil || previous.answer != separateGuestNoAnswer) {
			status = "This seat has no reply yet."
		}
	}
	if status != "" {
		_, err := fmt.Fprintln(out, status)
		return err
	}
	return nil
}
