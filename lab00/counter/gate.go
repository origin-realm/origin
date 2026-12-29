package counter

// The ledger gate: one deterministic check per machine and stage. The name is
// written into the question, so a certificate accepted for one machine or
// stage is refused everywhere else, both when recorded and on offline replay.

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

const (
	gatePrefix = "0x00-counter/v1/"
	// StageRule admits one proven rule reached from the start configuration.
	StageRule = "rule"
	// StageDone admits only a proof that the machine never halts.
	StageDone = "done"
)

// Judge turns certificate bytes into a decision, like Check.
type Judge = func([]byte) ([]byte, error)

// GateName locks "which machine, which stage, non-halting only".
func GateName(machine, stage string) string { return gatePrefix + stage + "/" + machine }

// Gate returns the check registered under GateName(machine, stage). Its result
// is the judge's own line, byte for byte. A line that does not settle this
// question comes back with an error, so the ledger cannot record it as passed.
func Gate(machine, stage string, judge Judge) Judge {
	want := map[string]string{StageRule: "rule", StageDone: "nonhalts"}[stage]
	return func(input []byte) ([]byte, error) {
		line, err := judge(input)
		if err != nil {
			return line, err
		}
		var verdict struct {
			Accepted bool   `json:"accepted"`
			Verdict  string `json:"verdict"`
		}
		if json.Unmarshal(line, &verdict) != nil || !verdict.Accepted || want == "" || verdict.Verdict != want {
			return line, errors.New("certificate does not settle this question")
		}
		var certificate struct {
			Machine string `json:"machine"`
		}
		if json.Unmarshal(input, &certificate) != nil || certificate.Machine != machine {
			return line, errors.New("certificate is for another machine")
		}
		return line, nil
	}
}

// Registry rebuilds the checks a ledger directory needs from the questions it
// holds, so that an offline copy replays without the house.
// A non-empty swap gates every question as that other machine instead, which a
// recorded volume must then fail to replay.
func Registry(ledger string, judge Judge, swap string) map[string]Judge {
	checks := map[string]Judge{}
	names, _ := filepath.Glob(filepath.Join(ledger, "materials", "*"))
	for _, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil || !bytes.Contains(raw, []byte(gatePrefix)) {
			continue
		}
		var entry struct {
			Question *struct {
				Checker string `json:"checker"`
			} `json:"question"`
		}
		if json.Unmarshal(raw, &entry) != nil || entry.Question == nil {
			continue
		}
		rest, ok := strings.CutPrefix(entry.Question.Checker, gatePrefix)
		if stage, machine, found := strings.Cut(rest, "/"); ok && found {
			if swap != "" {
				machine = swap
			}
			checks[entry.Question.Checker] = Gate(machine, stage, judge)
		}
	}
	return checks
}
