package chronos

// The ordinary reader does not negotiate old dialects. Only this explicit
// import path knows them. The resulting file must pass the ordinary reader.

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/origin-realm/origin/proto/spec"
)

// JournalConversion describes the *input* dialects, including mixed journals.
// Positions in Notes are physical lines in both files (one in, one out).
type JournalConversion struct {
	Converter     string           `json:"converter"`
	SourceBytes   int64            `json:"source_bytes"`
	SourceSHA256  spec.Hash        `json:"source_sha256"`
	JournalBytes  int64            `json:"journal_bytes"`
	JournalSHA256 spec.Hash        `json:"journal_sha256"`
	Formats       map[string]int   `json:"formats"`
	Notes         []ConversionNote `json:"losses"`
}

type ConversionNote struct {
	Line   int    `json:"line"`
	Field  string `json:"field"`
	Reason string `json:"reason"`
	// Timing records the exact old scheduling columns, not reconstructed work.
	Timing map[string]int64 `json:"timing,omitempty"`
}

// ErrInlineDraw reports a validated old draw which cannot be represented
// without inventing an event. No projected journal is published.
var ErrInlineDraw = errors.New("historical inline draws have no independent event; keep the original journal")

// TranscribeJournal writes a new, exclusively created journal in a caller's
// private staging directory. The input is owned read-only, never repaired.
// The returned ledger proves storage admission, NOT world execution. A caller
// must retain the receipt, surface all losses and check the original law.
func TranscribeJournal(source, destination string) (stone *Ledger, report JournalConversion, err error) {
	report = JournalConversion{Converter: "origin-replay/1", Formats: map[string]int{}, Notes: []ConversionNote{}}
	in, _, err := acquireJournal(source, false, false)
	if err != nil {
		return nil, report, err
	}
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return nil, report, errors.Join(err, in.Close())
	}
	defer func() {
		if err != nil {
			stone = nil
			err = errors.Join(err, os.Remove(destination))
		}
	}()
	err = transcribeLines(in, out, &report)
	err = errors.Join(err, in.Close(), out.Close())
	if err != nil {
		return nil, report, err
	}
	stone, evidence, err := InspectJournalWithEvidence(destination)
	if err != nil {
		return nil, report, fmt.Errorf("converted journal rejected: %w", err)
	}
	for format := range report.Formats {
		if strings.HasSuffix(format, "-inline") {
			return nil, report, ErrInlineDraw
		}
	}
	report.JournalBytes, report.JournalSHA256 = evidence.Bytes, evidence.SHA256
	return stone, report, nil
}

func transcribeLines(in *ownedJournal, out *os.File, report *JournalConversion) error {
	initial, err := in.Stat()
	if err != nil {
		return err
	}
	digest := sha256.New()
	r := bufio.NewReaderSize(io.TeeReader(in, digest), VERSE_LIMIT_BYTES+3)
	w := bufio.NewWriter(out)
	for n := 1; ; n++ {
		line, err := r.ReadSlice('\n')
		if errors.Is(err, io.EOF) && len(line) == 0 {
			break
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			return fmt.Errorf("line %d: record too large (limit %d bytes)", n, VERSE_LIMIT_BYTES)
		}
		if errors.Is(err, io.EOF) {
			return fmt.Errorf("line %d: %w", n, ErrJournalNeedsRepair)
		}
		if err != nil {
			return err
		}
		report.SourceBytes += int64(len(line))
		raw := bytes.TrimSpace(line)
		if len(raw) > VERSE_LIMIT_BYTES || !utf8.Valid(line) {
			return fmt.Errorf("line %d: oversized or invalid UTF-8", n)
		}
		converted, format, err := report.translate(raw, n)
		if format != "" {
			report.Formats[format]++
		}
		if err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
		// Preserve untouched bytes, including CRLF, physical prefix anchors
		// and JSON number lexemes. Never re-encode a signed payload as any.
		if converted != nil {
			line = append(converted, '\n')
		}
		if _, err = w.Write(line); err != nil {
			return err
		}
	}
	if report.SourceBytes == 0 {
		return errors.New("empty journal: no versioned records")
	}
	if _, err = mendTornTail(in, initial, report.SourceBytes, report.SourceBytes, false); err != nil {
		return err
	}
	report.SourceSHA256 = spec.Hash(fmt.Sprintf("sha256:%x", digest.Sum(nil)))
	if err = w.Flush(); err != nil {
		return err
	}
	return out.Sync()
}

func (r *JournalConversion) translate(raw []byte, n int) ([]byte, string, error) {
	fields, err := journalFields(raw)
	if err != nil {
		return nil, "", err
	}
	v, wrapped := fields["v"]
	if !wrapped {
		if fields["seal"] == nil {
			return nil, "", errors.New("expected a bare decree or a versioned journal record")
		}
		fields = recordFields{"v": json.RawMessage("2"), "decree": raw, "will": json.RawMessage("null")}
	} else {
		for key := range fields {
			switch key {
			case "v", "will", "decree", "room", "aion":
			default:
				return nil, "", fmt.Errorf("unknown journal column %q", key)
			}
		}
		if string(v) == "3" {
			return r.translateRealm(fields, n)
		}
		if string(v) != "1" && string(v) != "2" && string(v) != "4" {
			return nil, "", fmt.Errorf("unknown journal version %s", v)
		}
		if fields["aion"] != nil || fields["room"] != nil {
			return nil, "", errors.New("legacy record contains a Realm column")
		}
	}
	format := "will-delta/v2"
	if !wrapped {
		format = "decree/bare"
	} else if string(v) == "1" {
		format = "decree/v1"
		fields["v"] = json.RawMessage("2")
	} else if string(v) == "4" {
		format = "will-delta/v4"
	}
	var decree struct {
		Will   string `json:"will_sigil"`
		Deltas []struct{ Before, After json.RawMessage }
	}
	if err := json.Unmarshal(fields["decree"], &decree); err != nil {
		return nil, format, err
	}
	if data := fields["will"]; data == nil || string(data) == "null" {
		if decree.Will != "" {
			r.Notes = append(r.Notes, ConversionNote{Line: n, Field: "will", Reason: "only will_sigil was stored; the original petition is absent"})
		}
	} else {
		var will recordFields
		if err := json.Unmarshal(data, &will); err != nil {
			return nil, format, err
		}
		// Older writers collapsed an empty (but present) list to null; v4 does not.
		// The fingerprint distinguishes those two spellings. Never guess
		// either the old caller's type or a pre-inscription ordering.
		if target := will["targets"]; target == nil || (string(v) != "4" && string(target) == "null") {
			r.Notes = append(r.Notes, ConversionNote{Line: n, Field: "will.targets", Reason: "no target list: older writers also stored [] as null; pre-write ordering cannot be proved"})
		}
		for k := range will {
			switch k {
			case "sigil", "petitioner", "verb", "targets", "substance", "moment", "submitted_at", "mode", "duration", "interval", "remaining":
			default:
				return nil, format, fmt.Errorf("unknown will column %q", k)
			}
		}
		if will["mode"] != nil && string(v) == "2" {
			format = "will-delta/v2-timed"
			timing := map[string]int64{}
			for _, k := range []string{"mode", "duration", "interval", "remaining"} {
				if val := will[k]; val != nil {
					var x int64
					if string(val) == "null" || json.Unmarshal(val, &x) != nil || (k == "mode" && (x < 0 || x > 3)) || (k == "remaining" && x < -1) || ((k == "interval" || k == "duration") && x < 0) {
						return nil, format, fmt.Errorf("invalid will.%s", k)
					}
					timing[k] = x
					delete(will, k)
				}
			}
			r.Notes = append(r.Notes, ConversionNote{Line: n, Field: "will.mode", Reason: "schedule columns retained here; current rules own timing, pending queue not recorded", Timing: timing})
			fields["will"], _ = json.Marshal(will)
		}
		r.emptyObjects(n, "will.substance", will["substance"], false)
	}
	for i, d := range decree.Deltas {
		r.emptyObjects(n, fmt.Sprintf("decree.deltas[%d].before", i), d.Before, true)
		r.emptyObjects(n, fmt.Sprintf("decree.deltas[%d].after", i), d.After, true)
	}
	if format == "will-delta/v2" || format == "will-delta/v4" {
		return nil, format, nil
	}
	data, err := json.Marshal(fields)
	return data, format, err
}

// Empty objects can be intentional. With the older struct writer there is
// no way to distinguish those from fields that were never put on disk.
func (r *JournalConversion) emptyObjects(n int, path string, data []byte, root bool) {
	if !bytes.Contains(data, []byte("{")) {
		return
	}
	var value any
	if decodeJournalJSON(data, &value) != nil {
		return
	}
	var walk func(string, any, bool)
	walk = func(p string, x any, check bool) {
		switch v := x.(type) {
		case []any:
			for i, child := range v {
				walk(fmt.Sprintf("%s[%d]", p, i), child, true)
			}
		case map[string]any:
			if check && len(v) == 0 {
				r.Notes = append(r.Notes, ConversionNote{Line: n, Field: p, Reason: "empty object: intentional or old writer omitted struct fields; values cannot be inferred"})
			}
			keys := make([]string, 0, len(v))
			for k := range v {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(p+"."+k, v[k], true)
			}
		}
	}
	walk(path, value, root)
}
