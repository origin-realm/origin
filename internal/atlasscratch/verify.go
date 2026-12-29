// Package atlasscratch verifies the archived atlas.scratch/1 observation
// journal. It proves the recorded chain, not an ORIGIN world-law verdict.
// It retains the version 1 writer's Python JSON encoding rules for
// compatibility with existing journals.
package atlasscratch

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const lineLimit = 4 << 20

type record struct {
	kind, observed string
	data           map[string]any
}

// Verify reads canonical Python-JSON rows, in order, without changing input.
// The count is the accepted prefix; a non-nil error means the entire journal
// is refused. No private row values are included in errors.
func Verify(input io.Reader) (int, error) {
	reader := bufio.NewReaderSize(input, lineLimit+1)
	seen := map[string]record{}
	receipted := map[string]bool{}
	previous := strings.Repeat("0", 64)
	count := 0
	for {
		line, err := reader.ReadSlice('\n')
		if err == io.EOF && len(line) == 0 {
			break
		}
		if err == bufio.ErrBufferFull {
			return count, failure(count+1, "row exceeds 4 MiB")
		}
		if err == io.EOF {
			return count, failure(count+1, "missing closing newline; restore a complete copy")
		}
		if err != nil {
			return count, fmt.Errorf("atlas.scratch/1 row %d: read failed: %w", count+1, err)
		}
		if !utf8.Valid(line) {
			return count, failure(count+1, "invalid UTF-8")
		}
		value, err := parse(line[:len(line)-1])
		if err != nil {
			return count, failure(count+1, "invalid JSON or duplicate object key")
		}
		row, ok := value.(map[string]any)
		if !ok {
			return count, failure(count+1, "expected an object")
		}
		if err := verifyRow(row, line, count+1, previous, seen, receipted); err != nil {
			return count, failure(count+1, err.Error())
		}
		previous = row["hash"].(string)
		count++
	}
	if count == 0 {
		return 0, failure(0, "empty journal")
	}
	return count, nil
}

func failure(tick int, text string) error {
	return fmt.Errorf("atlas.scratch/1 row %d: %s", tick, text)
}

func verifyRow(row map[string]any, line []byte, tick int, previous string, seen map[string]record, receipted map[string]bool) error {
	if row["schema"] != "atlas.scratch/1" || row["world"] != "atlas" {
		return errors.New("wrong schema or world")
	}
	if n, ok := row["tick"].(json.Number); !ok || string(n) != strconv.Itoa(tick) || row["prev_hash"] != previous {
		return errors.New("broken tick sequence or previous-hash link")
	}
	seal, ok := row["hash"].(string)
	if !ok {
		return errors.New("missing row hash")
	}
	delete(row, "hash")
	body, err := canonical(row)
	row["hash"] = seal
	if err != nil {
		return errors.New("row cannot be represented as canonical Python JSON")
	}
	digest := sha256.Sum256(body)
	if hex.EncodeToString(digest[:]) != seal {
		return errors.New("row hash mismatch")
	}
	full, err := canonical(row)
	if err != nil || !bytes.Equal(line, append(full, '\n')) {
		return errors.New("noncanonical JSON; source must retain original canonical bytes")
	}
	event, eventOK := row["event_id"].(string)
	kind, kindOK := row["kind"].(string)
	observed, observedOK := row["observed_at"].(string)
	if !eventOK || !kindOK || !observedOK {
		return errors.New("missing event identity, kind or observation time")
	}
	if _, exists := seen[event]; exists {
		return errors.New("duplicate event identity")
	}
	parents, ok := stringList(row["parents"])
	if !ok {
		return errors.New("parents must be an array of event identities")
	}
	parentSet := map[string]bool{}
	for _, parent := range parents {
		if _, exists := seen[parent]; !exists || parentSet[parent] {
			return errors.New("unknown or repeated causal parent")
		}
		parentSet[parent] = true
	}
	if !zonedTime(observed) {
		return errors.New("observation time must have an ISO timestamp and timezone")
	}
	dataValue, hasData := row["data"]
	sourceValue, hasSource := row["source"]
	if !hasData || !hasSource {
		return errors.New("missing data or source")
	}
	data, _ := dataValue.(map[string]any)
	source, _ := sourceValue.(map[string]any)
	if kind == "dispatch.observed" || kind == "worker.receipt" || kind == "worker.started_observed" {
		if len(parents) != 1 || data == nil {
			return errors.New("observation needs one same-job parent")
		}
		parent := seen[parents[0]]
		job, jobOK := data["job_id"].(string)
		if !jobOK || parent.data == nil || parent.data["job_id"] != job {
			return errors.New("parent belongs to another job")
		}
		expected := "dispatch.declared"
		if kind == "worker.started_observed" {
			expected = "dispatch.observed"
		}
		if parent.kind != expected {
			return errors.New("wrong parent type")
		}
		if kind == "worker.receipt" {
			receipted[job] = true
		}
	}
	if kind == "worker.started_observed" {
		if err := verifyProcess(source, data, observed); err != nil {
			return err
		}
	}
	if kind == "presence.sample" {
		if data == nil || source == nil {
			return errors.New("presence lacks source or data")
		}
		starts, ok := stringList(data["start_ids"])
		if !ok || !equal(parents, starts) {
			return errors.New("presence and causal parents differ")
		}
		confirmed, ok := source["confirmed"].([]any)
		if !ok || len(confirmed) != len(parents) || (len(parents) > 0 && truthy(source["error"])) {
			return errors.New("presence lacks a healthy process observation")
		}
		for i, parent := range parents {
			start := seen[parent]
			job, _ := start.data["job_id"].(string)
			if start.kind != "worker.started_observed" || receipted[job] {
				return errors.New("presence without a live recorded start, or after a receipt")
			}
			expect := map[string]any{"start_id": parent, "pid": start.data["pid"], "created_at": start.data["started_at"]}
			if !equal(confirmed[i], expect) {
				return errors.New("presence changed process identity")
			}
			if start.observed > observed {
				return errors.New("presence predates start")
			}
		}
	}
	seen[event] = record{kind: kind, observed: observed, data: data}
	return nil
}

func verifyProcess(source, data map[string]any, observed string) error {
	chain, ok := source["chain"].([]any)
	if !ok || len(chain) < 2 {
		return errors.New("worker start lacks a process ancestry chain")
	}
	processes := make([]map[string]any, len(chain))
	for i, raw := range chain {
		p, ok := raw.(map[string]any)
		if !ok {
			return errors.New("invalid process ancestry")
		}
		processes[i] = p
	}
	child, root := processes[0], processes[len(processes)-1]
	rootImage, _ := root["image"].(string)
	if (child["image"] != "codex.exe" && child["image"] != "devin.exe") || !strings.HasPrefix(rootImage, "python") {
		return errors.New("not a recorded worker child and dispatcher")
	}
	if !equal(child["pid"], data["pid"]) || !equal(child["created_at"], data["started_at"]) {
		return errors.New("worker process identity differs from start")
	}
	if !equal(root["pid"], source["pid"]) || !equal(root["created_at"], source["created_at"]) {
		return errors.New("worker ancestry names a different dispatcher")
	}
	for i, p := range processes {
		if i > 0 && i < len(processes)-1 && p["image"] != "cmd.exe" && p["image"] != "node.exe" {
			return errors.New("unknown process-chain wrapper")
		}
		if i == 0 {
			continue
		}
		before := processes[i-1]
		at, atOK := p["created_at"].(string)
		beforeAt, beforeOK := before["created_at"].(string)
		if !atOK || !beforeOK || !equal(before["parent"], p["pid"]) || at > beforeAt || beforeAt > observed {
			return errors.New("broken process link or inconsistent creation time")
		}
	}
	return nil
}

func zonedTime(value string) bool {
	if _, err := time.Parse(time.RFC3339Nano, value); err != nil {
		return false
	}
	if strings.HasSuffix(value, "Z") {
		return true
	}
	if len(value) < 6 {
		return false
	}
	offset := value[len(value)-6:]
	hour, hErr := strconv.Atoi(offset[1:3])
	minute, mErr := strconv.Atoi(offset[4:])
	return (offset[0] == '+' || offset[0] == '-') && offset[3] == ':' && hErr == nil && mErr == nil && hour < 24 && minute < 60
}

func stringList(value any) ([]string, bool) {
	raw, ok := value.([]any)
	if !ok {
		return nil, false
	}
	list := make([]string, len(raw))
	for i, value := range raw {
		list[i], ok = value.(string)
		if !ok {
			return nil, false
		}
	}
	return list, true
}

func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case []any:
		return len(v) != 0
	case map[string]any:
		return len(v) != 0
	case json.Number:
		f, err := v.Float64()
		return err != nil || f != 0
	default:
		return true
	}
}

func equal(a, b any) bool {
	left, lerr := canonical(a)
	right, rerr := canonical(b)
	return lerr == nil && rerr == nil && bytes.Equal(left, right)
}
