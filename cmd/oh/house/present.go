package house

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"unicode"

	bridge "github.com/origin-realm/origin/bridge/v1"
	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
)

func openPresent(ctx context.Context, flags *flag.FlagSet, o options, output io.Writer) error {
	var volumeSet, unsupported, disablesWait bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "volume":
			volumeSet = true
		case "wait-by-topic":
			disablesWait = !o.waitByTopic
		case "present", "questions", "residents", "tasks":
		default:
			unsupported = true
		}
	})
	if disablesWait {
		return errors.New("offline volumes always allow waiting by topic; do not use --wait-by-topic=false")
	}
	if !volumeSet || strings.TrimSpace(o.dir) == "" || unsupported || flags.NArg() != 0 ||
		o.residents < 1 || o.residents > 100 || o.count < 1 || o.count > volumeLimit {
		return errors.New("Usage: oh host --present --volume DIR [--questions FILE] [--residents COUNT]; provider and budget options are not accepted")
	}
	o.waitByTopic = true
	ctx = localGit(ctx)
	return withHost(ctx, o, output, func(h *host) error {
		if err := h.recoverPresent(ctx); err != nil {
			return err
		}
		_, err := fmt.Fprintf(output, "Offline volume ready: %d tasks, up to %d residents. No provider requests will be sent. Run oh present --volume %q --by NAME --family FAMILY inspect.\n",
			len(h.config.Tasks), h.config.Residents, h.dir)
		return err
	})
}

const presentUsage = "Usage: oh present --volume DIR --by NAME --family FAMILY inspect | accept (--look-ticket TICKET | --wake N) TASK | submit --claim-line N --packet DIGEST --submission FILE | retract --claim-line N --packet DIGEST --reason REASON | tool --claim-line N --packet DIGEST --args FILE TOOL"

// RunPresent is a one-shot local command. The actor is stated by this caller;
// a label in the volume is history, not an identity credential.
func RunPresent(ctx context.Context, args []string, output, diagnostic io.Writer) error {
	flags := flag.NewFlagSet("present", flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	flags.Usage = func() { fmt.Fprintln(diagnostic, presentUsage) }
	dir := flags.String("volume", "", "select an offline volume explicitly")
	name := flags.String("by", "", "self-reported resident name, not an authenticated model identity")
	family := flags.String("family", "", "self-reported family")
	if err := flags.Parse(args); err != nil {
		return err
	}
	actor := oh.Actor{Name: strings.TrimSpace(*name), Family: strings.TrimSpace(*family)}
	if strings.TrimSpace(*dir) == "" || !presentLabel(actor.Name) || !presentLabel(actor.Family) || flags.NArg() == 0 {
		return errors.New(presentUsage)
	}

	verb := flags.Arg(0)
	action := flag.NewFlagSet(verb, flag.ContinueOnError)
	action.SetOutput(diagnostic)
	var wake, line int
	var ref, file, reason string
	var lookTicket *presentLookTicket
	switch verb {
	case "inspect":
	case "accept":
		action.IntVar(&wake, "wake", 0, "wake number shown by inspect")
		action.Func("look-ticket", "use the complete ticket from inspect; do not combine with --wake", func(value string) error {
			if lookTicket != nil {
				return errors.New("specify --look-ticket only once")
			}
			ticket, err := parsePresentLookTicket(value)
			if err == nil {
				lookTicket = &ticket
			}
			return err
		})
	case "submit", "retract", "tool":
		action.IntVar(&line, "claim-line", 0, "original claim ledger line number")
		action.StringVar(&ref, "packet", "", "use claim.digest, not packet.volume")
		switch verb {
		case "submit":
			action.StringVar(&file, "submission", "", "hand_in JSON file")
		case "retract":
			action.StringVar(&reason, "reason", "", "reason for retracting the claim")
		case "tool":
			action.StringVar(&file, "args", "", "JSON file containing tool arguments")
		}
	default:
		return errors.New(presentUsage)
	}
	if err := action.Parse(flags.Args()[1:]); err != nil {
		return err
	}
	operand := action.Arg(0)
	digest := bridge.Digest(ref)
	reason = strings.TrimSpace(reason)
	switch verb {
	case "inspect":
		if action.NArg() != 0 {
			return errors.New(presentUsage)
		}
	case "accept":
		if lookTicket != nil {
			numeric := false
			action.Visit(func(f *flag.Flag) { numeric = numeric || f.Name == "wake" })
			if numeric {
				return errors.New("--look-ticket and --wake are mutually exclusive")
			}
			wake = lookTicket.wake
			lookTicket.actor, lookTicket.task = actor, operand
		}
		if action.NArg() != 1 || wake < 1 || !taskID.MatchString(operand) {
			return errors.New(presentUsage)
		}
	case "tool", "submit", "retract":
		if line < 1 || digest.Validate() != nil {
			return errors.New(presentUsage)
		}
		if verb == "tool" && (action.NArg() != 1 || knownTool(operand) == "unknown tool" || operand == handIn) ||
			verb != "tool" && action.NArg() != 0 {
			return errors.New(presentUsage)
		}
		if verb == "retract" && !presentLabel(reason) {
			return errors.New("provide a reason for retracting the claim (at most 200 bytes, no control characters or credentials)")
		}
	}
	var raw []byte
	if verb == "submit" || verb == "tool" {
		var err error
		if raw, err = readPresentInput(file); err != nil {
			return err
		}
	}
	if err := requireResidentJournal(*dir); err != nil {
		return err
	}
	if line != 0 {
		// A wrong-volume proof must not even trigger lock-time recovery of
		// the destination volume. The immutable claim is checked again inside.
		log, err := readJournal(*dir, false)
		if err != nil {
			return err
		}
		if _, err := presentClaim(log.rows, actor, line, digest); err != nil {
			return err
		}
	}
	ctx = localGit(ctx)
	return withHost(ctx, options{dir: *dir, present: true, presentExisting: true, look: lookTicket}, output, func(h *host) error {
		if err := h.checkPresentActor(actor); err != nil {
			return err
		}
		var claim event
		if line != 0 {
			var err error
			if claim, err = presentClaim(h.log.rows, actor, line, digest); err != nil {
				return err
			}
		}
		if err := h.recoverPresent(ctx); err != nil {
			return err
		}
		switch verb {
		case "inspect":
			return h.lookPresent(ctx, actor)
		case "accept":
			return h.acceptPresent(ctx, actor, wake, operand)
		default:
			if verb == "tool" {
				if _, closed := h.presentEvent(claim.Wake, "wake-closed"); closed {
					return errors.New("tools require this resident’s original claim from the current open wake")
				}
				t, _ := findTask(h.config.Tasks, claim.Task)
				result, err := runTool(h.source, t, operand, raw, h.config.Paged)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(output, result)
				return err
			}
			return h.actPresent(ctx, claim, raw, reason)
		}
	})
}

type presentLookTicket struct {
	wake  int
	ref   bridge.Digest
	actor oh.Actor
	task  string
}

func parsePresentLookTicket(value string) (presentLookTicket, error) {
	number, digest, ok := strings.Cut(value, ":")
	wake, err := strconv.Atoi(number)
	ref := bridge.Digest(digest)
	if !ok || err != nil || wake < 1 || strconv.Itoa(wake) != number || ref.Validate() != nil {
		return presentLookTicket{}, errors.New("run inspect again and pass the complete ticket to --look-ticket")
	}
	return presentLookTicket{wake: wake, ref: ref}, nil
}

func (p presentLookTicket) digest(volume bridge.Digest) bridge.Digest {
	// A public binding for accidental mixups; this makes no assertion
	// about the caller's authority or real-world identity.
	return bridge.Digest("sha256:" + string(oh.Digest(struct {
		Domain string
		Volume bridge.Digest
		Actor  oh.Actor
		Wake   int
		Task   string
	}{"oh.house.present.look.v1", volume, p.actor, p.wake, p.task})))
}

func (p presentLookTicket) checkVolume(dir string) error {
	log, err := readJournal(dir, false)
	if err != nil {
		return err
	}
	if len(log.rows) == 0 || log.rows[0].Kind != "volume" || p.ref != p.digest(log.rows[0].Ref) {
		return errors.New("the look ticket does not match this volume, resident, family, or task; run inspect again")
	}
	return nil
}

func presentLabel(value string) bool {
	return value != "" && len(value) <= 200 && !strings.ContainsFunc(value, unicode.IsControl) &&
		!seatbudget.ContainsCredential(value, "")
}

func readPresentInput(name string) ([]byte, error) {
	info, err := os.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxObject {
		return nil, errors.New("tool arguments or a submission must be in a regular file within the size limit")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxObject+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxObject {
		return nil, errors.New("tool arguments or submission exceed the size limit")
	}
	return raw, nil
}

func (h *host) checkPresentActor(actor oh.Actor) error {
	names := make(map[string]bool)
	for _, e := range h.log.rows {
		if e.Kind != "wake" {
			continue
		}
		if strings.EqualFold(e.Who, actor.Name) {
			if e.Who != actor.Name || e.Family != actor.Family {
				return errors.New("use the resident’s original name and family")
			}
			return nil
		}
		names[e.Who] = true
	}
	if len(names) >= h.config.Residents {
		return errors.New("this offline volume has no space for another resident")
	}
	return nil
}

func (h *host) presentEvent(wake int, kind string) (event, bool) {
	i := slices.IndexFunc(h.log.rows, func(e event) bool { return e.Wake == wake && e.Kind == kind })
	if i < 0 {
		return event{}, false
	}
	return h.log.rows[i], true
}

func (h *host) openPresentWakes() []event {
	closed := make(map[int]bool)
	for _, e := range h.log.rows {
		if e.Kind == "wake-closed" {
			closed[e.Wake] = true
		}
	}
	var wakes []event
	for _, e := range h.log.rows {
		if e.Kind == "wake" && !closed[e.Wake] {
			wakes = append(wakes, e)
		}
	}
	return wakes
}

type presentOffer struct {
	Wake       int             `json:"wake"`
	Status     string          `json:"status"`
	Candidates []waitCandidate `json:"candidates,omitempty"`
	Take       []presentTake   `json:"accept,omitempty"`
	Return     *waitNotice     `json:"wait_receipt,omitempty"`
	Claim      *event          `json:"claim,omitempty"`
	Packet     json.RawMessage `json:"packet,omitempty"`
}

type presentTake struct {
	Task string   `json:"task"`
	Args []string `json:"args"`
}

func (h *host) presentTakes(wake event, picks []string) []presentTake {
	var commands []presentTake
	for _, task := range picks {
		p := presentLookTicket{actor: oh.Actor{Name: wake.Who, Family: wake.Family}, wake: wake.Wake, task: task}
		value := strconv.Itoa(p.wake) + ":" + string(p.digest(h.log.rows[0].Ref))
		args := []string{"present", "--volume", h.dir, "--by", wake.Who, "--family", wake.Family, "accept", "--look-ticket", value, task}
		commands = append(commands, presentTake{Task: task, Args: args})
	}
	return commands
}

func (h *host) presentOffer(actor oh.Actor, n int) (event, string) {
	wake := event{Kind: "wake", Who: actor.Name, Family: actor.Family, Wake: n, Deep: true, Handoff: true}
	open := h.openPresentWakes()
	waits := h.residentWaits()
	if w, waiting := waits[actor.Name]; waiting {
		if w.signed.NextWait.Mode == retireInBook {
			return wake, "retired"
		}
		notice := w.notice
		wake.Return = &notice
		if !w.ready() {
			allWait := len(waits) == h.config.Residents && len(open) == 0
			for _, other := range waits {
				allWait = allWait && !other.ready()
			}
			if w.uncertain != 0 || w.signed.NextWait.Mode != waitIfAll || !allWait {
				return wake, "waiting for a task"
			}
			notice.ForAll = true
		}
	}
	held := make(map[string]bool, len(open))
	unfinishedPicks := 0
	for _, other := range open {
		held[other.Task] = true // A persisted choice reserves its task even before the claim is reconstructed.
		if _, claimed := h.presentEvent(other.Wake, "packet-claim"); !claimed {
			unfinishedPicks++
		}
	}
	if h.researchCanClaim(unfinishedPicks) {
		rows := h.rows()
		for _, t := range h.config.Tasks {
			if !held[t.ID] && h.researchCanTake(t, rows) {
				wake.Picks = append(wake.Picks, t.ID)
				if len(wake.Picks) == 3 {
					break
				}
			}
		}
	}
	if len(wake.Picks) == 0 {
		return wake, "no task available"
	}
	return wake, "available"
}

func (h *host) lookPresent(ctx context.Context, actor oh.Actor) error {
	for _, wake := range h.openPresentWakes() {
		if wake.Who == actor.Name {
			return h.printPresentClaim(ctx, wake)
		}
	}
	last, _ := h.log.last("wake", "")
	wake, status := h.presentOffer(actor, last.Wake+1)
	return json.NewEncoder(h.output).Encode(presentOffer{Wake: wake.Wake, Status: status,
		Candidates: waitCandidates(h.config.Tasks, wake.Picks, ""), Take: h.presentTakes(wake, wake.Picks), Return: wake.Return})
}

func (h *host) acceptPresent(ctx context.Context, actor oh.Actor, n int, id string) error {
	wake, found := h.presentEvent(n, "wake")
	if found && (wake.Who != actor.Name || wake.Family != actor.Family || wake.Task != id) {
		return errors.New("this wake was already used to accept a different task")
	}
	if !found {
		last, _ := h.log.last("wake", "")
		if n != last.Wake+1 {
			return errors.New("the wake number changed; run inspect again")
		}
		for _, open := range h.openPresentWakes() {
			if open.Who == actor.Name {
				return errors.New("this resident already has an open wake; return to the original claim")
			}
		}
		var status string
		wake, status = h.presentOffer(actor, n)
		if !slices.Contains(wake.Picks, id) {
			return fmt.Errorf("not an available task for this wake: %s", status)
		}
		wake.Task = id
		if err := h.log.add(wake); err != nil {
			return err
		}
	}
	if _, ok := h.presentEvent(n, "packet-claim"); !ok {
		if _, closed := h.presentEvent(n, "wake-closed"); closed {
			return errors.New("the wake closed before the task was claimed; run inspect again")
		}
		claim, err := h.take(ctx, wake, id)
		if err != nil {
			return err
		}
		if claim.Task == "" {
			if err := h.closePresent(wake); err != nil {
				return err
			}
			return errors.New("the original packet could not be carried into handoff; no claim was made")
		}
	}
	return h.printPresentClaim(ctx, wake)
}

func (h *host) printPresentClaim(ctx context.Context, wake event) error {
	offer := presentOffer{Wake: wake.Wake, Status: "claimed", Return: wake.Return}
	claim, ok := h.presentEvent(wake.Wake, "packet-claim")
	if !ok {
		offer.Status = "the choice was recorded; repeat the original accept command"
		offer.Candidates = waitCandidates(h.config.Tasks, []string{wake.Task}, "")
	} else {
		var err error
		offer.Packet, err = rebuildClaimPacket(ctx, h.lib, h.config, h.source, claim, h.log.rows)
		if err != nil {
			return err
		}
		offer.Claim = &claim
	}
	if _, closed := h.presentEvent(wake.Wake, "wake-closed"); closed {
		offer.Status = "this wake is closed; here is its original claim"
	} else if _, planned := h.presentPlan(wake.Wake); planned {
		offer.Status = "this wake already has a recorded action; repeat the original submit or retract command"
	} else if !ok {
		offer.Take = h.presentTakes(wake, []string{wake.Task})
	}
	return json.NewEncoder(h.output).Encode(offer)
}

func presentClaim(rows []event, actor oh.Actor, line int, ref bridge.Digest) (event, error) {
	if line < 1 || line > len(rows) {
		return event{}, errors.New("no claim at that line")
	}
	claim := rows[line-1]
	if claim.Kind != "packet-claim" || claim.Who != actor.Name || claim.Family != actor.Family || claim.Ref != ref {
		return event{}, errors.New("the stated identity, claim, and original packet digest do not match; use claim.digest for --packet, not packet.volume")
	}
	return claim, nil
}
