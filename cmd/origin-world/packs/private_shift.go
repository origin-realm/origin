package packs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/proto/spec"
	"github.com/origin-realm/origin/worldpack/bellquay"
)

// PrivateShift is an explicit, local-only capability table. A public pack,
// copied World or HTTP request cannot opt into private routing. The host
// also checks the selected ID in its installed registry on every call.
func PrivateShift(world string) (entry.PrivateShiftProgram, bool) {
	switch world {
	case "bellquay":
		return entry.PrivateShiftProgram{World: world, Version: "bellquay/ordered-pair/v1",
			Start: startBellPair, Frame: bellPairFrame, Seal: sealBellPair, Verify: verifyBellPair}, true
	default:
		return entry.PrivateShiftProgram{}, false
	}
}

var errPrivateBell = errors.New("bellquay: private shift is not at the expected invitation")

func startBellPair(ctx context.Context, save string) (spec.Hash, error) {
	return bellquay.StartPair(ctx, save, "mira", "ren")
}

func keeperAt(slot int) string {
	switch slot {
	case 0:
		return "mira"
	case 1:
		return "ren"
	}
	return ""
}

func bellPairFrame(ctx context.Context, save string, pin spec.Hash, slot int) (json.RawMessage, error) {
	frame, err := bellquay.PendingPairFrame(ctx, save, pin, keeperAt(slot))
	if err != nil {
		return nil, err
	}
	return json.Marshal(frame)
}

func sealBellPair(ctx context.Context, save string, pin spec.Hash, slot int, expected json.RawMessage, choice string) (spec.Hash, bool, error) {
	if choice != "pass" && choice != "fulfil" {
		return "", false, errPrivateBell
	}
	// This callback consumes the already witnessed reply, never reopens an
	// inbox or asks a person again. The native reservation remains exclusive.
	r, err := bellquay.ChoosePair(ctx, save, pin, keeperAt(slot), func(_ context.Context, f bellquay.KeeperFrame) (string, error) {
		raw, err := json.Marshal(f)
		if err != nil || !bytes.Equal(raw, expected) || f.Keeper != keeperAt(slot) {
			return "", errPrivateBell
		}
		return choice, nil
	})
	if err != nil {
		return "", false, err
	}
	if len(r.Choices) != slot+1 || r.Choices[slot].Parent != pin || r.Choices[slot].Answer != choice ||
		r.Pin != r.Choices[slot].Pin || (r.Next != "" && (slot != 0 || r.Next != keeperAt(1) || choice != "pass")) {
		return "", false, errPrivateBell
	}
	return r.Pin, r.Next == "", nil
}

func verifyBellPair(ctx context.Context, save string, pin, parent spec.Hash, count int) error {
	r, err := bellquay.VerifyPair(ctx, save, pin)
	if err != nil {
		return err
	}
	if r.Next != "" || r.Pin != pin || len(r.Choices) != count || count < 1 || count > 2 || r.Choices[count-1].Parent != parent {
		return errPrivateBell
	}
	for i, c := range r.Choices {
		if c.Frame.Keeper != keeperAt(i) || (i < count-1 && c.Answer != "pass") {
			return errPrivateBell
		}
	}
	return nil
}
