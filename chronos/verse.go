package chronos

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"

	"github.com/origin-realm/origin"
	"github.com/origin-realm/origin/proto/spec"
)

// readJournalRecord reports whether the restored values already reproduced
// the exact input bytes without any application-supplied types.
func readJournalRecord(scripture []byte) (ledgerRecord, bool, error) {
	if record, exact := readExactRecord(scripture); exact {
		return record, true, nil
	}
	decree, will, deed, err := summonRecord(scripture)
	return ledgerRecord{Decree: decree, Will: will, Aion: deed}, false, err
}

// The writer's usual spelling can be checked with one typed decode and
// an exact re-encoding. A repeated key (even an escaped alias) cannot
// survive that round trip through a struct or map. The one opaque field,
// Payload, must still be walked separately. Non-identical spellings, old
// envelopes and registered forms use the full reader with the original
// raw component bytes. Both inscription and reopen take this same path.
func readExactRecord(scripture []byte) (ledgerRecord, bool) {
	var r ledgerRecord
	if !bytes.HasPrefix(scripture, []byte(`{"v":2,`)) &&
		!bytes.HasPrefix(scripture, []byte(`{"v":3,`)) && !bytes.HasPrefix(scripture, []byte(`{"v":4,`)) {
		return r, false
	}
	if decodeJournalJSON(scripture, &r) != nil {
		return r, false
	}
	switch r.Version {
	case historicalLedgerVersion, ledgerVersion:
		if r.Aion != nil || r.Decree == nil || r.Decree.Seal == "" {
			return r, false
		}
		for i := range r.Decree.Deltas {
			delta := &r.Decree.Deltas[i]
			if _, registered := seekForm(delta.Component); registered {
				return r, false
			}
			delta.Before = restoreLegacyNumbers(delta.Before)
			delta.After = restoreLegacyNumbers(delta.After)
		}
		if r.Will != nil {
			restoreLegacyNumbers(r.Will.Substance)
		}
	case aionLedgerVersion:
		if r.Aion == nil || r.Will != nil || r.Decree != nil || refuseDuplicateJSONKeys(r.Aion.Event.Payload) != nil {
			return r, false
		}
	default:
		return r, false
	}
	again, err := json.Marshal(r)
	return r, err == nil && bytes.Equal(scripture, again)
}

// Check the complete envelope, not just the payload: even valid payloads
// may exceed the JSON nesting limit once wrapped. The receipt seals the
// canonical content, independent of whitespace or object key order.
func checkAionVerse(scripture []byte, want spec.Hash) error {
	record, _, err := readJournalRecord(scripture)
	if err != nil {
		return err
	}
	if record.Aion == nil {
		return errors.New("expected an aion verse")
	}
	got, err := spec.CanonicalDigest(*record.Aion)
	if err != nil {
		return err
	}
	if got != want {
		return errors.New("restored deed differs from its receipt")
	}
	return nil
}

// A component decoder can fail, return something the ledger cannot own,
// or silently drop fields. None of these failures may reach the journal.
func prepareLegacyVerse(will *origin.Will, decree *origin.Decree) (_ []byte, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("panic rendering or restoring a legacy component")
		}
	}()
	record := ledgerRecord{Version: ledgerVersion, Will: will, Decree: decree}
	scripture, err := json.Marshal(record)
	if err != nil {
		return nil, err
	}
	if err := admitVerseMeasure(scripture, "decree", string(decree.Seal)); err != nil {
		return nil, err
	}
	raised, exact, err := readJournalRecord(scripture)
	if err != nil {
		return nil, err
	}
	back, petition := raised.Decree, raised.Will
	if back == nil || back.Seal != decree.Seal {
		return nil, errors.New("decree seal changed during JSON encoding; use UTF-8")
	}
	if err := spec.RefuseNonScalarJSON(scripture); err != nil {
		return nil, err
	}
	if back.WillSigil != decree.WillSigil || back.Petitioner != decree.Petitioner ||
		back.Verb != decree.Verb || back.Canon != decree.Canon || !slices.Equal(back.Subjects, decree.Subjects) ||
		!slices.Equal(back.Ancestry, decree.Ancestry) {
		return nil, errors.New("decree text changed during JSON encoding; use UTF-8")
	}
	if will != nil && (petition == nil || petition.Sigil != will.Sigil ||
		petition.Petitioner != will.Petitioner || petition.Verb != will.Verb ||
		!slices.Equal(petition.Targets, will.Targets)) {
		return nil, errors.New("petition text changed during JSON encoding; use UTF-8")
	}
	if !back.Enacted.Equal(decree.Enacted) || will != nil && !petition.SubmittedAt.Equal(will.SubmittedAt) {
		return nil, errors.New("legacy timestamp changed during JSON encoding; use UTC or a whole-minute zone offset")
	}
	for i, delta := range back.Deltas {
		if delta.Component != decree.Deltas[i].Component || delta.Subject != decree.Deltas[i].Subject {
			return nil, fmt.Errorf("delta %d changed during JSON encoding; use UTF-8", i+1)
		}
	}
	if exact {
		// The complete restored JSON was already compared byte for byte;
		// only a registered decoder can introduce a non-copyable value.
		return scripture, nil
	}
	back, err = ownedLegacyDecree(back, true, true)
	if err != nil {
		return nil, err
	}
	restored, err := json.Marshal(ledgerRecord{Version: ledgerVersion, Will: petition, Decree: back})
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(scripture, restored) && !sameLegacyJSON(scripture, restored) {
		return nil, fmt.Errorf("restored values differ from the proposed verse for %s", decree.Seal)
	}
	return scripture, nil
}

// Struct fields need not arrive in map order, and a legacy float may read
// 1e2 as 100. Compare those spellings without rounding either to float64.
func sameLegacyJSON(a, b []byte) bool {
	var x, y any
	if decodeJournalJSON(a, &x) != nil || decodeJournalJSON(b, &y) != nil {
		return false
	}
	return sameLegacyValue(x, y)
}

func sameLegacyValue(a, b any) bool {
	switch x := a.(type) {
	case map[string]any:
		y, ok := b.(map[string]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for k, v := range x {
			if other, ok := y[k]; !ok || !sameLegacyValue(v, other) {
				return false
			}
		}
		return true
	case []any:
		y, ok := b.([]any)
		if !ok || len(x) != len(y) {
			return false
		}
		for i, v := range x {
			if !sameLegacyValue(v, y[i]) {
				return false
			}
		}
		return true
	case json.Number:
		y, ok := b.(json.Number)
		if !ok || x == y {
			return ok
		}
		left, lok := new(big.Rat).SetString(string(x))
		right, rok := new(big.Rat).SetString(string(y))
		return lok && rok && left.Cmp(right) == 0
	default:
		return a == b
	}
}
