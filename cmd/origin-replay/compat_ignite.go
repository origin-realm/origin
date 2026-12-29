package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
)

const igniteBookV1 = "genesis-ignite/v1"

func looksLikeIgnite(row map[string]json.RawMessage) bool {
	if row["v"] != nil || row["version"] != nil || row["schema"] != nil || row["seal"] != nil || row["decree"] != nil {
		return false
	}
	var kind string
	var start map[string]json.RawMessage
	return json.Unmarshal(row["kind"], &kind) == nil && kind == "genesis" &&
		json.Unmarshal(row["start"], &start) == nil && start["worldpackage_pin"] != nil && start["deeds"] != nil
}

// A version-matched native runner owns the package, proof, and resident
// rules. Compat recognizes the book's envelope, not the meaning of its records.
func (o compatOptions) readIgniteBook(dir string, r *compatReport) ([]string, error) {
	copyPath := filepath.Join(dir, "legacy-ignite.jsonl")
	seal, err := copyFile(o.source, copyPath)
	if err != nil {
		return nil, err
	}
	r.JournalConversion = unchanged(seal)
	records := 0
	_, err = readAuxLines(copyPath, func(raw []byte) error {
		var row map[string]json.RawMessage
		if err := json.Unmarshal(raw, &row); err != nil {
			return err
		}
		var kind string
		if err := json.Unmarshal(row["kind"], &kind); err != nil {
			return errors.New("expected a Genesis Ignite record kind")
		}
		if records == 0 {
			if !looksLikeIgnite(row) {
				return errors.New("expected the Genesis Ignite first-light record")
			}
			var start struct {
				Version int    `json:"version"`
				Pin     string `json:"worldpackage_pin"`
			}
			if err := json.Unmarshal(row["start"], &start); err != nil {
				return err
			}
			if start.Version != 1 {
				return fmt.Errorf("unsupported Genesis Ignite start.version %d (this reader recognizes version 1)", start.Version)
			}
			if !isCanonicalSHA256(start.Pin) {
				return errors.New("invalid Genesis Ignite worldpackage_pin")
			}
			r.Formats[igniteBookV1] = 0
		} else {
			var body string
			switch kind {
			case "offline", "reserve":
				body = "call"
			case "usage":
				body = "result"
			case "hour":
				body = "hour"
			case "stop":
				body = "stop"
			default:
				return fmt.Errorf("unexpected Genesis Ignite record kind %q", kind)
			}
			if row[body] == nil || string(row[body]) == "null" || row["start"] != nil ||
				row["v"] != nil || row["version"] != nil || row["schema"] != nil {
				return fmt.Errorf("expected a Genesis Ignite %s record with %s data", kind, body)
			}
		}
		records++
		return nil
	})
	if err != nil {
		return nil, err
	}
	r.Formats[igniteBookV1] = records
	r.Checks = append(r.Checks, "Genesis Ignite version 1 and journal record framing")
	r.Limitations = append(r.Limitations, "identified only: the world package, saved proof and resident decisions need legacy native replay")
	r.Next = "This release does not provide replay for " + igniteBookV1 + ". " +
		"Use a version-matched native runner with the original rules, world package, and any saved replay proof. " +
		"Keep the original installation unchanged; if making a copy, preserve its original filenames."
	if o.out != "" || o.check != "" || o.steps != 0 || o.world != "" || o.events != "" || o.aion != "" || o.resident != "" || o.moments != "" {
		return nil, errors.New("Genesis Ignite identification only; this command cannot convert or verify a copy of its installation")
	}
	return nil, nil
}
