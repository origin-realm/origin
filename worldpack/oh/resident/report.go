package resident

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/worldpack/oh"
)

const (
	CounterCheck = "counter.check/v1"
	CounterRelay = "counter.relay/v1"
)

func KnownContract(contract string) bool {
	return contract == "" || contract == CounterCheck || contract == CounterRelay
}

// QuestionContract returns the optional validator contract stored in the
// handoff question. A two-part marker is an older, untyped external report.
func QuestionContract(q oh.Question) (string, error) {
	switch {
	case IsQuestion(q) && len(q.Check) == 2:
		return "", nil
	case IsQuestion(q) && len(q.Check) == 3 && q.Check[2] != "" && KnownContract(q.Check[2]):
		return q.Check[2], nil
	default:
		return "", errors.New("The resident question lacks a clear original fingerprint or external verification contract")
	}
}

// CheckReport checks an external report against its selected contract. A
// generic report is opaque JSON, not a particular validator's result format.
func CheckReport(stdout []byte, exit int, approved bool, contract string) error {
	if exit < 0 || !JSONObject(stdout) {
		return errors.New("Verification requires an exit code and stdout containing exactly one UTF-8 JSON object")
	}
	if !KnownContract(contract) {
		return fmt.Errorf("Unknown external verification contract %q", contract)
	}
	if approved && exit != 0 {
		return errors.New("Do not approve a nonzero verifier exit code. Record the actual result with --reject")
	}
	if !approved || contract == "" {
		return nil
	}

	accepted, verdict, err := counterOutcome(stdout)
	if err != nil {
		return err
	}
	proved := accepted && (verdict == "halts" || verdict == "nonhalts" ||
		contract == CounterCheck && verdict == "rule")
	if !proved {
		return fmt.Errorf("%s: exit code 0 does not establish the proof. Require accepted:true and the verdict for this contract. Recheck with resident extract --kind original, or use --reject to record the verdict", contract)
	}
	return nil
}

func counterOutcome(stdout []byte) (bool, string, error) {
	decoder := json.NewDecoder(bytes.NewReader(bytes.TrimPrefix(stdout, []byte{0xef, 0xbb, 0xbf})))
	if _, err := decoder.Token(); err != nil {
		return false, "", err
	}
	fields := make(map[string]json.RawMessage, 2)
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return false, "", err
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return false, "", err
		}
		name, ok := key.(string)
		if !ok || (name != "accepted" && name != "verdict") {
			continue
		}
		if _, seen := fields[name]; seen {
			return false, "", fmt.Errorf("The %s field occurs more than once in stdout; do not approve on this basis. Recheck or use --reject", name)
		}
		fields[name] = value
	}
	var verdict string
	// Invalid, absent and null verdicts all fall outside the allowed set.
	_ = json.Unmarshal(fields["verdict"], &verdict)
	return bytes.Equal(fields["accepted"], []byte("true")), verdict, nil
}
