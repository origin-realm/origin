package bellquay

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/proto/spec"
)

var pairSeatPin = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func preparePairSeat(world *kernel.HostedRealm, rt *kernel.Runtime, who string, parent spec.Hash) (keeperSeat, error) {
	installed, err := installedKeeperSeatWorld(world)
	if err != nil {
		return keeperSeat{}, err
	}
	return pairSeatFromRuntime(installed, rt, who, parent)
}

func pairSeatFromRuntime(world *kernel.HostedRealm, rt *kernel.Runtime, who string, parent spec.Hash) (keeperSeat, error) {
	if !pairSeatPin.MatchString(string(parent)) {
		return keeperSeat{}, errors.New("keeper: pair request requires a canonical parent SHA-256")
	}
	// The caller verifies whether this is the start or first decision seal.
	requestID := "pair-" + who + "-" + strings.TrimPrefix(string(parent), "sha256:")
	input, err := captureKeeperSeat(world, rt, who, requestID)
	if err != nil {
		return keeperSeat{}, err
	}
	if err := requirePairedSeatOpening(world, rt, input); err != nil {
		return keeperSeat{}, err
	}
	return input.prepare(rt)
}

func submitPairKeeper(ctx context.Context, rt *kernel.Runtime, seat keeperSeat, parent spec.Hash, save resident.Checkpoint) (spec.Prayer, resident.Record, error) {
	return submitKeeperSeat(ctx, rt, seat, save, func(world *kernel.HostedRealm, rt *kernel.Runtime, who string) (keeperSeat, error) {
		return pairSeatFromRuntime(world, rt, who, parent)
	})
}

// The only permitted suffix after an earlier rest delivery is the other
// keeper's own rest. Matching the moment alone would also admit a withdrawal.
func requirePairedSeatOpening(world *kernel.HostedRealm, rt *kernel.Runtime, input keeperSeatInput) error {
	head, err := rt.HistoryMark()
	if err != nil {
		return err
	}
	if head.Count != 7 {
		return errors.New("keeper: paired opening requires seven verified deeds")
	}
	history := rt.History()
	if len(history) != 7 || history[6].Event.EventID != head.LastEventID {
		return errors.New("keeper: paired opening changed during preparation")
	}
	for i, deed := range history {
		if deed.Event.LedgerPosition != spec.LedgerPosition(i+1) ||
			deed.Event.RunID != rt.Run() || deed.Event.AionContentHash != rt.Scripture() {
			return errors.New("keeper: paired opening does not stand in this run and world")
		}
	}
	first := history[0]
	checkpoint := world.Realm().GenesisCheckpoint()
	if first.Event.Type != "administration.genesis" || first.Event.Origin != spec.OriginAdministrative ||
		first.Event.EventID != spec.EventID(checkpoint.Ref) || first.Event.WorldTime != checkpoint.At || first.Cause != "" {
		return errors.New("keeper: paired opening lacks the compiled genesis")
	}
	var claim struct {
		Prayer spec.Prayer `json:"prayer"`
	}
	if json.Unmarshal(history[1].Event.Payload, &claim) != nil || claim.Prayer.SelfID == nil {
		return errors.New("keeper: paired opening lacks the authored claim")
	}
	firstChooser, ok := strings.CutPrefix(string(claim.Prayer.IntentID), "pair-claim-")
	if !ok || !namedKeeper(firstChooser) {
		return errors.New("keeper: paired claim does not name the first keeper")
	}
	var claimMatched bool
	for _, actor := range world.Realm().Realm().Genesis.Residents {
		if actor.SelfID == *claim.Prayer.SelfID {
			want := Prayer("pair-claim-"+firstChooser, actor, "undertake-low-bell", 0)
			want.RunID = rt.Run()
			claimMatched = matchesPairSeatGrant(history[1:3], actor, want, []string{lowHolder, SlotPath("low-bell", "status")})
		}
		want := Prayer("pair-rest-"+PublicName(actor.SelfID), actor, "rest", 1)
		want.RunID = rt.Run()
		writes := []string{SlotPath(actor.EntityID, "last-rest-at")}
		action := history[3:5]
		if !matchesPairSeatGrant(action, actor, want, writes) {
			action = history[5:7]
			if !matchesPairSeatGrant(action, actor, want, writes) {
				return errors.New("keeper: paired opening did not settle exactly both keepers' rests")
			}
		}
		delivered, err := resident.DeliveryAt(rt, actor.SelfID, action[1].Event.EventID)
		if err != nil || delivered.MemoryReceipt != nil || !keeperSeatTurnOne(actor, delivered.Percept) {
			return errors.New("keeper: each paired rest must deliver its keeper's own fresh percept")
		}
		if input.actor.SelfID == actor.SelfID && !reflect.DeepEqual(delivered.Percept, input.percept) {
			return errors.New("keeper: latest delivery did not come from this keeper's paired rest")
		}
	}
	if !claimMatched {
		return errors.New("keeper: paired opening requires the authored granted claim")
	}
	return nil
}

func matchesPairSeatGrant(action []chronos.AionDecree, actor spec.DeclaredResident, want spec.Prayer, writes []string) bool {
	if !matchesShiftAction(action, want) || action[1].Event.Type != "granted" ||
		len(action[0].Wrote) != 0 || !slices.Equal(action[1].Wrote, writes) {
		return false
	}
	subject := []spec.SubjectRef{{SelfID: &actor.SelfID, IncarnationID: &actor.IncarnationID, EntityID: &actor.EntityID}}
	for _, deed := range action {
		if deed.Event.Origin != spec.OriginResidentWill || !reflect.DeepEqual(deed.Event.Subjects, subject) {
			return false
		}
	}
	return true
}
