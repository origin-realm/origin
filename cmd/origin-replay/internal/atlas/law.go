package atlas

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/origin-realm/origin/genesis"
	"github.com/origin-realm/origin/proto/spec"
)

type workbook struct {
	Open    map[spec.SelfID]WorkerEvent `json:"open"`
	Receipt *Input                      `json:"receipt,omitempty"`
	Check   *Input                      `json:"check,omitempty"`
	Started []string                    `json:"started,omitempty"`
	Drafts  map[string]draft            `json:"drafts,omitempty"`
}

// Keep only launch identities after closing a seat, not its worker evidence.
// This set is bounded by the world window and is never cleared on a receipt.
func inscribe(iv genesis.LawInvocation, writers genesis.ReadWriters) (genesis.LawImplementationResult, error) {
	input, err := ReadInput(iv.Prayer)
	if err != nil || iv.Prayer.Origin != spec.OriginResidentWill || iv.Subject.SelfID != Standing(input.Action) {
		return deny("declared ATLAS standing and narrow evidence")
	}
	raw, err := spec.CanonicalOwnedBytes(iv.Reads[recordPath])
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	var book workbook
	if err := json.Unmarshal(raw, &book); err != nil || book.Open == nil {
		return genesis.LawImplementationResult{}, errors.New("invalid ATLAS workbook")
	}
	prior, _ := writers.ReadWriter(recordPath)
	linked := slices.Contains(iv.Prayer.CausalParents, prior)

	switch input.Action {
	case Commissioned, DraftReturned, DraftRedirected, DraftWithdrawn, DraftExpired, DraftAdopted:
		if err := book.decideDraft(*input.Desk, iv.Law.Implementation == legacyBinding); err != nil {
			return genesis.LawImplementationResult{}, err
		}
	case ProcessStarted:
		if slices.Contains(book.Started, input.Worker.Attempt) || input.Start != "" {
			// The bridge can also cite an older acknowledged start that
			// predated the workbook's durable start identities. A proposal
			// citing a prior start never grants another one.
			return deny("one start per permit")
		}
		if _, busy := book.Open[input.Seat]; busy {
			return deny("one unfinished attempt per worker seat")
		}
		for _, start := range book.Open {
			if start.Attempt == input.Worker.Attempt {
				return deny("one start per attempt")
			}
		}
		if input.TrackStart {
			book.Started = append(book.Started, input.Worker.Attempt)
		}
		book.Open[input.Seat] = *input.Worker
	case WorkAbandoned:
		start, open := book.Open[input.Seat]
		if !open || !start.SameAttempt(*input.Worker) || !slices.Contains(iv.Prayer.CausalParents, input.Start) {
			return deny("only the active matching start can be marked lost")
		}
		observed, err := spec.CanonicalDigest(start)
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		supplied, err := spec.CanonicalDigest(*input.Worker)
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		if observed != supplied {
			return deny("only the exact recorded start can be marked lost")
		}
		if !slices.Contains(book.Started, start.Attempt) {
			book.Started = append(book.Started, start.Attempt)
		}
		book.rejectDelivery(&start)
		delete(book.Open, input.Seat)
	case ReceiptRecorded:
		if input.Worker.Delivery {
			if start, open := book.Open[input.Seat]; !open || !start.SameAttempt(*input.Worker) {
				return deny("a delivery receipt needs its acknowledged start")
			}
		}
		for seat, start := range book.Open {
			if (seat == input.Seat || start.Attempt == input.Worker.Attempt) &&
				(seat != input.Seat || !start.SameAttempt(*input.Worker)) {
				return deny("receipt belongs to the exact worker attempt")
			}
		}
		delete(book.Open, input.Seat)
		if !input.Worker.Receipt.Successful() {
			book.rejectDelivery(input.Worker)
		}
		book.Receipt = &input
	case WorkReturned:
		receipt := book.Receipt
		if receipt == nil || receipt.Seat != input.Seat || !linked ||
			!receipt.Worker.Receipt.Successful() || !input.Worker.Receipt.Successful() {
			return deny("a matching successful worker receipt is required")
		}
		recorded, err := spec.CanonicalDigest(*receipt.Worker)
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		proposed, err := spec.CanonicalDigest(*input.Worker)
		if err != nil {
			return genesis.LawImplementationResult{}, err
		}
		if recorded != proposed {
			return deny("the return must bind the exact worker receipt")
		}
		book.noteDelivery(input.Worker)
		book.Receipt = nil
	case CheckRequested:
		if book.Check != nil || !slices.Contains(iv.Prayer.CausalParents, input.Denial) {
			return deny("a single check of a committed denial")
		}
		book.Check = &input
	case CheckRecorded:
		if book.Check == nil || !linked || book.Check.Attempt != input.Attempt ||
			book.Check.Denial != input.Denial || book.Check.At != input.At {
			return deny("check refers to the exact committed request")
		}
		book.Check = nil
	}
	rendered, err := json.Marshal(book)
	if err != nil {
		return genesis.LawImplementationResult{}, err
	}
	return genesis.LawImplementationResult{Values: map[string]any{recordPath: json.RawMessage(rendered)}}, nil
}

func deny(guard string) (genesis.LawImplementationResult, error) {
	return genesis.LawImplementationResult{}, refuse(guard)
}

func refuse(guard string) error { return genesis.Refuse(genesis.DenialPreconditionUnsatisfied, guard) }
