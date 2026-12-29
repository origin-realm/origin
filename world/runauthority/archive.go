package runauthority

import (
	"errors"
	"fmt"
	"io"

	bridge "github.com/origin-realm/origin/bridge/v1"
	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// InspectArchivedLinks checks the saved control chain, birth, and settlement
// references against a detached world and its exact bytes. It does not confer
// authority, open a run, or validate laws, credentials or installation pins.
// The original host must still replay the entire run before resuming.
func InspectArchivedLinks(control, moments, world io.Reader, stone *chronos.Ledger) error {
	state, err := readControl(control)
	if err != nil {
		return fmt.Errorf("authority.v1.jsonl: %w", err)
	}
	if state.birth == nil || state.freeze != nil || state.frozen != nil || stone == nil || stone.Count() != 0 || stone.DeedCount() == 0 {
		return errors.New("missing birth, mixed journal or unfinished control transition")
	}
	value, err := bridge.UnmarshalRequest(state.birth.Request)
	request, ok := value.(bridge.OpenRunRequest)
	if err != nil || !ok || state.birth.Principal == "" || state.birth.Resident == "" {
		return errors.New("missing or invalid authority birth request")
	}
	ref := openRunRef(request.WorldID, state.birth.Principal, request.Key)
	head, _ := stone.HeadDeed()
	if state.birth.Realm != string(head.Event.AionContentHash) || ref.RunID != string(head.Event.RunID) {
		return errors.New("authority birth is for a different world or run")
	}

	var ids []spec.Hash
	for c := state.lastCut; c != nil; c = c.previous {
		ids = append(ids, c.nativeID)
	}
	return kernel.InspectArchivedMomentLinks(moments, world, stone, ids)
}
