package timeline

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

func stepRecordTooLarge(err error, position int, stone *chronos.Ledger, r Rule, hosted *kernel.HostedRealm) bool {
	if !errors.Is(err, kernel.ErrPoisoned) {
		return false
	}
	// An oversized request retains the native size error. A grant can lose
	// that reason when the now-stopped kernel tries to record its failure.
	var detail *origin.Lament
	if errors.As(err, &detail) {
		return detail.Kind == origin.LamentInvalid && strings.HasSuffix(detail.Message,
			fmt.Sprintf(", beyond the lawful measure of %d that the stone can raise again", chronos.VERSE_LIMIT_BYTES))
	}
	if stone.DeedCount() != position+deedsPerMoment-1 {
		return false
	}
	// Restage just the missing grant on an in-memory replay. Do not mistake a
	// failed write of a fitting record for a size rejection.
	fresh := chronos.NewAionLedger(hosted.Realm())
	replay, err := hosted.NewRuntimeOnStone(r.runID(), r.console().self, fresh)
	if err != nil || replay.Consecrate(hosted.Realm().GenesisCheckpoint()) != nil {
		return false
	}
	deeds := stone.DeedsFrom(0)
	for _, deed := range deeds {
		if _, err := replay.Reexecute(deed); err != nil {
			return false
		}
		if err := replay.Commit(deed); err != nil {
			return false
		}
	}
	cause := deeds[len(deeds)-1].Event
	grant, err := replay.Reexecute(chronos.AionDecree{Cause: cause.EventID, Event: spec.Decree{
		Type: "granted", WorldTime: cause.WorldTime, Payload: cause.Payload,
	}})
	if err != nil || grant.Event.Type != "granted" {
		return false
	}
	grant.Event.LedgerPosition = spec.LedgerPosition(len(deeds) + 1)
	if grant.Checkpoint != nil {
		grant.Checkpoint.LedgerPosition = grant.Event.LedgerPosition
	}
	raw, err := json.Marshal(&grant)
	// The native v3 envelope, excluding the newline as the writer does.
	const envelope = `{"v":3,"will":null,"decree":null,"aion":}`
	return err == nil && len(raw)+len(envelope) > chronos.VERSE_LIMIT_BYTES
}
