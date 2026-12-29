package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/cmd/origin-world/entry"
)

const (
	separateUsage        = "Local separate-seat host: origin-world separate --config <absolute-config.json> [--for 5m]\nLocal separate-seat guest: origin-world separate --guest <absolute-seat-directory> [--wait 5m]"
	separateViewName     = "view.json"
	separateAnswerName   = "answer.json"
	separateStateName    = "state.json"
	separateLockName     = "owner.lock"
	separateInstructions = "Read only this channel's view.json. When the actions list is non-empty, write the page ID from this page, one of its action values, and a decision object as a UTF-8 JSON file, then atomically replace this channel's answer.json with the completed file. When the actions list is empty, do not submit a response. The host will reread it after its next scan; do not resubmit an old page."
	separateRejected     = "This response contains no result for this seat to confirm. Review the current page; do not resubmit an old answer."
)

type separatePage struct {
	Page         string          `json:"page"`
	Scene        json.RawMessage `json:"scene"`
	Actions      []string        `json:"actions"`
	Common       json.RawMessage `json:"common,omitempty"`
	Done         bool            `json:"done"`
	Instructions string          `json:"instructions"`
	Notice       string          `json:"notice,omitempty"`
}

type separateTicket struct {
	Page     string `json:"page"`
	Seen     string `json:"seen,omitempty"`
	Rejected bool   `json:"rejected,omitempty"`
}

type separateState struct {
	Version int                       `json:"version"`
	Binding string                    `json:"binding"`
	Ready   bool                      `json:"ready"`
	Step    int                       `json:"step"`
	Digest  string                    `json:"digest"`
	Law     string                    `json:"law"`
	Tickets map[string]separateTicket `json:"tickets,omitempty"`
}

type separateAnswer struct {
	page, action string
	decision     json.RawMessage
}

func runTaskSeparateCLI(ctx context.Context, args []string, out, errOut io.Writer) int {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(out, separateUsage)
		return 0
	}
	var duration time.Duration
	if len(args) == 4 && (args[0] == "--config" && args[2] == "--for" || args[0] == "--guest" && args[2] == "--wait") {
		var err error
		duration, err = parseSeparateDuration(args[3])
		if err != nil {
			fmt.Fprintln(errOut, "separate:", err)
			return 1
		}
	} else if len(args) != 2 || args[0] != "--config" && args[0] != "--guest" {
		fmt.Fprintln(errOut, separateUsage)
		return 1
	}
	if args[0] == "--guest" {
		if duration != 0 {
			return runTaskSeparateGuestWaitCLI(ctx, args[1], duration, os.Stdin, out, errOut)
		}
		return runTaskSeparateGuestCLI(ctx, args[1], os.Stdin, out, errOut)
	}
	if duration != 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, duration)
		defer cancel()
	}
	if err := runTaskSeparateHost(ctx, filepath.FromSlash(args[1]), duration != 0); err != nil {
		if duration != 0 && errors.Is(err, context.DeadlineExceeded) {
			fmt.Fprintln(out, "The separate-seat wait timed out; no response was collected at shutdown. Read the public page again before submitting next time.")
			return 0
		}
		fmt.Fprintln(errOut, "separate:", err)
		return 1
	}
	fmt.Fprintln(out, "Separate-seat channels verified; each seat should reread its own page.")
	return 0
}

func runTaskSeparate(ctx context.Context, configPath string) error {
	return runTaskSeparateHost(ctx, configPath, false)
}

func runTaskSeparateHost(ctx context.Context, configPath string, foreground bool) error {
	if err := separateWaitContextErr(ctx); err != nil {
		return err
	}
	cfg, err := loadSeparateConfig(configPath)
	if err != nil {
		return err
	}
	seats := make([]string, 0, len(cfg.Seats))
	for key := range cfg.Seats {
		seats = append(seats, key)
	}
	slices.Sort(seats)
	dirs, err := separateDirectories(cfg, configPath, seats)
	if err != nil {
		return err
	}
	if _, err := readSeparateFile(cfg.Private, separateLockName, 0); errors.Is(err, os.ErrNotExist) {
		files, err := os.ReadDir(cfg.Private)
		if err != nil || len(files) != 0 {
			return errors.New("The new host's private directory must be empty; existing files are not taken over")
		}
		if err := checkNewSeparateChannels(cfg, seats); err != nil {
			return err
		}
	} else if err != nil {
		return errors.New("The host lock is not a regular empty lock file, or it is already held by a host")
	}
	owner, err := chronos.OpenPersistentLedger(filepath.Join(cfg.Private, separateLockName))
	if err != nil {
		return errors.New("Could not exclusively acquire the host lock; wait for the current host command to finish, then reread")
	}
	defer owner.Release()

	rootSource, err := readSeparateRule(cfg.Rule)
	if err != nil {
		return errors.New("Could not read the explicitly selected task-v1 root rule")
	}
	var fork string
	var next []string
	if len(cfg.Successors) != 0 {
		fork, next = cfg.Successors[0], cfg.Successors[1:]
	}
	host, err := loadTaskHost(rootSource, fork, next, readSeparateRule)
	if err != nil || host.laws[0].id != cfg.World {
		return errors.New("The selected rule chain cannot be bound to the explicitly selected task-v1 world")
	}
	laws := make([]string, len(host.laws))
	for i, law := range host.laws {
		laws[i] = law.id
	}
	bound, err := json.Marshal(struct {
		Config separateConfig
		Dirs   map[string]string
		Laws   []string
	}{cfg, dirs, laws})
	if err != nil {
		return err
	}
	state, err := readSeparateState(cfg, seats, separateFingerprint(bound))
	if err != nil {
		return err
	}

	e := host.bind(entry.Engine{Root: cfg.Root})
	target := sitTarget{root: cfg.Root, world: cfg.World, history: cfg.History}
	sweep := func(ctx context.Context, stable map[string]separateInboxStamp) (bool, error) {
		return sweepSeparateHost(ctx, cfg, seats, dirs, e, target, &state, stable)
	}
	if foreground {
		if err := recheckSeparateDirectories(dirs); err != nil {
			return err
		}
		if err := prepareSeparateGates(ctx, cfg, seats, &state); err != nil {
			return err
		}
		return runSeparateForeground(separateGateWindow{ctx}, cfg, seats, &state, sweep)
	}
	_, err = sweep(ctx, nil)
	return err
}

func sweepSeparateHost(ctx context.Context, cfg separateConfig, seats []string, dirs map[string]string, e entry.Engine, target sitTarget, state *separateState, stable map[string]separateInboxStamp) (bool, error) {
	if err := separateWaitContextErr(ctx); err != nil {
		return false, err
	}
	head, pages, err := readSeparatePages(ctx, e, target, seats)
	if err != nil {
		return false, err
	}
	open := state.Ready && state.Step == head.step && state.Digest == head.digest && state.Law == head.law
	if open {
		open = separatePagesIntact(cfg, seats, state.Tickets, pages)
	}
	_, foreground := ctx.(separateGateWindow)
	tickets, chosen, answer, changed, scanErr := scanSeparateAnswers(cfg, seats, pages, state.Tickets, open, stable, foreground)
	if scanErr != nil {
		return false, scanErr
	}
	if open && !changed {
		return head.done, nil
	}
	renew := !open
	if err := separateWaitContextErr(ctx); err != nil {
		return false, err
	}

	// Invalidate the old offer before attempting a native write or exposing
	// replacement pages. A killed host cannot reuse an interrupted offer.
	state.Ready = false
	if err := writeSeparateFile(cfg.Private, separateStateName, state); err != nil {
		return false, errors.New("Could not remove the old private response; nothing was submitted")
	}
	if err := recheckSeparateDirectories(dirs); err != nil {
		return false, err
	}
	if chosen != "" {
		data, err := json.Marshal(struct {
			Seat     string          `json:"seat"`
			Decision json.RawMessage `json:"decision"`
		}{chosen, answer.decision})
		if err != nil {
			return false, err
		}
		if err := separateWaitContextErr(ctx); err != nil {
			return false, err
		}
		_, err = e.DecideTaskLocal(ctx, cfg.World, cfg.History, entry.LocalTaskDecision{
			At: head.step, Digest: head.digest, Direct: &entry.LocalTaskChoice{Action: answer.action, Data: data},
		}, nil)
		if stop := separateWaitContextErr(ctx); stop != nil {
			return false, stop
		}
		if err != nil {
			ticket := tickets[chosen]
			ticket.Rejected = true
			tickets[chosen] = ticket
		}
		// A new head is not proof of who wrote it, and an unconfirmed answer
		// is never retried. Only another verified public view goes out.
		head, pages, err = readSeparatePages(ctx, e, target, seats)
		if err != nil {
			return false, err
		}
		renew = head.step != state.Step || head.digest != state.Digest || head.law != state.Law
	}
	if err := recheckSeparateDirectories(dirs); err != nil {
		return false, err
	}
	for _, key := range seats {
		if err := separateWaitContextErr(ctx); err != nil {
			return false, err
		}
		ticket, previous := tickets[key], state.Tickets[key]
		newReply := ticket.Seen != previous.Seen
		if !renew && !(newReply && ticket.Rejected) {
			// An unchanged page is not even replaced on disk. A waiting
			// seat's invalid reply cannot change an unrelated seat's page.
			continue
		}
		var token [16]byte
		if _, err := rand.Read(token[:]); err != nil {
			return false, errors.New("Could not open a new public page")
		}
		ticket.Page = hex.EncodeToString(token[:])
		// Only a newly examined reply can carry a notice to a new page.
		ticket.Rejected = newReply && ticket.Rejected
		tickets[key] = ticket
		if err := writeSeparateFileContext(ctx, cfg.Seats[key], separateViewName, separatePublicPage(pages[key], ticket)); err != nil {
			return false, errors.New("The public page was not fully distributed; the next host run will open a new page")
		}
	}
	if err := recheckSeparateDirectories(dirs); err != nil {
		return false, err
	}
	if err := separateWaitContextErr(ctx); err != nil {
		return false, err
	}
	state.Ready, state.Step, state.Digest, state.Law = true, head.step, head.digest, head.law
	state.Tickets = tickets
	if err := writeSeparateFile(cfg.Private, separateStateName, state); err != nil {
		return false, errors.New("The public page was not activated; the next host run will open a new page")
	}
	return head.done, nil
}

func readSeparatePages(ctx context.Context, e entry.Engine, target sitTarget, seats []string) (sitHead, map[string]separatePage, error) {
	head, err := readSitHead(ctx, e, target)
	if err != nil {
		if stop := separateWaitContextErr(ctx); stop != nil {
			return head, nil, stop
		}
		return head, nil, errors.New("Could not read the native verified ledger head for the explicitly selected source ledger")
	}
	pages, err := projectSeparatePages(head, seats)
	return head, pages, err
}

func projectSeparatePages(head sitHead, seats []string) (map[string]separatePage, error) {
	bad := errors.New("The currently verified public surface does not match the separate-seat agreement")
	var view, roles, parts map[string]json.RawMessage
	if json.Unmarshal(head.view, &view) != nil || len(view) < 2 || len(view) > 3 ||
		len(view) == 3 && view["common"] == nil ||
		json.Unmarshal(view["roles"], &roles) != nil || json.Unmarshal(view["seats"], &parts) != nil ||
		len(roles) != len(seats) || len(parts) != len(seats) {
		return nil, bad
	}
	common := view["common"]
	if common != nil && common[0] != '{' {
		return nil, bad
	}
	allowed := make(map[string]bool, len(head.actions))
	for _, action := range head.actions {
		allowed[action] = true
	}
	union := make(map[string]bool, len(allowed))
	pages := make(map[string]separatePage, len(seats))
	active := 0
	for _, key := range seats {
		var name string
		var part map[string]json.RawMessage
		var actions []string
		if key == "" || json.Unmarshal(roles[key], &name) != nil || name == "" ||
			json.Unmarshal(parts[key], &part) != nil || len(part) != 2 ||
			len(part["scene"]) == 0 || part["scene"][0] != '{' ||
			json.Unmarshal(part["actions"], &actions) != nil || actions == nil {
			return nil, bad
		}
		seen := make(map[string]bool, len(actions))
		for _, action := range actions {
			if action == "" || !allowed[action] || seen[action] {
				return nil, bad
			}
			seen[action], union[action] = true, true
		}
		if head.done {
			actions = []string{}
		} else if len(actions) != 0 {
			active++
		}
		pages[key] = separatePage{Scene: part["scene"], Actions: actions, Common: common, Done: head.done, Instructions: separateInstructions}
	}
	if len(allowed) != len(union) || !head.done && active != 1 {
		return nil, bad
	}
	return pages, nil
}

func separatePublicPage(page separatePage, ticket separateTicket) separatePage {
	page.Page = ticket.Page
	if ticket.Rejected {
		page.Notice = separateRejected
	}
	return page
}

func separatePagesIntact(cfg separateConfig, seats []string, tickets map[string]separateTicket, pages map[string]separatePage) bool {
	if len(tickets) != len(seats) {
		return false
	}
	for _, key := range seats {
		ticket := tickets[key]
		want, err := separateJSONLine(separatePublicPage(pages[key], ticket))
		if err != nil || ticket.Page == "" {
			return false
		}
		raw, err := readSeparateFile(cfg.Seats[key], separateViewName, 128<<10)
		if err != nil || !bytes.Equal(raw, want) {
			return false
		}
	}
	return true
}

func scanSeparateAnswers(cfg separateConfig, seats []string, pages map[string]separatePage, last map[string]separateTicket, open bool, stable map[string]separateInboxStamp, foreground bool) (map[string]separateTicket, string, separateAnswer, bool, error) {
	tickets := make(map[string]separateTicket, len(seats))
	var chosen string
	var answer separateAnswer
	changed := false
	for _, key := range seats {
		ticket := last[key]
		tickets[key] = ticket
		stamp, candidate, valid := readSeparateInbox(cfg.Seats[key], ticket.Page)
		if stamp.gateFailed {
			return nil, "", separateAnswer{}, false, errors.New("Could not verify this seat's inbox/outbox gate; nothing was submitted")
		}
		if stamp.gateBusy {
			if foreground {
				continue
			} // Do not block other desks or mark this reply as seen.
			return nil, "", separateAnswer{}, false, errors.New("The inbox/outbox gate is busy; nothing was received this time")
		}
		if stamp.fingerprint == "" || stamp.fingerprint == ticket.Seen {
			continue
		}
		if stable != nil && stamp != stable[key] {
			// Another seat may have woken this sweep. A new or changed
			// answer here is neither consumed nor marked as seen.
			continue
		}
		changed = true
		ticket.Seen = stamp.fingerprint
		// Projection admits exactly one actionable seat. Traversal order
		// cannot select which role acts.
		if open && valid && stamp.answerPage == stamp.offerPage &&
			slices.Contains(pages[key].Actions, candidate.action) {
			chosen, answer = key, candidate
			ticket.Rejected = false
		} else {
			ticket.Rejected = true
		}
		tickets[key] = ticket
	}
	return tickets, chosen, answer, changed, nil
}

func parseSeparateAnswer(raw []byte) (separateAnswer, error) {
	var answer separateAnswer
	bad := errors.New("invalid separate answer")
	if bytes.ContainsAny(bytes.TrimSpace(raw), "\r\n") {
		return answer, bad
	}
	fields, err := separateObject(raw)
	if err != nil || len(fields) != 3 ||
		json.Unmarshal(fields["page"], &answer.page) != nil || len(answer.page) != 32 ||
		json.Unmarshal(fields["action"], &answer.action) != nil || answer.action == "" ||
		len(fields["decision"]) == 0 || fields["decision"][0] != '{' {
		return answer, bad
	}
	answer.decision = fields["decision"]
	return answer, nil
}

// Unlike decoding into a Go struct, matching exact key spellings after this
// rejects aliases. The native Direct path also checks for nested duplicates.
func separateObject(raw []byte) (map[string]json.RawMessage, error) {
	bad := errors.New("invalid separate object")
	if !utf8.Valid(raw) {
		return nil, bad
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, bad
	}
	fields := make(map[string]json.RawMessage)
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] != nil {
			return nil, bad
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, bad
		}
		fields[key] = value
	}
	if token, err := decoder.Token(); err != nil || token != json.Delim('}') {
		return nil, bad
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, bad
	}
	return fields, nil
}
