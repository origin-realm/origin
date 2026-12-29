package atlas

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"time"

	"github.com/origin-realm/origin/proto/spec"
)

const (
	ProducerLive    = "worker-host"
	ProducerArchive = "worker-archive"
	ProcessStarted  = "work.process_started"
	WorkFinished    = "work.finished"
	ReceiptRecorded = "receipt.recorded"
	WorkReturned    = "work.returned"
	WorkAbandoned   = "work.abandoned"
	CheckRequested  = "check.requested"
	CheckRecorded   = "check.recorded"
)

type Source struct {
	Producer string    `json:"producer_id"`
	Epoch    string    `json:"epoch"`
	Seq      int       `json:"seq"`
	Evidence spec.Hash `json:"evidence_sha256,omitempty"`
}

type Receipt struct {
	Status     string    `json:"status"`
	ExitCode   *int      `json:"exit_code"`
	Bytes      int       `json:"bytes"`
	ReportHash spec.Hash `json:"report_sha256,omitempty"`
}

func (r Receipt) Successful() bool {
	return r.Status == "ok" && r.ExitCode != nil && *r.ExitCode == 0 && r.Bytes > 0 && r.ReportHash != ""
}

// WorkerEvent is the entire local outbox wire surface. No raw output, command,
// user identity, path or arbitrary extension can be carried by it.
type WorkerEvent struct {
	Schema     string   `json:"schema"`
	World      string   `json:"world_id"`
	Kind       string   `json:"kind"`
	Job        string   `json:"job_id"`
	Attempt    string   `json:"attempt_id"`
	Zone       string   `json:"zone_id"`
	Provider   string   `json:"provider"`
	Model      string   `json:"model"`
	Slot       string   `json:"slot"`
	Source     Source   `json:"source"`
	OccurredAt *string  `json:"occurred_at"`
	PID        int      `json:"pid,omitempty"`
	Receipt    *Receipt `json:"receipt,omitempty"`
	Delivery   bool     `json:"delivery,omitempty"`
}

// Input is the evidence proposed to the kernel by a declared ATLAS standing.
// A finished worker event supplies a receipt and, separately, a proposal to
// accept the report. Granting the former never implies granting the latter.
type Input struct {
	Action  string       `json:"action"`
	Worker  *WorkerEvent `json:"worker,omitempty"`
	Seat    spec.SelfID  `json:"seat,omitempty"`
	Attempt string       `json:"attempt_id,omitempty"`
	Denial  spec.EventID `json:"denial,omitempty"`
	At      string       `json:"at,omitempty"`
	// Tracked starts consume a launch identity for the remainder of the run.
	// Omitted in the original journal format so its historical writes replay.
	TrackStart bool         `json:"track_start,omitempty"`
	Start      spec.EventID `json:"start,omitempty"`
	Desk       *DeskEvent   `json:"desk,omitempty"`
}

var (
	jobPattern     = regexp.MustCompile(`^job-[0-9a-f]{64}$`)
	attemptPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
	zonePattern    = regexp.MustCompile(`^(z[1-9]|cross-zone)$`)
	modelPattern   = regexp.MustCompile(`^(unknown|(claude|swe|gpt|gemini|deepseek|kimi|devin)-[a-z0-9][a-z0-9.-]{0,62})$`)
	hashPattern    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

func utcTimestamp(value string) bool {
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil && len(value) <= len("2026-12-18T19:45:01.123456789Z") && value[len(value)-1] == 'Z'
}

func DecodeWorkerEvent(raw []byte) (WorkerEvent, error) {
	var event WorkerEvent
	if err := uniqueWireObject(raw, true); err != nil {
		return event, err
	}
	canonical, err := spec.CanonicalBytes(json.RawMessage(raw))
	if err != nil {
		return event, errors.New("invalid ATLAS event JSON")
	}
	if err := decodeStrict(raw, &event); err != nil {
		return WorkerEvent{}, errors.New("unknown or malformed ATLAS event fields")
	}
	encoded, err := json.Marshal(event)
	if err != nil {
		return WorkerEvent{}, err
	}
	normalized, err := spec.CanonicalBytes(json.RawMessage(encoded))
	if err != nil || !bytes.Equal(normalized, canonical) {
		return WorkerEvent{}, errors.New("noncanonical ATLAS wire fields")
	}
	return event, event.Validate()
}

// The only nested wire objects are source and receipt. encoding/json would
// silently let a repeated key overwrite the first version of an assertion.
func uniqueWireObject(raw []byte, envelope bool) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return errors.New("expected an ATLAS event object")
	}
	keys := make(map[string]bool)
	for decoder.More() {
		token, err := decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || keys[key] {
			return errors.New("invalid or duplicate ATLAS event key")
		}
		keys[key] = true
		var field json.RawMessage
		if err := decoder.Decode(&field); err != nil {
			return errors.New("invalid ATLAS event field")
		}
		if envelope && (key == "source" || key == "receipt") {
			if err := uniqueWireObject(field, false); err != nil {
				return err
			}
		}
	}
	if end, err := decoder.Token(); err != nil || end != json.Delim('}') {
		return errors.New("unclosed ATLAS event object")
	}
	return nil
}

func decodeStrict(raw []byte, value any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return errors.New("expected exactly one JSON value")
	}
	return nil
}

func (e WorkerEvent) Validate() error {
	if e.Schema != "atlas.event/1" || e.World != string(WorldID) ||
		!jobPattern.MatchString(e.Job) || !attemptPattern.MatchString(e.Attempt) || e.Source.Epoch != e.Attempt ||
		!zonePattern.MatchString(e.Zone) || !modelPattern.MatchString(e.Model) {
		return errors.New("invalid ATLAS evidence identity")
	}
	switch e.Provider {
	case "codex":
		if e.Slot != "" {
			return errors.New("Codex evidence has a Devin slot")
		}
	case "devin":
		if e.Slot != "main" && e.Slot != "win-2" && e.Slot != "win-3" {
			return errors.New("unknown Devin slot")
		}
	default:
		return errors.New("unknown ATLAS worker provider")
	}
	switch e.Source.Producer {
	case ProducerLive:
		if e.Source.Evidence != "" || e.OccurredAt == nil || !utcTimestamp(*e.OccurredAt) {
			return errors.New("live evidence needs a UTC occurrence time")
		}
	case ProducerArchive:
		if e.Delivery || !hashPattern.MatchString(string(e.Source.Evidence)) || e.OccurredAt != nil || e.Kind != WorkFinished {
			return errors.New("archive requires a retained receipt and cannot assert a start or occurrence time")
		}
	default:
		return errors.New("unknown ATLAS producer")
	}
	switch e.Kind {
	case ProcessStarted:
		if e.Source.Seq != 1 || e.PID <= 0 || e.Receipt != nil {
			return errors.New("malformed process start")
		}
	case WorkFinished:
		if e.Source.Seq != 2 || e.PID != 0 || e.Receipt == nil {
			return errors.New("malformed worker receipt")
		}
		r := e.Receipt
		if r.Bytes < 0 || (r.ReportHash != "" && (!hashPattern.MatchString(string(r.ReportHash)) || r.Bytes == 0)) {
			return errors.New("invalid report commitment")
		}
		switch r.Status {
		case "ok":
			if e.Source.Producer != ProducerLive || !r.Successful() {
				return errors.New("success requires a live, successful exit and a retained report")
			}
		case "error", "timeout":
			if (r.ExitCode == nil && (r.Bytes != 0 || r.Status == "timeout")) ||
				(e.Source.Producer == ProducerArchive && (r.ExitCode == nil || *r.ExitCode == 0 || r.ReportHash == "")) ||
				(r.Status == "timeout" && *r.ExitCode != -1) {
				return errors.New("invalid failed exit receipt")
			}
		default:
			return errors.New("unknown receipt status")
		}
	default:
		return errors.New("unknown ATLAS worker event")
	}
	return nil
}

func (e WorkerEvent) SameAttempt(other WorkerEvent) bool {
	return e.Job == other.Job && e.Attempt == other.Attempt && e.Zone == other.Zone &&
		e.Provider == other.Provider && e.Model == other.Model && e.Slot == other.Slot &&
		e.Source.Producer == other.Source.Producer && e.Delivery == other.Delivery
}

type prayerArgs struct {
	Evidence Input `json:"evidence"`
}

func ReadInput(prayer spec.Prayer) (Input, error) {
	var args prayerArgs
	if err := decodeStrict(prayer.Payload, &args); err != nil {
		return Input{}, err
	}
	input := args.Evidence
	if e := input.Desk; e != nil {
		if input.Action != e.Action || input.Worker != nil || input.Seat != "" || input.Attempt != "" || input.Denial != "" ||
			input.Start != "" || input.TrackStart || input.At != "" {
			return Input{}, errors.New("mixed ATLAS desk and worker evidence")
		}
		return input, e.Validate()
	}
	switch input.Action {
	case ProcessStarted, ReceiptRecorded, WorkReturned, WorkAbandoned:
		if input.Worker == nil || input.Attempt != "" || input.Denial != "" {
			return Input{}, errors.New("malformed worker evidence proposal")
		}
		if err := input.Worker.Validate(); err != nil {
			return Input{}, err
		}
		if !IsWorkerSeat(input.Worker.Provider, input.Seat) {
			return Input{}, errors.New("proposal names no declared worker seat for its provider")
		}
		if (input.Action == ProcessStarted || input.Action == WorkAbandoned) != (input.Worker.Kind == ProcessStarted) {
			return Input{}, errors.New("proposal and worker evidence disagree")
		}
		switch input.Action {
		case ProcessStarted:
			if input.At != "" || (input.Start != "" && !input.TrackStart) {
				return Input{}, errors.New("malformed launch proposal")
			}
		case WorkAbandoned:
			if input.Start == "" || input.TrackStart || !utcTimestamp(input.At) {
				return Input{}, errors.New("malformed lost-worker proposal")
			}
		default:
			if input.Start != "" || input.TrackStart || input.At != "" {
				return Input{}, errors.New("unexpected launch evidence on receipt")
			}
		}
	case CheckRequested, CheckRecorded:
		if input.Worker != nil || input.Seat != "" || !attemptPattern.MatchString(input.Attempt) ||
			input.Denial == "" || input.Start != "" || input.TrackStart || !utcTimestamp(input.At) {
			return Input{}, errors.New("malformed receipt check")
		}
	default:
		return Input{}, errors.New("unknown ATLAS proposal")
	}
	return input, nil
}
