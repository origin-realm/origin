package atlasbridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	world "github.com/origin-realm/origin/cmd/origin-replay/internal/atlas"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

var (
	ErrSourceConflict = errors.New("atlas: conflicting or out-of-order worker evidence")
	ErrNoSeat         = errors.New("atlas: no free declared worker seat for this provider")
	ErrWindowCapacity = errors.New("atlas: not enough moments left in this window; action deferred")
	ErrNoDenial       = errors.New("atlas: no refused return to check")
	ErrNoOpenStart    = errors.New("atlas: no matching open start to mark lost")
	ErrCheckConflict  = errors.New("atlas: invalid or conflicting check request identity")
	checkID           = regexp.MustCompile(`^[0-9a-f]{32}$`)
)

// Live owns the only managed writer and the projection of its acknowledged
// native prefix. The outbox is an input, never an independent source of cards.
type Live struct {
	mu        sync.Mutex
	config    kernel.ManagedRunConfig
	windowEnd spec.WorldMoment
	native    *kernel.ManagedRun
	view      *projection
	failed    error
}

func Config(dir string, run spec.RunID) (kernel.ManagedRunConfig, error) {
	realm, err := world.Summon()
	if err != nil {
		return kernel.ManagedRunConfig{}, err
	}
	return kernel.ManagedRunConfig{
		Realm: realm, Run: run, Resident: world.Bridge, Bindings: world.RuntimeBindings(realm),
		JournalPath: filepath.Join(dir, "chronos.jsonl"), MomentPath: filepath.Join(dir, "moments.jsonl"),
	}, nil
}

func Open(config kernel.ManagedRunConfig) (*Live, error) {
	_, journalErr := os.Stat(config.JournalPath)
	_, controlErr := os.Stat(config.MomentPath)
	var native *kernel.ManagedRun
	var err error
	if errors.Is(journalErr, os.ErrNotExist) && errors.Is(controlErr, os.ErrNotExist) {
		native, err = kernel.CreateManagedRun(config)
	} else {
		native, err = kernel.OpenManagedRun(config)
	}
	if err != nil {
		return nil, err
	}
	live := &Live{
		config: config, windowEnd: config.Realm.Realm().Time.Clock.End,
		native: native, view: newProjection(config.Run, config.Realm.ContentHash()),
	}
	if err := live.recover(); err != nil {
		return nil, errors.Join(err, native.Close())
	}
	return live, nil
}

func (l *Live) recover() error {
	state := l.native.State()
	if state.Open != nil {
		if !state.Started {
			if _, err := l.native.Drive(state.Open.ID); err != nil {
				return err
			}
		}
		// Only ACK a complete durable attempt. Never re-drive a started one.
		if _, err := l.native.Settle(state.Open.ID); err != nil {
			return err
		}
	}
	if err := l.refresh(); err != nil {
		return err
	}
	// Settlement itself may have closed the window. Preserve an older
	// writer's final receipt or check request without inventing its reply.
	if l.native.State().Sealed {
		return nil
	}
	if n := len(l.view.rows); n != 0 {
		last := l.view.rows[n-1]
		if last.Verdict != "granted" {
			return nil
		}
		switch last.Action {
		case world.ReceiptRecorded:
			return l.ingest(*last.input.Worker)
		case world.CheckRequested:
			return l.recordCheck(last)
		}
	}
	return nil
}

func (l *Live) refresh() error {
	return l.view.read(l.native.ReadAcknowledgedHistoryPage, l.native.AcknowledgedPrefixAnchor)
}

func (l *Live) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.native.Close()
}

// Frame returns the folded cards and visible decisions at a single cut. An
// unknown cursor asks for a replacement snapshot, never a silent jump ahead.
func (l *Live) Frame(after string) (Frame, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed != nil {
		return Frame{}, l.failed
	}
	return l.view.frame(after), nil
}

func (l *Live) Cursor() (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.view.cursor(l.view.head), l.failed
}

func (l *Live) Past(position spec.LedgerPosition) (Frame, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed != nil {
		return Frame{}, l.failed
	}
	anchor, err := l.native.AcknowledgedPrefixAnchor(position)
	if err != nil {
		return Frame{}, err
	}
	return l.view.past(position, anchor), nil
}

func sourcePrayer(e world.WorkerEvent, action string) spec.PrayerID {
	return spec.PrayerID(fmt.Sprintf("atlas:%s:%s:%d:%s", e.Source.Producer, e.Source.Epoch, e.Source.Seq, action))
}

func (l *Live) Ingest(event world.WorkerEvent) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed != nil {
		return l.failed
	}
	if err := event.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrSourceConflict, err)
	}
	return l.ingest(event)
}

func (l *Live) ingest(event world.WorkerEvent) error {
	action := world.ProcessStarted
	if event.Kind == world.WorkFinished {
		action = world.ReceiptRecorded
	}
	id := sourcePrayer(event, action)
	digest, err := spec.CanonicalDigest(event)
	if err != nil {
		return err
	}
	first, exists := l.view.byPrayer[id]
	if exists && first.SourceHash != digest {
		if action == world.ProcessStarted && first.Verdict == "granted" {
			return l.recordDuplicateStart(event, first, digest)
		}
		return ErrSourceConflict
	}
	if !exists {
		card, known := l.view.cards[event.Attempt]
		var parents []spec.EventID
		var seat spec.SelfID
		if known {
			prior := l.view.byID[card.Last].input.Worker
			if event.Kind != world.WorkFinished || card.State != "awaiting_receipt" ||
				prior == nil || !prior.SameAttempt(event) {
				return ErrSourceConflict
			}
			seat, parents = card.Seat, []spec.EventID{card.Started}
		} else {
			seat = l.freeSeat(event)
			if seat == "" {
				return ErrNoSeat
			}
		}
		if root := l.view.commissions[event.Job].origin; root != "" {
			parents = append(parents, root)
		}
		first, err = l.apply(id, world.Input{Action: action, Worker: &event, Seat: seat, TrackStart: action == world.ProcessStarted}, parents...)
		if err != nil {
			return err
		}
	}
	if action != world.ReceiptRecorded || first.Verdict != "granted" || event.Receipt.ReportHash == "" {
		return nil
	}
	// A real persisted output is eligible to propose a return even when the
	// process failed. The native law, not the bridge, decides whether to admit it.
	returnID := sourcePrayer(event, world.WorkReturned)
	if _, exists := l.view.byPrayer[returnID]; exists {
		return nil
	}
	_, err = l.apply(returnID, world.Input{Action: world.WorkReturned, Worker: &event, Seat: first.input.Seat}, first.ID)
	return err
}

func (l *Live) recordDuplicateStart(event world.WorkerEvent, first record, digest spec.Hash) error {
	// Exact outbox replays are deduplicated; different evidence for a consumed
	// permit produces one native refusal per distinct assertion.
	id := spec.PrayerID(fmt.Sprintf("atlas:duplicate-start:%s:%s", event.Attempt, digest))
	if _, exists := l.view.byPrayer[id]; exists {
		return nil
	}
	seat := first.input.Seat
	if !world.IsWorkerSeat(event.Provider, seat) {
		seat = world.WorkerSeats(event.Provider)[0]
	}
	_, err := l.apply(id, world.Input{
		Action: world.ProcessStarted, Worker: &event, Seat: seat, TrackStart: true, Start: first.ID,
	}, first.ID)
	return err
}

func (l *Live) freeSeat(event world.WorkerEvent) spec.SelfID {
	if preferred := l.view.jobSeats[event.Job]; world.IsWorkerSeat(event.Provider, preferred) && l.view.open[preferred] == "" {
		return preferred
	}
	for _, seat := range world.WorkerSeats(event.Provider) {
		if l.view.open[seat] == "" {
			return seat
		}
	}
	return ""
}

func (l *Live) RequestCheck(requestID, attempt string, denial spec.EventID, at time.Time) (Card, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed != nil {
		return Card{}, l.failed
	}
	card, found := l.view.cards[attempt]
	if !found || card.State != "refused" || card.Return != denial || denial == "" {
		return Card{}, ErrNoDenial
	}
	if !checkID.MatchString(requestID) {
		return Card{}, ErrCheckConflict
	}
	id := spec.PrayerID("atlas:check-request:" + requestID)
	request, exists := l.view.byPrayer[id]
	if exists {
		if request.Attempt != attempt || request.Denial != denial || request.Verdict != "granted" {
			return Card{}, ErrCheckConflict
		}
		if reply, found := l.view.byPrayer[checkReplyID(request)]; found && reply.Verdict == "granted" {
			// A retried check returns its own receipt even if someone
			// submitted a newer check of the same denial in the meantime.
			card.Request, card.Check, card.Last = request.ID, reply.ID, reply.ID
			return card, nil
		}
	} else {
		input := world.Input{Action: world.CheckRequested, Attempt: attempt, Denial: denial, At: at.UTC().Format(time.RFC3339Nano)}
		var err error
		request, err = l.apply(id, input, denial)
		if err != nil {
			return Card{}, err
		}
	}
	if err := l.recordCheck(request); err != nil {
		return Card{}, err
	}
	return l.view.cards[attempt], nil
}

// MarkLost closes a seat, not a process. It makes no assertion about an exit,
// does not invalidate the consumed permit, and never restarts the worker.
func (l *Live) MarkLost(attempt string, start spec.EventID, at time.Time) (Card, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.failed != nil {
		return Card{}, l.failed
	}
	card, found := l.view.cards[attempt]
	if !found || start == "" || card.Started != start {
		return Card{}, ErrNoOpenStart
	}
	if card.State == "abandoned" {
		return card, nil
	}
	if card.State != "awaiting_receipt" {
		return Card{}, ErrNoOpenStart
	}
	input := world.Input{
		Action: world.WorkAbandoned, Worker: l.view.byID[start].input.Worker, Seat: card.Seat,
		Start: start, At: at.UTC().Format(time.RFC3339Nano),
	}
	result, err := l.apply(spec.PrayerID("atlas:mark-lost:"+attempt), input, start)
	if err == nil && result.Verdict != "granted" {
		err = ErrNoOpenStart
	}
	return l.view.cards[attempt], err
}

func checkReplyID(request record) spec.PrayerID {
	return spec.PrayerID("atlas:check-result:" + strings.TrimPrefix(string(request.prayer), "atlas:check-request:"))
}

func (l *Live) recordCheck(request record) error {
	if request.Verdict != "granted" {
		return errors.New("atlas: native evidence check request was refused")
	}
	input := request.input
	input.Action = world.CheckRecorded
	// The local receipt checker closes the request against the verified
	// refusal already in this cut. It never re-runs the job or a model.
	denial, ok := l.view.byID[input.Denial]
	if !ok || denial.Action != world.WorkReturned || denial.Verdict != "denied" || denial.Attempt != input.Attempt {
		return errors.New("atlas: refusal evidence is absent from the native cut")
	}
	reply, err := l.apply(checkReplyID(request), input, request.ID, denial.ID)
	if err == nil && reply.Verdict != "granted" {
		return errors.New("atlas: native receipt checker reply was refused")
	}
	return err
}

func (l *Live) apply(id spec.PrayerID, input world.Input, parents ...spec.EventID) (record, error) {
	moment, err := l.native.NextMoment()
	if err == kernel.ErrRunSealed {
		// Only a refusal before writing is safe to serve through.
		return record{}, fmt.Errorf("%w: %w", ErrWindowCapacity, err)
	}
	if err != nil {
		l.failed = err
		return record{}, err
	}
	// Live holds the writer lock across both decisions. A new pair needs
	// one moment after this one; retries of just the second step do not.
	paired := input.Action == world.CheckRequested ||
		(input.Action == world.ReceiptRecorded && input.Worker.Receipt.ReportHash != "")
	if paired && moment >= l.windowEnd {
		return record{}, ErrWindowCapacity
	}
	result, err := l.applyNative(moment, id, input, parents)
	if err != nil {
		// Serve no cut that could include an ambiguous write. An operator can
		// reopen and let ManagedRun inspect the durable evidence.
		l.failed = err
	}
	return result, err
}

func (l *Live) applyNative(moment spec.WorldMoment, id spec.PrayerID, input world.Input, parents []spec.EventID) (record, error) {
	prayer, err := world.Prayer(l.config.Realm, l.config.Run, moment, id, input, parents...)
	if err != nil {
		return record{}, err
	}
	frozen, err := l.native.FreezeChecked(moment, []spec.Prayer{prayer}, func(refused []kernel.MomentRefusal) error {
		if len(refused) != 0 {
			return fmt.Errorf("atlas: native preflight refused %s: %s", id, refused[0].Reason)
		}
		return nil
	})
	if err != nil {
		return record{}, err
	}
	if _, err := l.native.Drive(frozen.ID); err != nil {
		return record{}, err
	}
	if _, err := l.native.Settle(frozen.ID); err != nil {
		return record{}, err
	}
	if err := l.refresh(); err != nil {
		return record{}, err
	}
	result, found := l.view.byPrayer[id]
	if !found {
		return record{}, errors.New("atlas: acknowledged moment lacks its decision")
	}
	return result, nil
}

// Tail remembers a process-local input byte offset. Reopening at zero is safe:
// committed source keys and canonical digests are rebuilt from native history.
type Tail struct {
	Path    string
	offset  int64
	file    os.FileInfo
	waiting atomic.Int64
}

// Waiting counts outbox records deferred for a seat or window space, not an
// authoritative CHRONOS position or part of a historical view.
func (t *Tail) Waiting() int64 { return t.waiting.Load() }

// Poll consumes only newline-terminated records, leaving a torn tail at the
// previous offset. A malformed closed line is isolated by its line position.
func (t *Tail) Poll(live *Live, rejected func(offset int64, err error)) error {
	return t.read(live, rejected, false)
}

// Drain retries deferred records within one snapshot of the outbox extent.
// Unlike a sequence of live polls, it never follows appends or a new file.
func (t *Tail) Drain(live *Live, rejected func(offset int64, err error)) error {
	return t.read(live, rejected, true)
}

func (t *Tail) read(live *Live, rejected func(int64, error), drain bool) error {
	file, err := os.Open(t.Path)
	if errors.Is(err, os.ErrNotExist) {
		t.waiting.Store(0)
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	if t.file == nil || !os.SameFile(t.file, info) || info.Size() < t.offset {
		t.offset = 0
	}
	t.file = info
	end := info.Size()
	if !drain {
		return t.scan(file, end, live, rejected)
	}
	// Retrying from a held offset can cross the same malformed line again.
	reported := make(map[int64]bool)
	rejectOnce := func(offset int64, err error) {
		if !reported[offset] {
			reported[offset] = true
			rejected(offset, err)
		}
	}
	// Reading bytes (including duplicate events) isn't progress. Only a
	// changed native cut can have released a seat for an earlier record.
	before, err := live.Cursor()
	if err != nil {
		return err
	}
	for {
		if err := t.scan(file, end, live, rejectOnce); err != nil || t.Waiting() == 0 {
			return err
		}
		after, err := live.Cursor()
		if err != nil || after == before {
			return err
		}
		before = after
	}
}

func (t *Tail) scan(file *os.File, end int64, live *Live, rejected func(int64, error)) error {
	// Later receipts may free seats or need just one moment. Retry from
	// the earliest held offset on the next pass, including its own receipt.
	var waiting int64
	var firstWaiting int64
	blocked := make(map[string]bool)
	deferredJobs := make(map[string]bool)
	hold := func() {
		if waiting == 0 {
			firstWaiting = t.offset
		}
		waiting++
	}
	defer func() {
		if waiting > 0 {
			t.offset = firstWaiting
		}
		t.waiting.Store(waiting)
	}()
	input := io.NewSectionReader(file, t.offset, end-t.offset)
	reader := NewOutboxReader(input)
	for {
		line, length, err := reader.ReadLine()
		if errors.Is(err, ErrOversizedOutboxLine) {
			rejected(t.offset, err)
			t.offset += length
			continue
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var header struct{ Schema string }
		if err = json.Unmarshal(line, &header); err == nil && header.Schema == world.DeskSchema {
			var event world.DeskEvent
			event, err = world.DecodeDeskEvent(line)
			if err == nil {
				// Do not decide a draft before its queued receipt or let a
				// later choice (including a successor) jump that draft.
				deferred := deferredJobs[event.Job] || slices.ContainsFunc(event.Attempts, func(id string) bool { return blocked[id] })
				if !deferred {
					err = live.IngestDesk(event)
				}
				if deferred || errors.Is(err, ErrWindowCapacity) {
					err = nil
					deferredJobs[event.Job] = true
					if event.Next != "" {
						deferredJobs[event.Next] = true
					}
					hold()
				} else if err != nil && !errors.Is(err, ErrSourceConflict) {
					return err
				}
			}
		} else if err == nil {
			var event world.WorkerEvent
			event, err = world.DecodeWorkerEvent(line)
			if err == nil {
				switch {
				case blocked[event.Attempt]:
					hold()
				case deferredJobs[event.Job] && event.Kind == world.ProcessStarted:
					// Later pieces cannot get ahead of a deferred piece. Receipts
					// for already admitted attempts can still free seats.
					blocked[event.Attempt] = true
					hold()
				default:
					err = live.Ingest(event)
					if errors.Is(err, ErrNoSeat) || errors.Is(err, ErrWindowCapacity) {
						blocked[event.Attempt], err = true, nil
						if event.Delivery {
							deferredJobs[event.Job] = true
						}
						hold()
					} else if err != nil && !errors.Is(err, ErrSourceConflict) {
						return err
					}
				}
			}
		}
		if err != nil {
			rejected(t.offset, err)
		}
		t.offset += length
	}
}
