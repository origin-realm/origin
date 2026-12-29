// Package bellquay owns the public duty registry rules and in-memory visit.
package bellquay

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

//go:embed aion.json
var scripture []byte

const (
	RunID           spec.RunID  = "run-bell-quay"
	Mira            spec.SelfID = "self.bellquay.mira"
	Ren             spec.SelfID = "self.bellquay.ren"
	LawVersion                  = "1.0.0"
	attendancePath              = "subject.attendance"
	restPath                    = "subject.last-rest-at"
	StatusTransform             = "bellquay/registry-status-v1"
)

// SlotPath locates a registry field in the authored world.
func SlotPath(slot spec.EntityID, field string) string {
	return "entities." + string(slot) + "." + field
}

// Scripture returns a copy of the sealed public declaration.
func Scripture() []byte { return slices.Clone(scripture) }

// Summon installs the sealed public visit.
func Summon() (*kernel.HostedRealm, error) {
	host, _, err := Host(nil, nil)
	if err != nil {
		return nil, err
	}
	return host.Summon(scripture)
}

// Prayer builds one keeper's authored request.
func Prayer(id string, actor spec.DeclaredResident, verb spec.VerbID, moment spec.WorldMoment) spec.Prayer {
	return spec.Prayer{
		IntentID: spec.PrayerID(id), RunID: RunID, VerbID: verb, RequestedAt: moment,
		Origin: spec.OriginResidentWill, Payload: json.RawMessage("{}"),
		SelfID: &actor.SelfID, IncarnationID: &actor.IncarnationID, MindEpochID: &actor.MindEpochID,
	}
}

// Move is an operator action decoded into a specific keeper prayer.
type Move struct {
	actor    spec.SelfID
	verb     spec.VerbID
	identity string
}

// ValidChoice reports whether the ID names an authored operator action.
// It does not decide whether the law will grant it.
func ValidChoice(choice string) bool {
	_, ok := DecodeChoice(choice)
	return ok
}

// DecodeChoice admits the authored vocabulary without running the law.
func DecodeChoice(choice string) (Move, bool) {
	// Spelling aliases keep the exact legacy Prayer identities.
	switch choice {
	case "fulfil", "ren-fulfil-low":
		return Move{Ren, "fulfil-low-bell", "fulfil"}, true
	case "attend", "ren-attend-low":
		return Move{Ren, "attend-low-bell", "attend"}, true
	case "mira-fulfil", "mira-fulfil-low":
		return Move{Mira, "fulfil-low-bell", "mira-fulfil"}, true
	case "wait", "ren-rest":
		return Move{Ren, "rest", "wait"}, true
	}

	keeper, action, _ := strings.Cut(choice, "-")
	var actor spec.SelfID
	switch keeper {
	case "ren":
		actor = Ren
	case "mira":
		actor = Mira
	default:
		return Move{}, false
	}
	if action == "rest" {
		return Move{actor, "rest", choice}, true
	}
	verb, bell, _ := strings.Cut(action, "-")
	if bell != "low" && bell != "high" {
		return Move{}, false
	}
	switch verb {
	case "claim":
		verb = "undertake"
	case "withdraw", "attend", "fulfil":
	default:
		return Move{}, false
	}
	return Move{actor, spec.VerbID(verb + "-" + bell + "-bell"), choice}, true
}

// Preview plays the operator's choices from the empty opening without
// creating or reopening a Bell Quay journal.
func Preview(choices []string) (Notice, error) {
	world, err := Summon()
	if err != nil {
		return Notice{}, err
	}
	rt, err := world.NewRuntime(RunID, Mira)
	if err != nil {
		return Notice{}, err
	}
	if _, err := rt.Begin(); err != nil {
		return Notice{}, err
	}
	for _, choice := range choices {
		action, ok := DecodeChoice(choice)
		if !ok {
			return Notice{}, fmt.Errorf("unknown choice %q", choice)
		}
		if err := ApplyMove(world, rt, action); err != nil {
			return Notice{}, err
		}
	}
	return ProjectNotice(world, rt)
}

// ApplyMove spends one moment on the decoded keeper action.
func ApplyMove(world *kernel.HostedRealm, rt *kernel.Runtime, action Move) error {
	next, err := rt.NextMoment()
	if err != nil {
		return err
	}
	if next > world.Realm().Realm().Time.Clock.End {
		return errors.New("the Bell Quay visit has ended")
	}
	for _, keeper := range world.Realm().Realm().Genesis.Residents {
		if keeper.SelfID == action.actor {
			id := fmt.Sprintf("visit-%d-%s", next, action.identity)
			if next == 2 && action.identity == "fulfil" {
				// Preserve the authored decision identity for this exact choice.
				id = "ren-keeps"
			}
			_, err := rt.ProcessMoment(next, []spec.Prayer{Prayer(id, keeper, action.verb, next)})
			return err
		}
	}
	return errors.New("the chosen keeper has no declared standing")
}
