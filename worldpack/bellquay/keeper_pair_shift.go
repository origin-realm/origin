package bellquay

import (
	"bytes"
	"context"
	"errors"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	pairVersion = "origin.bell-quay.pair-opening/1"
	pairPrefix  = 7 // genesis, claim, and two distinct rests in one batch
)

// StartPair fixes the order of invitations independently of who holds the
// low bell. Both keepers receive observations before the first invitation.
func StartPair(ctx context.Context, dir, who, holder string) (spec.Hash, error) {
	return startShift(ctx, dir, who, holder, pairVersion)
}

// ChoosePair addresses exactly one question. Only the first keeper's sealed
// pass can open the second invitation. No operator acts for the other keeper.
func ChoosePair(ctx context.Context, dir string, pin spec.Hash, who string, decide KeeperDecider) (PairReport, error) {
	if ctx == nil || pin == "" || !namedKeeper(who) || decide == nil {
		return PairReport{}, errors.New("bellquay: need the expected keeper, pin and chooser")
	}
	root, err := shiftRoot(dir, false)
	if err != nil {
		return PairReport{}, err
	}
	files, err := captureShift(ctx, root)
	if err != nil {
		return PairReport{}, err
	}
	pair, err := readPair(ctx, files, pin)
	if err != nil {
		return PairReport{}, err
	}
	if pair.report.Next != who {
		return PairReport{}, errors.New("bellquay: no invitation for this keeper at this cut")
	}
	slot := firstSlot
	if len(pair.report.Choices) == 1 {
		slot = secondSlot
	}
	proof, err := askShift(ctx, root, files, pair.world, pair.start, pair.ready.seat, slot, decide)
	if err != nil {
		return PairReport{}, err
	}
	return VerifyPair(ctx, root, proof)
}

// VerifyPair independently replays the externally pinned cut. After a
// handoff it verifies both decisions; the earlier pin alone cannot endorse
// the later one, even when neither submitted anything to the world.
func VerifyPair(ctx context.Context, dir string, pin spec.Hash) (PairReport, error) {
	if ctx == nil || pin == "" {
		return PairReport{}, errors.New("bellquay: missing pair receipt pin or context")
	}
	root, err := shiftRoot(dir, false)
	if err != nil {
		return PairReport{}, err
	}
	files, err := captureShift(ctx, root)
	if err != nil {
		return PairReport{}, err
	}
	pair, err := readPair(ctx, files, pin)
	if err != nil {
		return PairReport{}, err
	}
	if len(pair.report.Choices) == 0 {
		return PairReport{}, errors.New("bellquay: an opening is not a decision")
	}
	if err := unchangedShift(ctx, root, files); err != nil {
		return PairReport{}, err
	}
	return pair.report, nil
}

type pairCursor struct {
	world  *kernel.HostedRealm
	start  shiftOpening
	ready  shiftReady
	report PairReport
}

// The historical prefix, not the order of an input slice or the name of a
// file, says who acted and which personal observation each keeper received.
func reviewPairOpening(ctx context.Context, w *kernel.HostedRealm, s shiftOpening, raw []byte, pin spec.Hash) (shiftReady, error) {
	if err := ctx.Err(); err != nil {
		return shiftReady{}, err
	}
	if s.Version != pairVersion || !shiftRun.MatchString(string(s.Run)) || !namedKeeper(s.Keeper) ||
		s.Scripture != w.Realm().ContentHash() || len(raw) == 0 || raw[len(raw)-1] != '\n' ||
		bytes.Count(raw, []byte{'\n'}) != pairPrefix || spec.DigestOf(raw) != s.Cut.Journal {
		return shiftReady{}, errors.New("bellquay: not a sealed two-keeper opening")
	}
	rt, err := replayShiftOpening(w, s.Run, raw, pairPrefix)
	if err != nil {
		return shiftReady{}, err
	}
	n, err := ProjectNotice(w, rt)
	if err != nil {
		return shiftReady{}, err
	}
	if n.Head != s.Cut.Head || n.Next == nil || *n.Next != 2 || len(n.Actions) != 3 || n.Duties[0].Holder == nil ||
		n.Duties[0].Due != 2 || n.Duties[0].Status != "open" || n.Duties[1].Status != "free" || n.Actions[0].Result != "granted" {
		return shiftReady{}, errShiftChanged
	}
	claim, err := shiftPrayer(w, s.Run, *n.Duties[0].Holder, "pair-claim-"+s.Keeper, "undertake-low-bell", 0)
	if err != nil {
		return shiftReady{}, err
	}
	history := rt.History()
	if len(history) != pairPrefix || !matchesShiftAction(history[1:3], claim) {
		return shiftReady{}, errors.New("bellquay: the original claim does not bind this first keeper")
	}
	seat, err := checkedPairSeat(w, rt, n, s.Keeper, pin)
	if err != nil {
		return shiftReady{}, err
	}
	return shiftReady{rt, seat, n}, ctx.Err()
}

func checkedPairSeat(w *kernel.HostedRealm, rt *kernel.Runtime, n Notice, who string, parent spec.Hash) (keeperSeat, error) {
	seat, err := preparePairSeat(w, rt, who, parent)
	if err != nil {
		return keeperSeat{}, err
	}
	// The role frame comes only from its addressed delivery. Compare it
	// with the register afterwards, outside the decision surface.
	for _, a := range n.Actions[1:] {
		if a.Actor == who && a.Event == seat.Record.Percept.DeliveryEventID && a.Moment == 1 && a.Verb == "rest" &&
			a.Result == "granted" && seat.Frame.Mine == (*n.Duties[0].Holder == who) {
			return seat, nil
		}
	}
	return keeperSeat{}, errors.New("bellquay: personal input does not match its addressed rest")
}

func readPair(ctx context.Context, files shiftFiles, pin spec.Hash) (pairCursor, error) {
	if err := ctx.Err(); err != nil {
		return pairCursor{}, err
	}
	// Every complete slot adds three records. At most one can also add a
	// submission trace. Missing, extra and partial reservations are terminal
	// for this reader rather than permission to start another attempt.
	count := 0
	latest := shiftStart
	if _, ok := files[shiftDecision]; ok {
		count = 1
		latest = shiftDecision
	}
	if _, ok := files[pairDecision]; ok {
		count = 2
		latest = pairDecision
	}
	if files[latest].info == nil || files.pin(latest) != pin {
		return pairCursor{}, errShiftChanged
	}
	want := 2 + 3*count
	if _, hasTrace := files[shiftTrace]; hasTrace {
		want++
	}
	if len(files) != want {
		return pairCursor{}, errShiftChanged
	}
	var pair pairCursor
	if err := shiftDecode(files[shiftStart].data, &pair.start); err != nil {
		return pairCursor{}, err
	}
	world, err := keeperWorld()
	if err != nil {
		return pairCursor{}, err
	}
	pair.world = world
	raw := files[shiftWorld].data
	lines := bytes.SplitAfterN(raw, []byte{'\n'}, pairPrefix+1)
	if len(lines) != pairPrefix+1 {
		return pairCursor{}, errShiftChanged
	}
	before := raw[:len(raw)-len(lines[pairPrefix])]
	startPin := files.pin(shiftStart)
	pair.ready, err = reviewPairOpening(ctx, world, pair.start, before, startPin)
	if err != nil {
		return pairCursor{}, err
	}
	pair.report = PairReport{Version: PairReportVersion, Run: pair.start.Run, Scripture: pair.start.Scripture,
		StartPin: startPin, Pin: startPin, Before: pair.start.Cut.Head, After: pair.start.Cut.Head,
		Next: pair.start.Keeper, Notice: pair.ready.notice}
	for i, slot := range []shiftSlot{firstSlot, secondSlot} {
		if i == count {
			break
		}
		if pair.report.Next == "" {
			return pairCursor{}, errors.New("bellquay: second invitation after a spent deadline")
		}
		if err := pair.readChoice(files, slot); err != nil {
			return pairCursor{}, err
		}
	}
	if pair.report.After == pair.report.Before && (len(lines[pairPrefix]) != 0 || files[shiftTrace].info != nil) {
		return pairCursor{}, errors.New("bellquay: unspent deadline cannot have a submission or a journal suffix")
	}
	if err := ctx.Err(); err != nil {
		return pairCursor{}, err
	}
	return pair, nil
}

func (pair *pairCursor) readChoice(files shiftFiles, slot shiftSlot) error {
	r := &pair.report
	seat := pair.ready.seat
	var q shiftQuestion
	var a shiftAnswer
	var result shiftResult
	if err := shiftDecode(files[slot.ask].data, &q); err != nil {
		return err
	}
	if err := shiftDecode(files[slot.reply].data, &a); err != nil {
		return err
	}
	if err := shiftDecode(files[slot.decision].data, &result); err != nil {
		return err
	}
	if !sameShiftJSON(q, slot.question(files, seat)) || q.Frame.Keeper != r.Next ||
		a.Question != files.pin(slot.ask) || result.Reply != files.pin(slot.reply) {
		return errShiftChanged
	}
	choice := PairChoice{Frame: q.Frame, Delivery: q.Prepared.Percept.DeliveryEventID, ObservedAt: q.Prepared.Percept.WorldTime,
		Parent: r.Pin, Answer: a.Answer, Pin: files.pin(slot.decision), After: result.Cut.Head}
	r.Next = ""
	switch a.Answer {
	case "pass":
		if result.Trace != "" || result.Cut != pair.start.Cut {
			return errors.New("bellquay: pass must leave the original cut intact")
		}
		if slot == firstSlot {
			r.Next = "ren"
			if q.Frame.Keeper == "ren" {
				r.Next = "mira"
			}
			next, err := checkedPairSeat(pair.world, pair.ready.rt, pair.ready.notice, r.Next, choice.Pin)
			if err != nil {
				return err
			}
			pair.ready.seat = next
		}
	case "fulfil":
		if result.Cut.Head == r.Before || result.Cut.Journal != files.pin(shiftWorld) ||
			files[shiftTrace].info == nil || result.Trace != files.pin(shiftTrace) {
			return errShiftChanged
		}
		proposal, err := checkShiftTrace(pair.ready, files[shiftTrace].data)
		if err != nil {
			return err
		}
		notice, err := reviewShiftEffect(pair.world, r.Run, files[shiftWorld].data, choice.After, proposal, pairPrefix)
		if err != nil {
			return err
		}
		r.Notice = notice
	default:
		return errors.New("bellquay: invalid personal answer")
	}
	r.After = choice.After
	r.Pin = choice.Pin
	r.Choices = append(r.Choices, choice)
	return nil
}
