package atlas

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/origin-realm/origin/proto/spec"
)

const (
	DeskSchema      = "atlas.desk/1"
	Commissioned    = "work.commissioned"
	DraftReturned   = "draft.returned"
	DraftRedirected = "draft.redirected"
	DraftWithdrawn  = "draft.withdrawn"
	DraftExpired    = "draft.expired"
	DraftAdopted    = "draft.adopted"
)

// DeskEvent commits to immutable workroom versions, not their text or paths.
// The trusted local outbox is the input boundary; this is not a user login.
type DeskEvent struct {
	Schema      string    `json:"schema"`
	Action      string    `json:"action"`
	Job         string    `json:"job_id"`
	At          string    `json:"occurred_at"`
	Patch       spec.Hash `json:"patch_sha256,omitempty"`
	Attempts    []string  `json:"attempts,omitempty"`
	Next        string    `json:"next_job_id,omitempty"`
	Unavailable bool      `json:"unavailable,omitempty"`
}

func DecodeDeskEvent(raw []byte) (DeskEvent, error) {
	var event DeskEvent
	if err := uniqueWireObject(raw, false); err != nil {
		return event, err
	}
	if err := decodeStrict(raw, &event); err != nil {
		return event, err
	}
	// Reject aliases (including case changes), nulls and explicit omitted
	// fields, so a retry has exactly one normalized wire representation.
	canonical, err := spec.CanonicalBytes(json.RawMessage(raw))
	if err != nil {
		return event, err
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		return event, err
	}
	normalized, err := spec.CanonicalBytes(json.RawMessage(encoded))
	if err != nil || string(normalized) != string(canonical) {
		return event, errors.New("noncanonical ATLAS desk fields")
	}
	return event, event.Validate()
}

func (e DeskEvent) Validate() error {
	bad := errors.New("malformed ATLAS desk event")
	if e.Schema != DeskSchema || !jobPattern.MatchString(e.Job) || !utcTimestamp(e.At) {
		return bad
	}
	if (e.Patch != "" && !hashPattern.MatchString(string(e.Patch))) ||
		(e.Next != "" && (!jobPattern.MatchString(e.Next) || e.Next == e.Job)) ||
		(e.Action != DraftReturned && len(e.Attempts) != 0) || (e.Action != DraftAdopted && e.Unavailable) {
		return bad
	}
	switch e.Action {
	case Commissioned, DraftWithdrawn:
		if e.Patch == "" && e.Next == "" {
			return nil
		}
	case DraftReturned:
		if e.Patch == "" || e.Next != "" || len(e.Attempts) == 0 || len(e.Attempts) > 3 {
			return bad
		}
		for i, id := range e.Attempts {
			if !attemptPattern.MatchString(id) || slices.Contains(e.Attempts[:i], id) {
				return bad
			}
		}
		return nil
	case DraftRedirected:
		if e.Patch == "" && e.Next != "" {
			return nil
		}
	case DraftExpired:
		if e.Patch != "" && e.Next == "" {
			return nil
		}
	case DraftAdopted:
		if e.Next == "" {
			return nil
		}
	}
	return bad
}

type draft struct {
	State   string    `json:"state"`
	Patch   spec.Hash `json:"patch_sha256,omitempty"`
	Returns []string  `json:"returns,omitempty"`
}

// Only WorkReturned can supply Returns. Neither an exit receipt by itself
// nor a planning/answer report can entitle a patch to be adopted.
func (b *workbook) noteDelivery(e *WorkerEvent) {
	d := b.Drafts[e.Job]
	if e.Delivery && d.State == "open" && !slices.Contains(d.Returns, e.Attempt) {
		d.Returns = append(d.Returns, e.Attempt)
		b.Drafts[e.Job] = d
	}
}

func (b *workbook) rejectDelivery(e *WorkerEvent) {
	d := b.Drafts[e.Job]
	if e.Delivery && d.State == "open" {
		b.Drafts[e.Job] = draft{State: "rejected"}
	}
}

func (b *workbook) decideDraft(e DeskEvent, legacyRedirect bool) error {
	d, known := b.Drafts[e.Job]
	if e.Action == Commissioned {
		if known {
			return refuse("commission already exists")
		}
		if b.Drafts == nil {
			b.Drafts = make(map[string]draft)
		}
		b.Drafts[e.Job] = draft{State: "open"}
		return nil
	}
	switch d.State {
	case "superseded", "withdrawn":
		return refuse(adoptionRefusal(d, e))
	case "adopted":
		if !legacyRedirect && (e.Action == DraftRedirected || e.Action == DraftWithdrawn) {
			return refuse(adoptionRefusal(d, e))
		}
	}
	switch e.Action {
	case DraftReturned:
		if d.State != "open" || !slices.Equal(d.Returns, e.Attempts) {
			return refuse("draft requires its exact qualified delivery receipts")
		}
		for _, start := range b.Open {
			if start.Job == e.Job && start.Delivery {
				return refuse("draft is still awaiting a delivery receipt")
			}
		}
		d.State, d.Patch, d.Returns = "returned", e.Patch, nil
	case DraftRedirected:
		if _, claimed := b.Drafts[e.Next]; !known || claimed {
			return refuse("redirect requires an existing commission and a fresh successor")
		}
		d.State, d.Returns = "superseded", nil
		b.Drafts[e.Next] = draft{State: "open"}
	case DraftWithdrawn:
		if !known || d.State == "adopted" {
			return refuse("no unadopted commission to withdraw")
		}
		d.State, d.Returns = "withdrawn", nil
	case DraftExpired:
		if d.State != "returned" || e.Patch != d.Patch {
			return refuse("only the exact current returned draft can expire")
		}
		d.State = "expired"
	case DraftAdopted:
		if reason := adoptionRefusal(d, e); reason != "" {
			return refuse(reason)
		}
		d.State = "adopted"
	}
	b.Drafts[e.Job] = d
	return nil
}

func adoptionRefusal(d draft, e DeskEvent) string {
	switch d.State {
	case "superseded":
		return "draft was superseded by a new commission"
	case "withdrawn":
		return "draft was withdrawn by the operator"
	case "expired":
		return "draft has expired"
	case "rejected":
		return "draft's delivery was refused"
	case "adopted":
		return "draft has already been adopted"
	case "returned":
		if d.Patch != e.Patch {
			return "draft hash does not match the current return"
		}
		if e.Unavailable {
			return "workroom did not offer this draft for adoption"
		}
		return ""
	default:
		return "draft has no qualified return"
	}
}

// ExplainAdoption uses the same guard as the law against the last granted
// workbook write. CHRONOS stores the closed denial code; this gives its
// domain explanation without replacing that verdict or consulting live files.
func ExplainAdoption(writes json.RawMessage, e DeskEvent) (string, error) {
	var committed struct {
		Book workbook `json:"entities.bridge.workbook"`
	}
	if len(writes) != 0 {
		if err := json.Unmarshal(writes, &committed); err != nil || committed.Book.Open == nil {
			return "", errors.New("invalid ATLAS workbook write")
		}
	}
	return adoptionRefusal(committed.Book.Drafts[e.Job], e), nil
}
