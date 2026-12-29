package bellquay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

var shiftRun = regexp.MustCompile("^keeper-[a-f0-9]{32}$")

type shiftReady struct {
	rt     *kernel.Runtime
	seat   keeperSeat
	notice Notice
}

// VerifyKeeper requires the latest external pin. After explicit cover the
// personal decision is still independently bound to its five-deed prefix.
func VerifyKeeper(ctx context.Context, dir string, pin spec.Hash) (KeeperReport, error) {
	if ctx == nil || pin == "" {
		return KeeperReport{}, errors.New("bellquay: missing keeper context or receipt pin")
	}
	root, err := shiftRoot(dir, false)
	if err != nil {
		return KeeperReport{}, err
	}
	files, err := captureShift(ctx, root)
	if err != nil {
		return KeeperReport{}, err
	}
	report, err := reviewShift(ctx, files, pin)
	if err != nil {
		return KeeperReport{}, err
	}
	if err := unchangedShift(ctx, root, files); err != nil {
		return KeeperReport{}, err
	}
	return report, nil
}

// A replay-only runtime cannot form a fresh resident request (NextMoment
// is intentionally unavailable). Resume a private, bounded prefix, never
// the original save. The detached state is used only for input verification.
func replayShiftOpening(w *kernel.HostedRealm, run spec.RunID, raw []byte, count int) (_ *kernel.Runtime, err error) {
	// Resume adopts the decoded source. Check the independently rebuilt
	// history first, while no question has been reserved or disclosed.
	if _, err := replayKeeperJournal(w, run, raw); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp("", "bell-quay-opening-*.jsonl")
	if err != nil {
		return nil, err
	}
	path := f.Name()
	defer func() { err = errors.Join(err, os.Remove(path)) }()
	if err := errors.Join(writeShiftBytes(f, raw), f.Close()); err != nil {
		return nil, err
	}
	stone, err := chronos.RecallIntactAionJournalWithLimit(path, w.Realm(), int64(len(raw)))
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, stone.Release()) }()
	if stone.DeedCount() != count || stone.Count() != 0 {
		return nil, errShiftChanged
	}
	return w.ResumeRuntime(run, Mira, stone)
}

func reviewOpening(ctx context.Context, w *kernel.HostedRealm, s shiftOpening, raw []byte) (shiftReady, error) {
	if err := ctx.Err(); err != nil {
		return shiftReady{}, err
	}
	if s.Version != shiftVersion || !shiftRun.MatchString(string(s.Run)) || !namedKeeper(s.Keeper) ||
		s.Scripture != w.Realm().ContentHash() || len(raw) == 0 || raw[len(raw)-1] != '\n' ||
		bytes.Count(raw, []byte{'\n'}) != 5 || spec.DigestOf(raw) != s.Cut.Journal {
		return shiftReady{}, errors.New("bellquay: not the sealed keeper opening")
	}
	rt, err := replayShiftOpening(w, s.Run, raw, 5)
	if err != nil {
		return shiftReady{}, err
	}
	notice, err := ProjectNotice(w, rt)
	if err != nil {
		return shiftReady{}, err
	}
	if notice.Head != s.Cut.Head || notice.Next == nil || *notice.Next != 2 || len(notice.Actions) != 2 ||
		notice.Duties[0].Holder == nil || notice.Duties[0].Status != "open" || notice.Duties[0].Due != 2 ||
		notice.Duties[1].Status != "free" || notice.Actions[0].Result != "granted" || notice.Actions[1].Result != "granted" {
		return shiftReady{}, errors.New("bellquay: expected a fresh deadline after a claim and a rest")
	}
	claimant := *notice.Duties[0].Holder
	claim, err := shiftPrayer(w, s.Run, claimant, "seed-claim", "undertake-low-bell", 0)
	if err != nil {
		return shiftReady{}, err
	}
	rest, err := shiftPrayer(w, s.Run, s.Keeper, "seed-rest", "rest", 1)
	if err != nil {
		return shiftReady{}, err
	}
	history := rt.History()
	if len(history) != 5 || !matchesShiftAction(history[1:3], claim) || !matchesShiftAction(history[3:5], rest) {
		return shiftReady{}, errors.New("bellquay: opening did not deliver the prescribed turns")
	}
	seat, err := prepareKeeperSeat(w, rt, s.Keeper)
	if err != nil {
		return shiftReady{}, err
	}
	// Independent cross-check after projection. Never construct the signal
	// from this operator-only register.
	if seat.Frame.Mine != (claimant == s.Keeper) || seat.Record.Percept.DeliveryEventID != notice.Actions[1].Event {
		return shiftReady{}, errors.New("bellquay: personal delivery disagrees with the world")
	}
	return shiftReady{rt, seat, notice}, ctx.Err()
}

func matchesShiftAction(pair []chronos.AionDecree, want spec.Prayer) bool {
	if len(pair) != 2 {
		return false
	}
	asked, answered := pair[0].Event, pair[1]
	if asked.Type != "prayer.resident-will" || asked.WorldTime != want.RequestedAt || asked.RunID != want.RunID ||
		answered.Cause != asked.EventID || answered.Event.WorldTime != want.RequestedAt ||
		(answered.Event.Type != "granted" && answered.Event.Type != "denied") {
		return false
	}
	var body struct {
		Prayer spec.Prayer `json:"prayer"`
	}
	if json.Unmarshal(asked.Payload, &body) != nil {
		return false
	}
	got, a := spec.CanonicalDigest(body.Prayer)
	expected, b := spec.CanonicalDigest(want)
	return a == nil && b == nil && got == expected
}

func reviewShift(ctx context.Context, files shiftFiles, pin spec.Hash) (KeeperReport, error) {
	if err := ctx.Err(); err != nil {
		return KeeperReport{}, err
	}
	world, err := keeperWorld()
	if err != nil {
		return KeeperReport{}, err
	}
	var start shiftOpening
	var question shiftQuestion
	var reply shiftAnswer
	var decision shiftResult
	for name, dst := range map[string]any{shiftStart: &start, shiftAsk: &question, shiftReply: &reply, shiftDecision: &decision} {
		if err := shiftDecode(files[name].data, dst); err != nil {
			return KeeperReport{}, fmt.Errorf("bellquay: invalid %s: %w", name, err)
		}
	}
	if question.Start != files.pin(shiftStart) || reply.Question != files.pin(shiftAsk) || decision.Reply != files.pin(shiftReply) {
		return KeeperReport{}, errShiftChanged
	}
	latest := decision.Cut
	who := ""
	decisionPin := files.pin(shiftDecision)
	_, covered := files[shiftEnd]
	switch {
	case covered:
		var follow shiftFollow
		var end shiftCovered
		if pin != files.pin(shiftEnd) || len(files) != 7 || reply.Answer != "pass" ||
			shiftDecode(files[shiftCover].data, &follow) != nil || shiftDecode(files[shiftEnd].data, &end) != nil ||
			!namedKeeper(follow.Keeper) || end.Follow != files.pin(shiftCover) || follow.Decision != decisionPin {
			return KeeperReport{}, errShiftChanged
		}
		latest, who = end.Cut, follow.Keeper
	case reply.Answer == "pass":
		if pin != decisionPin || len(files) != 5 {
			return KeeperReport{}, errShiftChanged
		}
	case reply.Answer == "fulfil":
		if pin != decisionPin || len(files) != 6 || files[shiftTrace].info == nil || decision.Trace != files.pin(shiftTrace) {
			return KeeperReport{}, errShiftChanged
		}
	default:
		return KeeperReport{}, errors.New("bellquay: unrecognized answer")
	}
	if reply.Answer == "pass" && (decision.Trace != "" || decision.Cut != start.Cut) {
		return KeeperReport{}, errors.New("bellquay: a pass cannot spend a turn")
	}
	raw := files[shiftWorld].data
	if latest.Journal != spec.DigestOf(raw) {
		return KeeperReport{}, errShiftChanged
	}
	lines := bytes.SplitAfterN(raw, []byte{'\n'}, 6)
	if len(lines) != 6 {
		return KeeperReport{}, errShiftChanged
	}
	opening := raw[:len(raw)-len(lines[5])]
	ready, err := reviewOpening(ctx, world, start, opening)
	if err != nil {
		return KeeperReport{}, err
	}
	if !sameShiftJSON(question, firstSlot.question(files, ready.seat)) {
		return KeeperReport{}, errors.New("bellquay: question differs from the actual personal delivery")
	}
	report := KeeperReport{Version: KeeperReportVersion, Run: start.Run, Scripture: start.Scripture, StartPin: question.Start,
		DecisionPin: decisionPin, Pin: pin, Frame: ready.seat.Frame, Delivery: ready.seat.Record.Percept.DeliveryEventID,
		ObservedAt: ready.seat.Record.Percept.WorldTime, Answer: reply.Answer, Before: start.Cut.Head, Decision: decision.Cut.Head,
		After: latest.Head, Operator: who, Notice: ready.notice}
	if !covered && reply.Answer == "pass" {
		if len(lines[5]) != 0 {
			return KeeperReport{}, errShiftChanged
		}
		if err := ctx.Err(); err != nil {
			return KeeperReport{}, err
		}
		return report, nil
	}
	var proposal spec.Prayer
	if covered {
		proposal, err = shiftPrayer(world, start.Run, who, "cover-low", "fulfil-low-bell", 2)
	} else {
		proposal, err = checkShiftTrace(ready, files[shiftTrace].data)
	}
	if err != nil {
		return KeeperReport{}, err
	}
	report.Notice, err = reviewShiftEffect(world, start.Run, raw, latest.Head, proposal, 5)
	if err != nil {
		return KeeperReport{}, err
	}
	if err := ctx.Err(); err != nil {
		return KeeperReport{}, err
	}
	return report, nil
}

func sameShiftJSON(a, b any) bool {
	x, err1 := json.Marshal(a)
	y, err2 := json.Marshal(b)
	return err1 == nil && err2 == nil && bytes.Equal(x, y)
}

// Restore validates the actual proposal against its frozen legal input.
// No provider, submission channel or live world is involved in verification.
func checkShiftTrace(ready shiftReady, raw []byte) (spec.Prayer, error) {
	lines := bytes.SplitN(raw, []byte{'\n'}, 5)
	if len(lines) != 5 || len(lines[4]) != 0 {
		return spec.Prayer{}, errShiftChanged
	}
	var final resident.Record
	if err := shiftDecode(lines[3], &final); err != nil {
		return spec.Prayer{}, err
	}
	if _, err := resident.Restore(ready.rt, final, func(uint64, resident.Record) error { return errShiftChanged }); err != nil {
		return spec.Prayer{}, err
	}
	if final.Proposal == nil {
		return spec.Prayer{}, errShiftChanged
	}
	expected := ready.seat.Record
	for i, phase := range []resident.Phase{resident.PhaseProviderStarted, resident.PhaseProposed, resident.PhaseSubmissionStarted, resident.PhaseSubmitted} {
		expected.Revision++
		expected.Phase = phase
		if i == 1 {
			expected.Answer = "fulfil"
			expected.Proposal = final.Proposal
		}
		if i == 3 {
			expected.Receipt = &kernel.SubmissionAnswer{Serial: 1, State: "pending", PrayerID: expected.Request.PrayerID}
		}
		data, err := json.Marshal(expected)
		if err != nil || !bytes.Equal(data, lines[i]) {
			return spec.Prayer{}, errors.New("bellquay: conflicting keeper submission trace")
		}
	}
	var proposal spec.Prayer
	if err := json.Unmarshal(final.Proposal.Prayer, &proposal); err != nil {
		return spec.Prayer{}, err
	}
	return proposal, nil
}

// Proof carriers must be unambiguous to independent readers. A successful
// semantic replay alone can hide a second, case-folded field or an ignored
// legacy envelope member. Compare against the fresh runtime's own output.
func replayKeeperJournal(w *kernel.HostedRealm, run spec.RunID, raw []byte) (*kernel.Runtime, error) {
	ledger, err := chronos.InspectAnchoredJournalBytes(raw)
	if err != nil {
		return nil, err
	}
	rt, err := w.NewRuntime(run, Mira)
	if err != nil {
		return nil, err
	}
	proof, err := ledger.Verify(rt, w.Realm().GenesisCheckpoint())
	if err != nil {
		return nil, err
	}
	if !proof.Verified() {
		return nil, errors.New("bellquay: keeper journal did not replay")
	}
	if err := chronos.CheckAionJournalEncoding(raw, rt.History()); err != nil {
		return nil, err
	}
	return rt, nil
}

func reviewShiftEffect(w *kernel.HostedRealm, run spec.RunID, raw []byte, head VisitHead, proposal spec.Prayer, opening int) (Notice, error) {
	if bytes.Count(raw, []byte{'\n'}) != opening+2 {
		return Notice{}, errors.New("bellquay: expected a single native request and decision")
	}
	rt, err := replayKeeperJournal(w, run, raw)
	if err != nil {
		return Notice{}, err
	}
	history := rt.History()
	if len(history) != opening+2 || !matchesShiftAction(history[opening:], proposal) {
		return Notice{}, errors.New("bellquay: wrong completed keeper prayer")
	}
	notice, err := ProjectNotice(w, rt)
	if err != nil {
		return Notice{}, err
	}
	if notice.Head != head || len(notice.Actions) != (opening+1)/2 {
		return Notice{}, errors.New("bellquay: mismatched terminal cut")
	}
	last := notice.Actions[len(notice.Actions)-1]
	if last.Moment != 2 || last.Event != history[opening+1].Event.EventID ||
		last.Cause != history[opening].Event.EventID || last.Verb != "fulfil-low-bell" {
		return Notice{}, errors.New("bellquay: mismatched terminal duty")
	}
	return notice, nil
}
