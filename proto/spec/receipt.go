package spec

import "sort"

// InscriptionReceipt is the narrow contract between CHRONOS and authoritative
// state. It says what the stone actually carved; it is not a caller's proposed
// event and it contains only what state needs to judge a write.
type InscriptionReceipt struct {
	EventID        EventID        `json:"event_id"`
	LedgerPosition LedgerPosition `json:"ledger_position"`
	RunID          RunID          `json:"run_id"`
	ContentHash    Hash           `json:"content_hash"`
	WorldTime      WorldMoment    `json:"world_time"`
	Wrote          []string       `json:"wrote"`
	DeedHash       Hash           `json:"deed_hash"`
	ReceiptHash    Hash           `json:"receipt_hash"`
}

// SealInscriptionReceipt owns, orders, and seals a receipt. CHRONOS calls this
// only after a deed has been assigned its stone-owned position.
func SealInscriptionReceipt(receipt InscriptionReceipt) (InscriptionReceipt, error) {
	receipt.ReceiptHash = ""
	ordered, err := canonicalReceiptWrites(receipt.Wrote)
	if err != nil {
		return InscriptionReceipt{}, err
	}
	receipt.Wrote = ordered
	digest, err := receiptDigest(receipt)
	if err != nil {
		return InscriptionReceipt{}, err
	}
	receipt.ReceiptHash = digest
	// The write set is already owned and validated, and the seal was just computed.
	if err := receipt.sanctifyFields(); err != nil {
		return InscriptionReceipt{}, err
	}
	return receipt, nil
}

// Sanctify verifies both the receipt's fields and the seal binding them.
func (r InscriptionReceipt) Sanctify() error {
	if err := r.sanctifyFields(); err != nil {
		return err
	}
	ordered, err := canonicalReceiptWrites(r.Wrote)
	if err != nil {
		return err
	}
	if !sameText(r.Wrote, ordered) {
		return errReceipt("write set is not canonical and ordered")
	}
	expected, err := receiptDigest(r)
	if err != nil {
		return err
	}
	if r.ReceiptHash != expected {
		return errReceipt("hash does not seal its inscription fields")
	}
	return nil
}

func (r InscriptionReceipt) sanctifyFields() error {
	if r.EventID == "" || r.RunID == "" || r.LedgerPosition == 0 {
		return errReceipt("lacks an event, run, or ledger position")
	}
	if err := sanctifyHash("receipt content hash", r.ContentHash); err != nil {
		return err
	}
	if err := sanctifyHash("receipt deed hash", r.DeedHash); err != nil {
		return err
	}
	if err := sanctifyHash("receipt hash", r.ReceiptHash); err != nil {
		return err
	}
	return nil
}

type receiptError string

func (e receiptError) Error() string  { return "inscription receipt " + string(e) }
func errReceipt(message string) error { return receiptError(message) }

func canonicalReceiptWrites(paths []string) ([]string, error) {
	ordered := append([]string(nil), paths...)
	for _, path := range ordered {
		canonical, err := CanonicalAddress(path)
		if err != nil || canonical != path {
			return nil, errReceipt("bears a non-canonical write address")
		}
	}
	sort.Strings(ordered)
	for index, path := range ordered {
		if index > 0 && ordered[index-1] == path {
			return nil, errReceipt("write set is duplicated or unordered")
		}
	}
	return ordered, nil
}

func receiptDigest(receipt InscriptionReceipt) (Hash, error) {
	receipt.ReceiptHash = ""
	return CanonicalDigest(receipt)
}

func sameText(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
