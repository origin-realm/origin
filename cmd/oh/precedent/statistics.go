package precedent

import (
	"encoding/json"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"
)

// exactObject rejects duplicate, missing and unrecognized keys. Unlike a
// struct unmarshal, it cannot silently accept aliases or replaced values.
func exactObject(raw string, maxBytes int, keys ...string) map[string]json.RawMessage {
	if len(raw) > maxBytes || !utf8.ValidString(raw) {
		return nil
	}
	d := json.NewDecoder(strings.NewReader(raw))
	if start, err := d.Token(); err != nil || start != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage, len(keys))
	for d.More() {
		if len(fields) >= len(keys) {
			return nil
		}
		token, err := d.Token()
		key, ok := token.(string)
		if err != nil || !ok || fields[key] != nil {
			return nil
		}
		var value json.RawMessage
		if err := d.Decode(&value); err != nil {
			return nil
		}
		fields[key] = value
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return nil
	}
	if _, err := d.Token(); err != io.EOF {
		return nil
	}
	for _, key := range keys {
		if fields[key] == nil {
			return nil
		}
	}
	return fields
}

// This recognizes the bounded legacy run-summary format, not arbitrary JSON
// that happens to carry a machine name or any format the checker rejects.
func statisticsMachine(raw string) (string, bool) {
	f := exactObject(raw, 4096, "machine", "initialArtifact", "fixedProgram", "phase", "halted",
		"initialActiveRules", "initialBoardEntries", "initialSeconds", "segments", "boardSwitchRounds", "seconds", "ruleCount")
	machine, ok := jsonString(f["machine"])
	if !ok || !validMachine(machine) {
		return "", false
	}
	for _, key := range []string{"initialArtifact", "fixedProgram", "halted"} {
		if value := string(f[key]); value != "true" && value != "false" {
			return "", false
		}
	}
	for _, key := range []string{"initialActiveRules", "initialBoardEntries", "boardSwitchRounds", "ruleCount"} {
		if !boundedCount(f[key]) {
			return "", false
		}
	}
	for _, key := range []string{"initialSeconds", "seconds"} {
		seconds, err := strconv.ParseFloat(string(f[key]), 64)
		if err != nil || seconds < 0 || seconds > 1_000_000 {
			return "", false
		}
	}
	phase, ok := jsonString(f["phase"])
	if !ok || phase != "" && !legacyPhase(phase) {
		return "", false
	}
	var segments [][]json.RawMessage
	if json.Unmarshal(f["segments"], &segments) != nil || len(segments) == 0 || len(segments) > 5 {
		return "", false
	}
	used := make(map[string]bool, len(segments))
	for _, segment := range segments {
		if len(segment) != 3 {
			return "", false
		}
		name, ok := jsonString(segment[0])
		if !ok || !legacyPhase(name) || used[name] || !boundedCount(segment[1]) || !boundedCount(segment[2]) {
			return "", false
		}
		used[name] = true
	}
	return machine, true
}

func boundedCount(raw json.RawMessage) bool {
	value, err := strconv.ParseUint(string(raw), 10, 32)
	return err == nil && value <= 1_000_000_000
}

func legacyPhase(name string) bool {
	switch name {
	case "cycling", "doubling", "single-symbol-induction", "single-symbol-two-cells", "multi-symbol-induction":
		return true
	}
	return false
}
