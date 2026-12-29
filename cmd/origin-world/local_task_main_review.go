package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/worldpack/timeline"
)

var errSitReview = errors.New("review-bundle")

const mainReviewInvitation = "Want to hand this history to someone else? Enter “review-bundle” to inspect it first, then decide whether to save a separate bundle."

// This scope is only made by the ordinary bundle door after explicit trust
// and a checked working copy. It is not available to the general sit locator.
type mainCarrySeat struct {
	workspaceRoot, abi, ruleSource string
	original                       entry.MainCarryPin
	ruleInfo                       os.FileInfo
}

func (s *mainCarrySeat) canReview(head sitHead) bool {
	return s != nil && head.step > 0 && head.law == s.original.World
}

func (s *mainCarrySeat) offerReview(ctx context.Context, in *bufio.Reader, out io.Writer, target sitTarget, head sitHead) error {
	answer, err := sitAnswer(ctx, in, out, mainReviewInvitation+" Press Enter to leave.")
	if errors.Is(err, errSitLeave) || err == nil && answer != "review-bundle" {
		return nil
	}
	if err != nil {
		return err
	}
	return s.review(ctx, in, out, target, head)
}

func (s *mainCarrySeat) review(ctx context.Context, in *bufio.Reader, out io.Writer, target sitTarget, head sitHead) error {
	cut := entry.MainCarryPin{World: target.world, Head: head.step, Digest: head.digest, RuleHash: s.original.RuleHash}
	var nonce [6]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	short := strings.TrimPrefix(cut.Digest, "sha256:")[:12]
	destination := filepath.Join(s.workspaceRoot, fmt.Sprintf("saved-step%d-%s-%x", cut.Head, short, nonce))
	rulePath := filepath.Join(filepath.Dir(target.root), "task.star")
	published, err := entry.CarryLocalTask(ctx, entry.LocalTaskCarry{
		Root: target.root, Output: destination, History: target.history, ABI: s.abi, RulePaths: []string{rulePath},
		OpenRule: func(path string) ([]byte, os.FileInfo, error) {
			source, info, err := openCarryRule(path)
			if path == rulePath && (err != nil || !os.SameFile(s.ruleInfo, info) || string(source) != s.ruleSource) {
				return nil, nil, errors.New("The working copy's rule is no longer the original rule trusted for this operation; nothing was saved. Reopen it and select again.")
			}
			return source, info, err
		},
		CompileRule: compileCarryTask,
		ReviewMain: &entry.MainCarryReview{
			Original: s.original, Cut: cut,
			Inspect: func(book timeline.History, source string) error {
				return inspectMainCarry(ctx, in, out, s.original, cut, book, source, destination)
			},
		},
	})
	if errors.Is(err, errSitLeave) {
		_, err = fmt.Fprintln(out, "Saving was cancelled; no new bundle was created, and the working copy was not changed.")
		return err
	}
	if err != nil {
		return fmt.Errorf("Could not save a new bundle: %w", err)
	}
	_, err = fmt.Fprintf(out, "Saved a new bundle: %s\nWorld: %s · main step %d\nFingerprint: %s\nSelect only the single bundle folder shown above. The program did not send it or write back to the source.\n",
		escapeTaskTerminal(published), cut.World, cut.Head, cut.Digest)
	return err
}

func inspectMainCarry(ctx context.Context, in *bufio.Reader, out io.Writer, original, cut entry.MainCarryPin, book timeline.History, source, destination string) error {
	if len(book.Events) != cut.Head {
		return errors.New("Not a single-rule main history that can be verified step by step")
	}
	if _, err := fmt.Fprintf(out, "Review bundle · %s · main step %d\nFingerprint: %s\nRule source SHA-256: %s\nLocal-only creation time: %s\n"+
		"This includes the entire main history from step 0 through this point: prior actions and data (including any written text), initial state, replayable state at each step (which may include private information), and the rule source; it is not just this page.\n"+
		"It does not include the work book, tickets, branches, or neighboring files, and it does not transfer read/write permissions. The program does not send or write back; give only the one directory marked above to someone already authorized to read the full bundle.\n",
		cut.World, cut.Head, cut.Digest, cut.RuleHash, escapeTaskTerminal(destination)); err != nil {
		return err
	}
	at := 0
	if err := writeMainReviewStep(out, book, at); err != nil {
		return err
	}
	prompt := fmt.Sprintf("Enter a step number (0–%d)", cut.Head)
	if cut.Head >= 3 {
		prompt += ", for example, enter 3 to view step 3"
	}
	prompt += "; or enter “previous”, “next”, “show-state”, or “show-rule”.\n"
	// Long state and rule listings can push the header off screen. Only the
	// cursor moves; both fingerprints belong to the same fixed handoff.
	prompt += fmt.Sprintf("Received source bundle: step %d · fingerprint %s\nHistory to save: main steps 0–%d · fingerprint %s\n",
		original.Head, original.Digest, cut.Head, cut.Digest)
	for {
		choice := fmt.Sprintf("Viewing step %d; browsing does not change the save range.\nEnter “save-bundle” to save locally only. Press Enter to leave it unshared.", at)
		answer, err := sitAnswer(ctx, in, out, prompt+choice)
		if err != nil {
			return err
		}
		switch answer {
		case "save-bundle":
			return nil
		case "show-state":
			if err := writeMainReviewState(out, book, at); err != nil {
				return err
			}
			continue
		case "show-rule":
			for _, line := range strings.Split(source, "\n") {
				if _, err := fmt.Fprintf(out, "| %s\n", strconv.Quote(line)); err != nil {
					return err
				}
			}
			continue
		case "previous":
			at = max(0, at-1)
		case "next":
			at = min(cut.Head, at+1)
		default:
			step, err := strconv.Atoi(answer)
			if err != nil || step < 0 || step > cut.Head || strconv.Itoa(step) != answer {
				if _, err := fmt.Fprintln(out, "No bundle was saved; enter a step number from this history or one of the listed options."); err != nil {
					return err
				}
				continue
			}
			at = step
		}
		if err := writeMainReviewStep(out, book, at); err != nil {
			return err
		}
	}
}

func writeMainReviewStep(out io.Writer, book timeline.History, at int) error {
	if at == 0 {
		_, err := fmt.Fprintln(out, "Step 0 · No resident action was recorded at the start; enter “show-state” to view the full initial state.")
		return err
	}
	event := book.Events[at-1]
	if event.Kind != "step" || event.Step != at {
		return errors.New("Not a single-rule main action that can be verified")
	}
	request, err := taskRequest(event.Payload, "action")
	if err != nil {
		return err
	}
	action := request.first
	if !request.present {
		action = "tick"
	}
	_, err = fmt.Fprintf(out, "Step %d · Action: %q\nData and original text written: %s\n",
		at, action, readableMainReviewJSON(request.data))
	return err
}

func writeMainReviewState(out io.Writer, book timeline.History, at int) error {
	var state taskState
	if err := json.Unmarshal(book.States[at], &state); err != nil {
		return err
	}
	actions, err := json.Marshal(state.Actions)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "Step %d · Full state (including private content)\nInternal state: %s\nPublic view: %s\nActions available next: %s\nTerminal state: %t\nRule: %q\n",
		at, readableMainReviewJSON(state.State), readableMainReviewJSON(state.View), readableMainReviewJSON(actions), state.Done, state.Law); err != nil {
		return err
	}
	if at != 0 {
		event := book.Events[at-1]
		_, err := fmt.Fprintf(out, "Record %d · Original bytes of the record written at this step: %q\n", event.Position, event.Payload)
		return err
	}
	return nil
}

var mainReviewJSONString = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

// Decode only the string tokens for the screen. Keep all keys, in order,
// and leave numbers and other tokens alone. Quote every decoded string so
// control and direction-changing characters cannot act on the terminal.
func readableMainReviewJSON(raw []byte) string {
	return escapeTaskTerminal(mainReviewJSONString.ReplaceAllStringFunc(string(raw), func(token string) string {
		var value string
		if json.Unmarshal([]byte(token), &value) != nil {
			return token
		}
		return strconv.Quote(value)
	}))
}
