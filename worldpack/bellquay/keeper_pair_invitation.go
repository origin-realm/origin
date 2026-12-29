package bellquay

import (
	"context"
	"errors"

	"github.com/origin-realm/origin/proto/spec"
)

// PendingPairFrame is an operator-only projection for a host that has already
// reserved delivery to a private destination. It does not publish, submit,
// authorize a caller, retry a reservation, or return another keeper's report.
// Never present it as another opportunity to answer: only a host retaining
// the original one-shot delivery can bind a later reply to this frame.
// ChoosePair still acquires the native reservation and checks the cut again.
func PendingPairFrame(ctx context.Context, dir string, pin spec.Hash, who string) (KeeperFrame, error) {
	if ctx == nil || pin == "" || !namedKeeper(who) {
		return KeeperFrame{}, errors.New("bellquay: expected a pinned keeper invitation")
	}
	root, err := shiftRoot(dir, false)
	if err != nil {
		return KeeperFrame{}, err
	}
	files, err := captureShift(ctx, root)
	if err != nil {
		return KeeperFrame{}, err
	}
	pair, err := readPair(ctx, files, pin)
	if err != nil {
		return KeeperFrame{}, err
	}
	if pair.report.Next != who || pair.ready.seat.Frame.Keeper != who {
		return KeeperFrame{}, errors.New("bellquay: no pending decision for this keeper")
	}
	if err := unchangedShift(ctx, root, files); err != nil {
		return KeeperFrame{}, err
	}
	return pair.ready.seat.Frame, nil
}
