package precedent

import (
	"errors"

	counterprecedent "github.com/origin-realm/origin/lab00/counter/precedent"
	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

func checkedRule(d resident.Detail, target string) (Hint, bool) {
	if !currentReceipt(d) || !d.Receipt.Approved || d.Receipt.Exit != 0 || !acceptedRule(d.Stdout) {
		return Hint{}, false
	}
	return transferRule(d, target, d.ReceiptRef, false)
}

func acceptedRule(output string) bool {
	f := exactObject(output, 256, "accepted", "verdict")
	return string(f["accepted"]) == "true" && sameString(f["verdict"], "rule")
}

func transferRule(d resident.Detail, target string, receipt oh.Ref, allowPair bool) (Hint, bool) {
	source, ok := ruleMachine(d)
	if !ok || source == target {
		return Hint{}, false
	}
	rule := []byte(d.Body)
	hint, err := counterprecedent.Transfer(source, rule, target)
	if allowPair && errors.Is(err, counterprecedent.ErrSource) {
		hint, err = counterprecedent.TransferPair(source, rule, target)
	}
	if err != nil {
		return Hint{}, false
	}
	return Hint{
		Kind:         "counter-checked-rule-method",
		Task:         d.Task.Task,
		Ticket:       d.Task.Ticket,
		Receipt:      receipt,
		Conditions:   hint.Conditions,
		Construction: hint.Construction,
		Boundary:     hint.Boundary,
	}, true
}

func ruleMachine(d resident.Detail) (string, bool) {
	if resident.IsProblemRule(d.Task.Question) {
		// A discovered rule can only carry the machine named by its original
		// problem, not a different machine suggested by the submitted body.
		return receivingMachine(d)
	}
	if machine, ok := targetMachine(d.Original); ok {
		return machine, true
	}
	if d.Submission.Body == d.OriginalRef {
		// Some old shared originals are themselves the submitted proof. Use
		// exactly those bytes; Transfer checks their bound machine and proof.
		f := exactObject(d.Original, 16<<10, "machine", "macros", "shapes", "entry")
		machine, ok := jsonString(f["machine"])
		return machine, ok && validMachine(machine)
	}
	if len(d.Task.Question.Check) == 2 {
		f := exactObject(d.Original, 512, "machine")
		machine, ok := jsonString(f["machine"])
		return machine, ok && validMachine(machine)
	}
	return "", false
}
