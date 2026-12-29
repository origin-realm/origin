package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/cmd/origin-replay/internal/atlas"
	"github.com/origin-realm/origin/nous/resident/dlc"
)

const (
	atlasWorkerFormat = "atlas.event/1"
	auxDLCFormat      = "origin.resident.dlc/1"
	atlasOutboxName   = "events.jsonl"
	dlcRegistryName   = "registry.jsonl"
)

func auxJournalFormat(header map[string]json.RawMessage) string {
	if header["v"] != nil || header["seal"] != nil || header["decree"] != nil || header["aion"] != nil || header["room"] != nil {
		return ""
	}
	var schema, version string
	_ = json.Unmarshal(header["schema"], &schema)
	_ = json.Unmarshal(header["version"], &version)
	switch schema {
	case atlas.DeskSchema, atlasWorkerFormat:
		return schema
	}
	if version == auxDLCFormat {
		return version
	}
	return ""
}

func (o compatOptions) readAuxJournal(dir, format string, r *compatReport) ([]string, error) {
	if r.Formats == nil {
		r.Formats = map[string]int{}
	}
	r.Formats[format] = 0
	name := atlasOutboxName
	if format == auxDLCFormat {
		name = dlcRegistryName
	}
	r.Limitations = append(r.Limitations,
		"no historical hash chain: deletion, reordering and plausible edits may be undetectable; the source SHA-256 identifies only the bytes checked now")
	if o.steps != 0 || o.world != "" || o.events != "" || o.aion != "" || o.resident != "" || o.moments != "" {
		return nil, fmt.Errorf("%s is an auxiliary journal, not world state; omit continuation and world options", format)
	}
	path := filepath.Join(dir, name)
	seal, err := copyFile(o.source, path)
	if err != nil {
		return nil, err
	}
	r.JournalConversion = unchanged(seal)
	r.Formats[format] = 0

	if format == auxDLCFormat {
		// Only the private staged copy gets a registry owner sidecar. Reuse
		// the native reader's strict record encoding and stage transition rules.
		registry, err := dlc.OpenRegistry(path)
		if err != nil {
			return nil, err
		}
		if err := registry.Close(); err != nil {
			return nil, err
		}
		count, err := readAuxLines(path, func(_ []byte) error { return nil })
		if err != nil {
			return nil, err
		}
		r.Formats[format] = count
		r.Checks = append(r.Checks, "resident DLC registry header, records and generation transitions")
		r.Limitations = append(r.Limitations,
			"registry only: artifact bytes, custody, authority and module execution are not established")
	} else {
		if _, err := readAuxLines(path, func(raw []byte) error {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				return errors.New("malformed ATLAS outbox record")
			}
			kind := auxJournalFormat(fields)
			var err error
			switch kind {
			case atlas.DeskSchema:
				_, err = atlas.DecodeDeskEvent(raw)
			case atlasWorkerFormat:
				_, err = atlas.DecodeWorkerEvent(raw)
			default:
				return errors.New("expected an ATLAS desk or worker event")
			}
			if err == nil {
				r.Formats[kind]++
			}
			return err
		}); err != nil {
			return nil, err
		}
		if r.Formats[format] == 0 {
			return nil, chronos.ErrJournalChanged
		}
		r.Checks = append(r.Checks, "native ATLAS desk and worker event wire validation")
		r.Limitations = append(r.Limitations,
			"outbox only: does not corroborate worker activity, report bytes, or world acceptance; inspect the matching ATLAS world journal")
	}
	return []string{name}, nil
}

func readAuxLines(path string, visit func(raw []byte) error) (int, error) {
	file, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer file.Close()
	reader := bufio.NewReaderSize(file, chronos.VERSE_LIMIT_BYTES+3)
	for n := 1; ; n++ {
		raw, err := reader.ReadSlice('\n')
		if err == io.EOF && len(raw) == 0 && n > 1 {
			return n - 1, nil
		}
		if err != nil || len(raw) > chronos.VERSE_LIMIT_BYTES+2 || !utf8.Valid(raw) {
			return 0, fmt.Errorf("line %d: expected a complete, bounded UTF-8 journal record with newline", n)
		}
		if err := visit(raw); err != nil {
			return 0, fmt.Errorf("line %d: %w", n, err)
		}
	}
}
