package house

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/chronos"
	seatbudget "github.com/origin-realm/origin/nous/seatbudget/meter"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/timeline"
)

type options struct {
	repo, revision, dir, limit, endpoint, questions, fakeVersion string
	changeLimit                                                  string
	fake, real, reviewOnly, solo, waitByTopic                    bool
	present, presentExisting                                     bool
	machines, book, deadline, permit                             string
	wakes, residents, count                                      int
	testCut                                                      func(string)
	look                                                         *presentLookTicket
}

func Run(ctx context.Context, verb string, args []string, repo, revision, defaultDir string, output, diagnostic io.Writer) error {
	f := flag.NewFlagSet(verb, flag.ContinueOnError)
	f.SetOutput(diagnostic)
	var o options
	o.repo, o.revision = repo, revision
	f.StringVar(&o.dir, "volume", defaultDir, "resident volume directory")
	switch verb {
	case "packet":
		raw := f.Bool("raw", false, "also print the reconstructed packet")
		if err := f.Parse(args); err != nil {
			return err
		}
		if f.NArg() != 1 {
			return errors.New("Usage: oh packet [--volume DIR] [--raw] TASK")
		}
		return printPacket(ctx, o.dir, f.Arg(0), *raw, output)
	case "pending-review":
		if err := f.Parse(args); err != nil {
			return err
		}
		if f.NArg() != 1 {
			return errors.New("Usage: oh pending-review [--volume DIR] TASK")
		}
		if err := requireResidentJournal(o.dir); err != nil {
			return err
		}
		return printPendingReview(ctx, o.dir, f.Arg(0), output)
	case "resident-ledger":
		line := f.Int("line", 0, "read a submission omitted from handoff, by resident ledger line number")
		if err := f.Parse(args); err != nil {
			return err
		}
		if f.NArg() != 0 || *line < 0 {
			return errors.New("Usage: oh resident-ledger [--volume DIR] [--line NUMBER]")
		}
		log, err := readJournal(o.dir, false)
		if err != nil {
			return err
		}
		if *line != 0 {
			return printArchivedResult(ctx, o.dir, log.rows, *line, output)
		}
		for _, row := range log.rows {
			if err := json.NewEncoder(output).Encode(row); err != nil {
				return err
			}
		}
		return nil
	case "tally":
		group := f.String("group", "", "comma-separated group-arm volume directories, in the order they were opened")
		solo := f.String("solo", "", "comma-separated solo-arm volume directories")
		if err := f.Parse(args); err != nil {
			return err
		}
		if f.NArg() != 0 || *group+*solo == "" {
			return errors.New("Usage: oh tally --group VOLUME,VOLUME --solo VOLUME,VOLUME")
		}
		return tally(ctx, split(*group), split(*solo), output)
	case "host":
		f.StringVar(&o.limit, "budget", "", "US dollar cap for a new volume (default 2.00 in fake mode); resume keeps the original cap")
		f.StringVar(&o.changeLimit, "change-budget", "", "explicitly change and record an existing volume’s US dollar cap")
		f.StringVar(&o.endpoint, "fake-endpoint", "", "optional local fake service endpoint")
		f.StringVar(&o.fakeVersion, "fake-model", fakeModel, "model version for the fake service")
		f.StringVar(&o.questions, "questions", "", "JSON array of existing Oh research question entries")
		f.IntVar(&o.wakes, "wake", 100, "maximum number of wakes this run; 0 only resumes the previous unfinished research wake")
		f.IntVar(&o.residents, "residents", 3, "number of residents in a new volume")
		f.IntVar(&o.count, "tasks", volumeLimit, "number of example tasks in a new volume")
		f.BoolVar(&o.fake, "fake", false, "use simulated residents and spending")
		f.BoolVar(&o.real, "live", false, "enable the paid Anthropic service (authorized operators only)")
		f.BoolVar(&o.present, "present", false, "open an offline research volume without a provider or budget")
		f.StringVar(&o.machines, "machines", "", "0x00 counter machine table (TSV) for a new volume")
		f.StringVar(&o.book, "volume-id", "", "volume ID to select from the machine table")
		f.BoolVar(&o.solo, "solo", false, "solo counter arm: keep the same resident and its conversation")
		f.BoolVar(&o.waitByTopic, "wait-by-topic", false, "allow residents in a new research volume to choose when to take another task after submitting")
		f.StringVar(&o.deadline, "deadline", "", "stop the counter volume at this local time, e.g. 2026-12-26T20:00")
		f.StringVar(&o.permit, "permit", "", "permit.json for a live counter volume; keep it outside the repository")
		if err := f.Parse(args); err != nil {
			return err
		}
		if o.present {
			return openPresent(ctx, f, o, output)
		}
		if f.NArg() != 0 || o.fake == o.real || (o.real && o.endpoint != "") || o.wakes < 0 || o.residents < 1 || o.residents > 100 || o.count < 1 || o.count > volumeLimit {
			return errors.New("Usage: oh host --fake --wake 100 (explicitly choose a mode)")
		}
		if o.fakeVersion != fakeModel && (!o.fake || o.fakeVersion != "fake-haiku-v2") {
			return errors.New("--fake-model accepts only fake-haiku or fake-haiku-v2")
		}
		if err := validateBudgetFlags(f); err != nil {
			return err
		}
		if o.machines != "" {
			if o.waitByTopic {
				return errors.New("--wait-by-topic is only for research volumes")
			}
			if o.real && o.permit == "" {
				return errNoPermit
			}
			set := false
			f.Visit(func(option *flag.Flag) { set = set || option.Name == "residents" })
			if !set {
				o.residents = 8
			}
			if !o.solo && o.residents < 2 {
				return errors.New("the group arm rotates residents and needs at least 2")
			}
		}
		return runHost(ctx, o, output)
	default:
		return errors.New("unknown house command")
	}
}

type host struct {
	options
	log    journal
	lib    library
	config volume
	source []sourceFile
	ledger *oh.Ledger
	view   oh.Snapshot
	meter  *seatbudget.Meter
	api    provider
	output io.Writer

	reserveNext int64 // A counter request's counted reservation; zero otherwise.
}

var errHostRunning = errors.New("a host is already running on this machine; no claim or request was sent")
var errVolumeMode = errors.New("offline and provider-backed volumes cannot be opened in each other’s modes")

// ReviewDecision is the existing Oh review input, also used for house answers.
type ReviewDecision struct {
	Task       string   `json:"task"`
	Submission oh.Ref   `json:"submission"`
	Commit     string   `json:"commit"`
	Tree       string   `json:"tree"`
	By         oh.Actor `json:"by"`
	DecidedBy  string   `json:"decidedBy"`
	Approved   bool     `json:"approved"`
	Reason     string   `json:"reason"`
}

func SubmitReview(ctx context.Context, dir string, decision ReviewDecision, output io.Writer) error {
	if err := requireResidentJournal(dir); err != nil {
		return err
	}
	return withHost(ctx, options{dir: dir, reviewOnly: true}, output, func(h *host) error {
		if h.config.Present {
			ctx = localGit(ctx)
			if err := h.recoverPresent(ctx); err != nil {
				return err
			}
		}
		row := h.rows()[decision.Task]
		sub := row.Submission
		if row.Status != oh.Pending || sub == nil || decision.Submission != row.Ticket ||
			decision.Commit != sub.Commit || decision.Tree != sub.Tree {
			return errors.New("the verdict does not match the submission currently pending review")
		}
		name := strings.TrimSpace(decision.By.Name)
		family := strings.TrimSpace(decision.By.Family)
		decider := strings.TrimSpace(decision.DecidedBy)
		if name == "" || family == "" || decider == "" || strings.EqualFold(name, sub.By.Name) ||
			strings.EqualFold(family, sub.By.Family) || strings.EqualFold(decider, sub.By.Name) {
			return errors.New("submit a verdict from a different resident and family")
		}
		t, _ := findTask(h.config.Tasks, row.Task)
		answer, err := h.submittedAnswer(ctx, t, *sub)
		if err != nil {
			return err
		}
		if err := h.restoreReviewPayment(row); err != nil {
			return err
		}
		if err := h.recordReview(ctx, row, t, answer, decision); err != nil {
			return err
		}
		fmt.Fprintf(output, "%s: %s\n", row.Task, h.rows()[row.Task].Status)
		if h.finished() {
			return h.seal()
		}
		return nil
	})
}

func runHost(ctx context.Context, o options, output io.Writer) (err error) {
	if o.wakes == 0 {
		if o.machines != "" || o.changeLimit != "" {
			return errors.New("resuming an unfinished research wake does not accept a counter table or a budget change")
		}
		if err := requireResidentJournal(o.dir); err != nil {
			return err
		}
	}
	if err := checkProviderVolume(ctx, o.dir); err != nil {
		return err
	}
	api, err := newProvider(o.fake, o.endpoint)
	if err != nil {
		return err
	}
	return withHost(ctx, o, output, func(h *host) error {
		if h.config.Counter != nil && o.wakes == 0 {
			return errors.New("resuming an unfinished research wake does not apply to counter volumes")
		}
		h.api = api
		if err := h.openBudget(); err != nil {
			return err
		}
		run := h.run
		if h.config.Counter != nil {
			run = h.runCounter
		}
		runErr := run(ctx)
		if reportErr := h.report(); reportErr != nil {
			return errors.Join(runErr, reportErr)
		}
		if errors.Is(runErr, seatbudget.ErrBudget) {
			return exitStatus{5, "incomplete: budget cap reached"}
		}
		if runErr != nil {
			return runErr
		}
		return h.exitResult()
	})
}

// The mode probe must not create a volume or repair a damaged journal before
// the provider has accepted its configuration. loadVolume checks mode again
// under the host lock before any request can use the constructed provider.
func checkProviderVolume(ctx context.Context, dir string) error {
	log, err := readJournal(dir, false)
	if len(log.rows) == 0 {
		return err // No journal, or a bad first row; never assume the latter is new.
	}
	head := log.rows[0] // A bad later row is for the ordinary locked loader to report.
	if head.Kind != "volume" {
		return errors.New("the resident ledger has no volume header")
	}
	lib, err := openLibrary(dir, false)
	if err != nil {
		return err
	}
	var cfg volume
	if err := lib.get(ctx, head.Ref, &cfg); err != nil {
		return err
	}
	if cfg.Present {
		return errVolumeMode
	}
	return nil
}

// ExitCode maps the house's final states to distinct command exit codes.
func ExitCode(err error) int {
	var status exitStatus
	if errors.As(err, &status) {
		return status.code
	}
	if err != nil {
		return 1
	}
	return 0
}

type exitStatus struct {
	code int
	text string
}

func (e exitStatus) Error() string { return e.text }

func (h *host) exitResult() error {
	if h.finished() {
		return nil
	}
	last, _ := h.log.last("wake", "")
	if h.config.Counter != nil {
		if _, canContinue := h.nextCounterWake(last.Wake + 1); canContinue && !h.outOfMoney() {
			return exitStatus{3, "incomplete; this volume can be resumed"}
		}
	} else {
		done, _ := h.log.last("wake-closed", "")
		if e, ok := h.log.last("budget-exhausted", ""); ok && e.Wake == last.Wake && done.Wake != last.Wake {
			return exitStatus{5, "incomplete: budget cap reached"}
		}
		if next := h.nextWake(last.Wake + 1); len(next.Picks) > 0 && next.Task == "" {
			return exitStatus{3, "incomplete; this volume can be resumed"}
		}
	}
	if slices.ContainsFunc(h.view.Rows(), func(row oh.Row) bool { return row.Status == oh.Pending && !h.stopped(row.Task) }) {
		return exitStatus{4, "submissions are still pending review"}
	}
	if h.waitsBlock() {
		return exitStatus{5, "incomplete: no resident can be invited (waiting, retired, or delivery unconfirmed)"}
	}
	return exitStatus{5, "volume closed, limit reached, or no assignable task remains"}
}

func withHost(ctx context.Context, o options, output io.Writer, act func(*host) error) (err error) {
	unlock, err := lockMachine()
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()
	return withVolume(ctx, o, output, act)
}

func withVolume(ctx context.Context, o options, output io.Writer, act func(*host) error) (err error) {
	o.dir, err = filepath.Abs(o.dir)
	if err != nil {
		return err
	}
	if err := checkVolumeLayout(o.dir); err != nil {
		return err
	}
	if err := os.MkdirAll(o.dir, 0700); err != nil {
		return err
	}
	lock, err := chronos.OpenPersistentLedger(filepath.Join(o.dir, hostLockFile))
	if errors.Is(err, chronos.ErrJournalLockTimeout) {
		return fmt.Errorf("could not acquire the volume lock within one second; no claim or request was sent: %w", err)
	}
	if errors.Is(err, chronos.ErrJournalOwned) {
		return errors.New("a host already owns this volume; no claim or request was sent")
	}
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Release()) }()
	if o.look != nil {
		// A wrong instance must not truncate a torn row, recover an old
		// send, or touch the formal acceptance ledger.
		if err := o.look.checkVolume(o.dir); err != nil {
			return err
		}
	}
	h := host{options: o, output: output}
	h.log, err = readJournal(o.dir, true)
	if err != nil {
		return err
	}
	h.log.testCut = o.testCut
	defer func() { err = errors.Join(err, h.log.file.Close()) }()
	h.lib, err = openLibrary(o.dir, !o.reviewOnly)
	if err != nil {
		return err
	}
	if err := h.loadVolume(ctx); err != nil {
		return err
	}
	dir := filepath.Join(o.dir, "acceptance")
	if err := timeline.RecoverInterrupted(dir); err != nil {
		return err
	}
	h.ledger = oh.NewLedger(dir, counterChecks(h.config.Counter))
	h.view, err = h.ledger.Open()
	if err != nil {
		return err
	}
	if err := h.addQuestions(); err != nil {
		return err
	}
	if err := h.syncView(); err != nil {
		return err
	}
	return act(&h)
}

func (h *host) loadVolume(ctx context.Context) error {
	if len(h.log.rows) != 0 {
		first := h.log.rows[0]
		if first.Kind != "volume" {
			return errors.New("the resident ledger has no volume header")
		}
		if err := h.lib.get(ctx, first.Ref, &h.config); err != nil {
			return err
		}
		if !h.reviewOnly && h.config.Present != h.present {
			return errVolumeMode
		}
		if h.present && h.config.PresentInstance == "" {
			return errors.New("this older offline volume has no instance ID and cannot resume in place; open a new offline volume")
		}
		if !h.reviewOnly && h.config.Fake != h.fake {
			return errors.New("cannot change the provider mode of an existing volume; open a new volume")
		}
		if h.waitByTopic && !h.config.WaitByTopic {
			return errors.New("cannot enable waiting by topic in an existing volume; open a new research volume")
		}
		if h.reviewOnly || h.config.Fake || h.config.Counter == nil {
			return h.lib.get(ctx, h.config.Source, &h.source)
		}
		limit, _, err := h.budgetLimit()
		if err != nil {
			return err
		}
		if h.changeLimit != "" {
			limit = h.changeLimit
		}
		use, err := h.admit(h.config.Counter, limit)
		if err != nil {
			return err
		}
		return errors.Join(h.lib.get(ctx, h.config.Source, &h.source), use())
	}
	if h.reviewOnly {
		return errors.New("cannot record a verdict without a volume header")
	}
	if h.presentExisting {
		return errors.New("offline volume header missing; open a volume with oh host --present first")
	}
	var limit string
	var err error
	if !h.present {
		limit, err = h.initialBudget()
		if err != nil {
			return err
		}
	}
	cfg := volume{Fake: h.fake, Residents: h.residents, Rules: handInRules, Tools: tools, InitialLimit: limit, WaitByTopic: h.waitByTopic, Present: h.present}
	roots := []string{"chronos"}
	if h.machines != "" {
		if cfg.WaitByTopic {
			return errors.New("--wait-by-topic is only for research volumes")
		}
		if h.questions != "" {
			return errors.New("specify either --machines or --questions, not both")
		}
		if cfg.Counter, err = readMachines(h.machines, h.book); err != nil {
			return err
		}
		cfg.Tasks, roots = counterTasks(cfg.Counter), []string{counterScope}
		cfg.Rules, cfg.Tools, cfg.Solo = counterManual, counterTools, h.solo
	} else if h.questions != "" {
		cfg.Tasks, roots, err = loadQuestions(h.questions)
		if err != nil {
			return err
		}
		if h.fake && h.endpoint == "" {
			return errors.New("the built-in fake service only supports example tasks; for custom questions, use a local fake endpoint or have an authorized operator enable live mode")
		}
	}
	use := func() error { return nil }
	if h.real && cfg.Counter != nil {
		if use, err = h.admit(cfg.Counter, limit); err != nil {
			return err
		}
	}
	cfg.Commit, cfg.Tree, h.source, err = pinSource(ctx, h.repo, h.revision, roots)
	if err != nil {
		return err
	}
	if handsIn(cfg.Tools) && sourceBytes(h.source) > pageAbove {
		cfg.Paged, cfg.Rules = true, pagedRules
	}
	if cfg.WaitByTopic {
		cfg.Tools, err = toolsWithWaiting()
		if err != nil {
			return err
		}
		cfg.Rules += waitRules
	}
	if len(cfg.Tasks) == 0 {
		cfg.Tasks, err = teachingTasks(h.source, h.count)
		if err != nil {
			return err
		}
	}
	if cfg.Present {
		var instance [16]byte
		if _, err := rand.Read(instance[:]); err != nil {
			return err
		}
		cfg.PresentInstance = hex.EncodeToString(instance[:])
		cfg.Rules += " In this offline volume, the actor is self-reported, not authenticated by a model response. Use oh present tool to inspect original sources and oh present submit to submit work. This volume sends no provider requests."
		answerDir, err := h.answerRepo(ctx)
		if err != nil {
			return err
		}
		if _, err := answerGit(ctx, answerDir, "", nil, "cat-file", "-e", cfg.Commit+"^{commit}"); err != nil {
			return err
		}
	}
	cfg.Source, err = h.lib.put(ctx, h.source)
	if err != nil {
		return err
	}
	ref, err := h.lib.put(ctx, cfg)
	if err != nil {
		return err
	}
	h.config = cfg
	if err := h.log.add(event{Kind: "volume", Ref: ref}); err != nil {
		return err
	}
	return use()
}

func (h *host) addQuestions() error {
	existing := h.rows()
	var newEntries []oh.Entry
	for _, t := range h.config.Tasks {
		if row, ok := existing[t.ID]; ok {
			if oh.Digest(row.Question) != oh.Digest(t.Question) {
				return fmt.Errorf("task %s has been revised; this volume still uses its original pinned question", t.ID)
			}
		} else {
			q := t.Question
			newEntries = append(newEntries, oh.Entry{Task: t.ID, Question: &q})
		}
	}
	return h.append(newEntries...)
}

func (h *host) append(entries ...oh.Entry) error {
	if len(entries) == 0 {
		return nil
	}
	next, err := h.ledger.Append(h.view, entries...)
	if err != nil {
		return err
	}
	for _, record := range next.Log[len(h.view.Log):] {
		if record.Rejection != "" {
			return fmt.Errorf("acceptance ledger line %d rejected %s: %s", record.Step, record.Entry.Task, record.Rejection)
		}
	}
	h.view = next
	h.log.checkpoint("acceptance-ledger")
	return h.syncView()
}

func (h *host) rows() map[string]oh.Row {
	rows := make(map[string]oh.Row)
	for _, r := range h.view.Rows() {
		rows[r.Task] = r
	}
	return rows
}

func ledgerStep(step int) string { return "ledger:" + strconv.Itoa(step) }

func (h *host) syncView() error {
	seen := make(map[string]bool)
	staged := make(map[string]event)
	for _, row := range h.log.rows {
		if h.config.WaitByTopic && row.Kind == "submit-intent" {
			staged[row.Request] = row
		}
		if row.Entry != "" {
			seen[row.Kind+"/"+row.Task+"/"+string(row.Entry)+"/"+row.Request] = true
		}
	}
	for _, record := range h.view.Log {
		e := record.Entry
		root := event{Task: e.Task, Entry: record.Ref, Request: ledgerStep(record.Step), Reason: record.Rejection}
		add := func(row event) error {
			key := row.Kind + "/" + row.Task + "/" + string(row.Entry) + "/" + row.Request
			if seen[key] {
				return nil
			}
			seen[key] = true
			return h.log.add(row)
		}
		switch {
		case e.Release != nil:
			root.Kind, root.Who = "release", e.Release.DecidedBy
		case e.Claim != nil:
			root.Kind, root.Who, root.Family = "claim", e.Claim.By.Name, e.Claim.By.Family
		case e.Question != nil:
			root.Kind = "question"
		case e.Submission != nil:
			root.Kind, root.Who, root.Family = "submit", e.Submission.By.Name, e.Submission.By.Family
			root.Ref = bridge.Digest("sha256:" + string(e.Submission.CheckInput))
			if sent, ok := staged[root.Request]; ok && record.Rejection == "" &&
				sent.Task == root.Task && sent.Who == root.Who && sent.Entry == root.Entry && sent.Ref == root.Ref {
				root.Wake, root.NextWait = sent.Wake, sent.NextWait
			}
			for _, dep := range record.Uses {
				use := root
				use.Kind, use.Reason = "use-prerequisite", dep.Task
				use.Entry = dep.Submission
				use.Wake, use.NextWait = 0, nil
				for _, previous := range h.view.Log[:record.Step-1] {
					if previous.Rejection == "" && previous.Entry.Task == dep.Task && previous.Entry.Submission != nil && previous.Entry.Submission.Tree == dep.Tree {
						use.Ref = bridge.Digest("sha256:" + string(previous.Entry.Submission.CheckInput))
					}
				}
				if err := add(use); err != nil {
					return err
				}
			}
		case e.Verification != nil:
			root.Kind, root.Who, root.Family = "review", e.Verification.By.Name, e.Verification.By.Family
			if root.Reason == "" {
				root.Reason = e.Verification.Reason
			}
			if h.config.WaitByTopic && record.Rejection == "" {
				root.Verdict = waitFailed
				if row, ok := h.view.RowAt(record.Step, e.Task); ok && row.Status == oh.Passed {
					root.Verdict = waitPassed
				}
			}
			if e.Verification.After != nil {
				root.Ref = bridge.Digest("sha256:" + string(e.Verification.After.Predicate.Output))
			}
		case e.Waste != nil:
			root.Kind, root.Who, root.Family = "return", e.Waste.By.Name, e.Waste.By.Family
			if root.Reason == "" {
				root.Reason = e.Waste.Reason
			}
		}
		if err := add(root); err != nil {
			return err
		}
	}
	return nil
}

func (h *host) report() error {
	paid, err := h.meter.Totals()
	if err != nil {
		return err
	}
	if h.config.Counter != nil {
		return h.counterReport(paid)
	}
	passed, pending := 0, 0
	for _, row := range h.view.Rows() {
		if row.Status == oh.Passed {
			passed++
		}
		if row.Status == oh.Pending {
			pending++
		}
	}
	local := map[string]int{}
	houses := map[string]bool{}
	for _, e := range h.log.rows {
		local[e.Kind]++
		if e.Kind == "packet-claim" {
			houses[e.Who] = true
		}
	}
	money := "actual spend"
	if h.fake {
		money = "simulated spend"
	}
	fmt.Fprintf(h.output, "Residents: %d; passed: %d/%d; pending review: %d; claims: %d, dependencies used: %d, submissions: %d, reviews: %d, returns: %d; settled: %d, unknown: %d; %s %s, held: %s",
		len(houses), passed, len(h.config.Tasks), pending, local["packet-claim"], local["use-prerequisite"], local["submit"], local["review"], local["return"], paid.Settled, paid.Unknown,
		money, dollars(paid.SettledNanoUSD), dollars(paid.HeldNanoUSD))
	if paid.Rejected > 0 {
		fmt.Fprintf(h.output, "; declined: %d", paid.Rejected)
	}
	fmt.Fprintln(h.output)
	h.reportWaiting()
	return nil
}

func dollars(n int64) string { return fmt.Sprintf("$%d.%09d", n/1_000_000_000, n%1_000_000_000) }
