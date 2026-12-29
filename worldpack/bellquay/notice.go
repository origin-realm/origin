package bellquay

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

// VisitHead identifies the entire verified prefix, not its last causal event.
// Use the value supplied by Open; it is not a credential or a public field.
type VisitHead string

// GenesisHead is the single, fixed opening of this authored world.
const GenesisHead VisitHead = "checkpoint.genesis"

// HeadFor finds the verified prefix of a visit.
func HeadFor(rt *kernel.Runtime) (VisitHead, error) {
	mark, err := rt.HistoryMark()
	if err != nil {
		return "", err
	}
	if mark.Count == 1 && string(mark.LastEventID) == string(GenesisHead) {
		return GenesisHead, nil
	}
	id, ok := strings.CutPrefix(string(mark.Digest), "sha256:")
	if mark.Count < 2 || !ok || len(id) != 64 {
		return "", errors.New("missing verified Bell Quay history")
	}
	return VisitHead(id), nil
}

// Notice is the public, replayed registry. Head and Next are operator-only.
type Notice struct {
	Schema     string            `json:"schema"`
	Moment     spec.WorldMoment  `json:"moment"`
	Duties     []Duty            `json:"duties"`
	Attendance map[string]int64  `json:"attendance"`
	Actions    []Action          `json:"actions"`
	Head       VisitHead         `json:"-"`
	Next       *spec.WorldMoment `json:"-"`
}

type Duty struct {
	ID         string  `json:"id"`
	Holder     *string `json:"holder"`
	Due        int64   `json:"due"`
	Status     string  `json:"status"`
	ResolvedAt *int64  `json:"resolved_at"`
}

type Action struct {
	Moment spec.WorldMoment `json:"moment"`
	Actor  string           `json:"actor"`
	Verb   spec.VerbID      `json:"verb"`
	Result string           `json:"result"`
	Event  spec.EventID     `json:"event"`
	Cause  spec.EventID     `json:"cause"`
}

// PublicName identifies a declared keeper in the public registry.
func PublicName(identity spec.SelfID) string {
	switch identity {
	case Ren:
		return "ren"
	case Mira:
		return "mira"
	default:
		return ""
	}
}

// ProjectNotice projects the public registry from a runtime. It is not a
// substitute for an observation delivered to a particular keeper.
func ProjectNotice(world *kernel.HostedRealm, rt *kernel.Runtime) (Notice, error) {
	deeds := rt.History()
	if len(deeds) == 0 {
		return Notice{}, errors.New("the Bell Quay save is empty")
	}
	last := deeds[len(deeds)-1].Event
	head, err := HeadFor(rt)
	if err != nil {
		return Notice{}, err
	}
	n := Notice{Schema: "origin.bell-quay.public/1", Moment: last.WorldTime, Head: head, Attendance: map[string]int64{}}
	if last.WorldTime < world.Realm().Realm().Time.Clock.End {
		next := last.WorldTime
		if last.Type != "administration.genesis" {
			next++
		}
		n.Next = &next
	}
	for _, keeper := range world.Realm().Realm().Genesis.Residents {
		n.Attendance[PublicName(keeper.SelfID)], err = numberAt(rt, SlotPath(keeper.EntityID, "attendance"))
		if err != nil {
			return Notice{}, err
		}
	}
	for _, id := range []spec.EntityID{"low-bell", "high-bell"} {
		duty, err := readDuty(rt, id)
		if err != nil {
			return Notice{}, err
		}
		n.Duties = append(n.Duties, duty)
	}
	n.Actions, err = publicActions(deeds)
	return n, err
}

func numberAt(rt *kernel.Runtime, path string) (int64, error) {
	fact, err := rt.Behold(path)
	if err != nil {
		return 0, err
	}
	return integer(fact.Value)
}

func readDuty(rt *kernel.Runtime, id spec.EntityID) (Duty, error) {
	due, err := numberAt(rt, SlotPath(id, "due"))
	if err != nil {
		return Duty{}, err
	}
	resolved, err := numberAt(rt, SlotPath(id, "resolved-at"))
	if err != nil {
		return Duty{}, err
	}
	holder, err := rt.Behold(SlotPath(id, "holder"))
	if err != nil {
		return Duty{}, err
	}
	status, err := rt.Behold(SlotPath(id, "status"))
	if err != nil {
		return Duty{}, err
	}
	duty := Duty{ID: string(id), Due: due, Status: fmt.Sprint(status.Value)}
	if holder.Value != "unassigned" {
		name := PublicName(spec.SelfID(fmt.Sprint(holder.Value)))
		if name == "" {
			return Duty{}, errors.New("unexpected Bell Quay duty holder")
		}
		duty.Holder = &name
	}
	if resolved >= 0 {
		duty.ResolvedAt = &resolved
	}
	return duty, nil
}

func publicVerb(verb spec.VerbID) bool {
	if verb == "rest" {
		return true
	}
	action, slot, ok := strings.Cut(string(verb), "-")
	return ok && (slot == "low-bell" || slot == "high-bell") &&
		(action == "attend" || action == "undertake" || action == "fulfil" || action == "withdraw")
}

func publicActions(deeds []chronos.AionDecree) ([]Action, error) {
	choices := make(map[spec.EventID]Action)
	result := []Action{}
	for _, deed := range deeds {
		event := deed.Event
		switch event.Type {
		case "prayer.resident-will":
			var body struct {
				Prayer spec.Prayer `json:"prayer"`
			}
			if err := json.Unmarshal(event.Payload, &body); err != nil {
				return nil, err
			}
			p := body.Prayer
			if p.SelfID == nil || !publicVerb(p.VerbID) {
				continue
			}
			if name := PublicName(*p.SelfID); name != "" {
				choices[event.EventID] = Action{Actor: name, Verb: p.VerbID, Cause: event.EventID}
			}
		case "granted", "denied":
			a, ok := choices[deed.Cause]
			if !ok {
				continue
			}
			if !slices.Contains(event.CausalParents, deed.Cause) {
				return nil, errors.New("duty decision lacks its recorded cause")
			}
			a.Moment, a.Event, a.Result = event.WorldTime, event.EventID, event.Type
			result = append(result, a)
		}
	}
	return result, nil
}
