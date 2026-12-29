package bellquay

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

const shiftVersion = "origin.bell-quay.opening/1"

func namedKeeper(name string) bool { return name == "ren" || name == "mira" }

// A visitor command in the new edition still goes through the installed
// law, with its actual run and declared standing. No operator-supplied prayer.
func shiftPrayer(w *kernel.HostedRealm, run spec.RunID, name, id string, verb spec.VerbID, moment spec.WorldMoment) (spec.Prayer, error) {
	for _, keeper := range w.Realm().Realm().Genesis.Residents {
		if namedKeeper(name) && PublicName(keeper.SelfID) == name {
			p := Prayer(id, keeper, verb, moment)
			p.RunID = run
			return p, nil
		}
	}
	return spec.Prayer{}, errors.New("bellquay: unknown keeper")
}

// StartKeeper prepares a separate edition of Bell Quay. The subject rests
// immediately before the deadline to receive a fresh observation. Taking
// that earlier turn is distinct from passing at the actual deadline.
func StartKeeper(ctx context.Context, dir, who, holder string) (spec.Hash, error) {
	return startShift(ctx, dir, who, holder, shiftVersion)
}

func startShift(ctx context.Context, dir, who, holder, version string) (spec.Hash, error) {
	if ctx == nil || !namedKeeper(who) || !namedKeeper(holder) {
		return "", errors.New("bellquay: choose ren or mira for each role")
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	root, err := shiftRoot(dir, true)
	if err != nil {
		return "", err
	}
	world, err := keeperWorld()
	if err != nil {
		return "", err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	run := spec.RunID("keeper-" + hex.EncodeToString(nonce[:]))
	if err := os.Mkdir(root, 0700); err != nil {
		return "", err
	}
	start := shiftOpening{Version: version, Run: run, Scripture: world.Realm().ContentHash(), Keeper: who}
	head, err := seedShift(ctx, root, world, start, holder)
	if err != nil {
		return "", err
	}
	files, err := captureShift(ctx, root)
	if err != nil {
		return "", err
	}
	if len(files) != 1 {
		return "", errShiftChanged
	}
	start.Cut = shiftCut{head, files.pin(shiftWorld)}
	if version == pairVersion {
		raw, err := json.Marshal(start)
		if err != nil {
			return "", err
		}
		if _, err := reviewPairOpening(ctx, world, start, files[shiftWorld].data, spec.DigestOf(raw)); err != nil {
			return "", err
		}
	} else if _, err := reviewOpening(ctx, world, start, files[shiftWorld].data); err != nil {
		return "", err
	}
	seal, err := writeShift(ctx, root, shiftStart, start)
	if err != nil {
		return "", err
	}
	files[shiftStart] = seal
	if err := unchangedShift(ctx, root, files); err != nil {
		return "", err
	}
	return files.pin(shiftStart), nil
}

func seedShift(ctx context.Context, root string, w *kernel.HostedRealm, start shiftOpening, holder string) (_ VisitHead, err error) {
	stone, err := chronos.OpenAnchoredAionJournal(filepath.Join(root, shiftWorld), w.Realm(), true)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, stone.Release()) }()
	rt, err := w.NewRuntimeOnStone(start.Run, Mira, stone)
	if err != nil {
		return "", err
	}
	if _, err = rt.Begin(); err != nil {
		return "", err
	}
	claimID := "seed-claim"
	if start.Version == pairVersion {
		claimID = "pair-claim-" + start.Keeper
	}
	claim, err := shiftPrayer(w, start.Run, holder, claimID, "undertake-low-bell", 0)
	if err != nil {
		return "", err
	}
	if _, err := rt.ProcessMoment(0, []spec.Prayer{claim}); err != nil {
		return "", err
	}
	keepers := []string{start.Keeper}
	if start.Version == pairVersion {
		keepers = []string{"mira", "ren"}
	}
	var rests []spec.Prayer
	for _, who := range keepers {
		id := "seed-rest"
		if start.Version == pairVersion {
			id = "pair-rest-" + who
		}
		rest, err := shiftPrayer(w, start.Run, who, id, "rest", 1)
		if err != nil {
			return "", err
		}
		rests = append(rests, rest)
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if _, err := rt.ProcessMoment(1, rests); err != nil {
		return "", err
	}
	return HeadFor(rt)
}

func unchangedShift(ctx context.Context, root string, expected shiftFiles) error {
	got, err := captureShift(ctx, root)
	if err != nil {
		return err
	}
	if !expected.same(got) {
		return errShiftChanged
	}
	return nil
}

// ChooseKeeper spends one local decision opportunity, not necessarily a
// world moment. The original world is not held while the chooser thinks.
func ChooseKeeper(ctx context.Context, dir string, pin spec.Hash, decide KeeperDecider) (KeeperReport, error) {
	if ctx == nil || decide == nil || pin == "" {
		return KeeperReport{}, errors.New("bellquay: need a chooser and external start pin")
	}
	root, err := shiftRoot(dir, false)
	if err != nil {
		return KeeperReport{}, err
	}
	files, err := captureShift(ctx, root)
	if err != nil {
		return KeeperReport{}, err
	}
	if len(files) != 2 || files[shiftStart].info == nil || files.pin(shiftStart) != pin {
		return KeeperReport{}, errShiftChanged
	}
	world, err := keeperWorld()
	if err != nil {
		return KeeperReport{}, err
	}
	var start shiftOpening
	if err := shiftDecode(files[shiftStart].data, &start); err != nil {
		return KeeperReport{}, err
	}
	ready, err := reviewOpening(ctx, world, start, files[shiftWorld].data)
	if err != nil {
		return KeeperReport{}, err
	}
	proof, err := askShift(ctx, root, files, world, start, ready.seat, firstSlot, decide)
	if err != nil {
		return KeeperReport{}, err
	}
	return VerifyKeeper(ctx, root, proof)
}

func askShift(ctx context.Context, root string, files shiftFiles, world *kernel.HostedRealm, start shiftOpening,
	seat keeperSeat, slot shiftSlot, decide KeeperDecider) (spec.Hash, error) {
	question := slot.question(files, seat)
	// O_EXCL is the reservation, including across processes. Losing a reply
	// or interrupting this method cannot grant a second invitation.
	if err := files.reserve(ctx, root, slot.ask, question); err != nil {
		return "", err
	}
	answer, err := decide(ctx, question.Frame)
	if stop := ctx.Err(); stop != nil {
		return "", stop
	}
	if err != nil || (answer != "fulfil" && answer != "pass") {
		return "", errors.New("bellquay: no usable keeper answer; leave this question reserved")
	}
	if err := files.reserve(ctx, root, slot.reply, shiftAnswer{files.pin(slot.ask), answer}); err != nil {
		return "", err
	}
	return commitShift(ctx, root, files, world, start, seat, slot, answer, "")
}

// CoverKeeper is a new, explicit operator action after a verified pass. The
// resident's decision remains a pass, even if the operator names that keeper.
func CoverKeeper(ctx context.Context, dir string, pin spec.Hash, who string) (KeeperReport, error) {
	if ctx == nil || !namedKeeper(who) || pin == "" {
		return KeeperReport{}, errors.New("bellquay: need a keeper and a pass receipt")
	}
	root, err := shiftRoot(dir, false)
	if err != nil {
		return KeeperReport{}, err
	}
	files, err := captureShift(ctx, root)
	if err != nil {
		return KeeperReport{}, err
	}
	prior, err := reviewShift(ctx, files, pin)
	if err != nil {
		return KeeperReport{}, err
	}
	if prior.Answer != "pass" || prior.Operator != "" {
		return KeeperReport{}, errors.New("bellquay: this moment is already spent")
	}
	var start shiftOpening
	if err := shiftDecode(files[shiftStart].data, &start); err != nil {
		return KeeperReport{}, err
	}
	world, err := keeperWorld()
	if err != nil {
		return KeeperReport{}, err
	}
	if err := files.reserve(ctx, root, shiftCover, shiftFollow{pin, who}); err != nil {
		return KeeperReport{}, err
	}
	proof, err := commitShift(ctx, root, files, world, start, keeperSeat{}, firstSlot, "pass", who)
	if err != nil {
		return KeeperReport{}, err
	}
	return VerifyKeeper(ctx, root, proof)
}

// Do not even plant a reservation on a different or advanced save.
// Native custody ends before the external chooser receives its frame.
func (files shiftFiles) reserve(ctx context.Context, root, name string, v any) error {
	return withShiftReadOwnership(filepath.Join(root, shiftWorld), func() error {
		if err := files.checkOwned(ctx, root); err != nil {
			return err
		}
		if err := files.add(ctx, root, name, v); err != nil {
			return err
		}
		return files.checkOwned(ctx, root)
	})
}

func (files shiftFiles) add(ctx context.Context, root, name string, v any) error {
	f, err := writeShift(ctx, root, name, v)
	if err == nil {
		files[name] = f
	}
	return err
}

func commitShift(ctx context.Context, root string, files shiftFiles, w *kernel.HostedRealm, start shiftOpening, seat keeperSeat, slot shiftSlot, answer, operator string) (_ spec.Hash, err error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	// The question and answer are already durable and reserve holds no
	// read ownership now. Only the pre-effect writable open may cooperate
	// with another Bell reader; nothing below this seam is retried.
	path := filepath.Join(root, shiftWorld)
	stone, err := recallShiftForCommit(ctx, path, w.Realm())
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, stone.Release()) }()
	rt, err := w.ResumeRuntime(start.Run, Mira, stone)
	if err != nil {
		return "", err
	}
	current, err := HeadFor(rt)
	if err != nil {
		return "", err
	}
	if current != start.Cut.Head {
		return "", ErrStaleHead
	}
	if err := files.checkOwned(ctx, root); err != nil {
		return "", err
	}

	var proposal spec.Prayer
	var trace spec.Hash
	switch {
	case operator != "":
		proposal, err = shiftPrayer(w, start.Run, operator, "cover-low", "fulfil-low-bell", 2)
	case answer == "fulfil":
		var parent spec.Hash
		if start.Version == pairVersion {
			parent = files.pin(shiftStart)
			if slot == secondSlot {
				parent = files.pin(shiftDecision)
			}
		}
		proposal, err = recordShiftSubmission(ctx, rt, root, files, seat, parent)
		trace = files.pin(shiftTrace)
	case answer != "pass":
		return "", errors.New("bellquay: invalid shift choice")
	}
	if err != nil {
		return "", err
	}
	if err := files.checkOwned(ctx, root); err != nil {
		return "", err
	}
	if operator != "" || answer == "fulfil" {
		if _, err := rt.ProcessMoment(2, []spec.Prayer{proposal}); err != nil {
			return "", err
		}
		after, err := readShiftFile(filepath.Join(root, shiftWorld))
		if err != nil {
			return "", err
		}
		before := files[shiftWorld]
		if !os.SameFile(before.info, after.info) || !bytes.HasPrefix(after.data, before.data) || len(after.data) <= len(before.data) {
			return "", errShiftChanged
		}
		files[shiftWorld] = after
	}
	head, err := HeadFor(rt)
	if err != nil {
		return "", err
	}
	if err := files.checkOwned(ctx, root); err != nil {
		return "", err
	}
	cut := shiftCut{head, files.pin(shiftWorld)}
	if operator != "" {
		if err := files.add(ctx, root, shiftEnd, shiftCovered{files.pin(shiftCover), cut}); err != nil {
			return "", err
		}
		return files.pin(shiftEnd), nil
	}
	if err := files.add(ctx, root, slot.decision, shiftResult{files.pin(slot.reply), trace, cut}); err != nil {
		return "", err
	}
	return files.pin(slot.decision), nil
}

func (files shiftFiles) checkOwned(ctx context.Context, root string) error {
	got, err := shiftSnapshot(ctx, root)
	if err != nil {
		return err
	}
	if !files.same(got) {
		return errShiftChanged
	}
	return ctx.Err()
}

// Only the local replay of a durably recorded answer enters the native
// attempt. Every acknowledged phase is flushed before the next one.
func recordShiftSubmission(ctx context.Context, rt *kernel.Runtime, root string, files shiftFiles, seat keeperSeat, pairParent spec.Hash) (spec.Prayer, error) {
	path := filepath.Join(root, shiftTrace)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return spec.Prayer{}, err
	}
	info, err := f.Stat()
	if err != nil {
		return spec.Prayer{}, errors.Join(err, f.Close())
	}
	var trace bytes.Buffer
	revision := seat.Record.Revision
	checkpoint := func(expected uint64, next resident.Record) error {
		if expected != revision || next.Revision != revision+1 {
			return errShiftChanged
		}
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		raw = append(raw, '\n')
		if err := writeShiftBytes(f, raw); err != nil {
			return err
		}
		trace.Write(raw)
		revision = next.Revision
		return nil
	}
	var p spec.Prayer
	var record resident.Record
	if pairParent != "" {
		p, record, err = submitPairKeeper(ctx, rt, seat, pairParent, checkpoint)
	} else {
		p, record, err = submitKeeper(ctx, rt, seat, checkpoint)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return spec.Prayer{}, err
	}
	onDisk, err := readShiftFile(path)
	if err != nil {
		return spec.Prayer{}, err
	}
	if revision != 5 || record.Phase != resident.PhaseSubmitted || !os.SameFile(info, onDisk.info) || !bytes.Equal(trace.Bytes(), onDisk.data) {
		return spec.Prayer{}, fmt.Errorf("%w: incomplete keeper submission", errShiftChanged)
	}
	files[shiftTrace] = onDisk
	return p, nil
}
