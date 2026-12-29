package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const (
	residentMaterialMaxDepth        = 64
	residentMaterialMaxPointer      = 4096
	residentMaterialCatalogKeyLimit = 32
	residentMaterialCatalogKeyBytes = 160
)

var (
	errResidentMaterialJSON           = errors.New("The original review output is not a single JSON object that can be excerpted")
	errResidentMaterialJSONDepth      = errors.New("The original review JSON exceeds the maximum value depth of 64; no keys listed or excerpts saved")
	errResidentMaterialJSONDuplicate  = errors.New("The original review JSON object has duplicate keys after decoding; no keys listed or excerpts saved")
	errResidentMaterialPointer        = errors.New("Provide a nonempty JSON Pointer of at most 4096 bytes and 63 segments. The root object cannot be extracted. Use / for an empty key, ~0 for ~, and ~1 for /")
	errResidentMaterialPointerMissing = errors.New("The original review output has no such branch. Array indices must be decimal without leading zeros; a pointer cannot traverse a scalar")
)

// Keep names readable while escaping any nonprinting rune (including bidi
// controls). The JSON value decodes to the original name, not a display alias.
type residentMaterialLabel string

func (name residentMaterialLabel) MarshalJSON() ([]byte, error) {
	raw, err := json.Marshal(string(name))
	if err != nil {
		return nil, err
	}
	var escaped strings.Builder
	for _, r := range string(raw) {
		switch {
		case unicode.IsPrint(r):
			escaped.WriteRune(r)
		case r <= '\uffff':
			fmt.Fprintf(&escaped, `\u%04x`, r)
		default:
			high, low := utf16.EncodeRune(r)
			fmt.Fprintf(&escaped, `\u%04x\u%04x`, high, low)
		}
	}
	return []byte(escaped.String()), nil
}

type residentMaterialBranch struct {
	Pointer residentMaterialLabel `json:"pointer"`
	Type    string                `json:"type"`
}

type residentMaterialJSONSpan struct {
	start, end int
	kind       string
}

type residentMaterialJSONScan struct {
	dec      *json.Decoder
	raw      []byte
	catalog  bool
	branches []residentMaterialBranch
	omitted  int
	selected residentMaterialJSONSpan
}

var residentMaterialPointerEncode = strings.NewReplacer("~", "~0", "/", "~1")
var residentMaterialPointerDecode = strings.NewReplacer("~0", "~", "~1", "/")

func parseResidentMaterialPointer(pointer string) ([]string, error) {
	if len(pointer) == 0 || pointer[0] != '/' || len(pointer) > residentMaterialMaxPointer || !utf8.ValidString(pointer) {
		return nil, errResidentMaterialPointer
	}
	parts := strings.Split(pointer[1:], "/")
	if len(parts) >= residentMaterialMaxDepth {
		return nil, errResidentMaterialPointer
	}
	for i, part := range parts {
		decoded := residentMaterialPointerDecode.Replace(part)
		// Encoding the decoded token must reproduce its exact spelling. This
		// rejects bare ~ and undefined escapes without treating ~01 as ~1.
		if residentMaterialPointerEncode.Replace(decoded) != part {
			return nil, errResidentMaterialPointer
		}
		parts[i] = decoded
	}
	return parts, nil
}

// Walk once without building a value tree. Offsets come from the decoder, so
// the selected value keeps its numbers, escaping and interior whitespace.
func scanResidentMaterialJSON(raw []byte, parts []string) (residentMaterialJSONScan, error) {
	if !utf8.Valid(raw) {
		return residentMaterialJSONScan{}, errResidentMaterialJSON
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	scan := residentMaterialJSONScan{
		dec: dec, raw: raw, catalog: parts == nil, branches: []residentMaterialBranch{},
	}
	root, err := scan.value(1, parts)
	if err != nil {
		return residentMaterialJSONScan{}, err
	}
	if _, err := dec.Token(); root.kind != "object" || err != io.EOF {
		return residentMaterialJSONScan{}, errResidentMaterialJSON
	}
	if parts != nil && scan.selected.kind == "" {
		return residentMaterialJSONScan{}, errResidentMaterialPointerMissing
	}
	return scan, nil
}

func (scan *residentMaterialJSONScan) value(depth int, parts []string) (residentMaterialJSONSpan, error) {
	if depth > residentMaterialMaxDepth {
		return residentMaterialJSONSpan{}, errResidentMaterialJSONDepth
	}
	start := int(scan.dec.InputOffset())
	token, err := scan.dec.Token()
	if err != nil {
		return residentMaterialJSONSpan{}, errResidentMaterialJSON
	}
	for start < len(scan.raw) && strings.IndexByte(" \t\n\r:,", scan.raw[start]) >= 0 {
		start++
	}
	span := residentMaterialJSONSpan{start: start}
	switch token {
	case json.Delim('{'):
		span.kind, err = "object", scan.object(depth, parts)
	case json.Delim('['):
		span.kind, err = "array", scan.array(depth, parts)
	default:
		switch token.(type) {
		case string:
			span.kind = "string"
		case json.Number:
			span.kind = "number"
		case bool:
			span.kind = "boolean"
		case nil:
			span.kind = "null"
		default:
			err = errResidentMaterialJSON
		}
	}
	if err != nil {
		return residentMaterialJSONSpan{}, err
	}
	span.end = int(scan.dec.InputOffset())
	if parts != nil && len(parts) == 0 {
		scan.selected = span
	}
	return span, nil
}

func (scan *residentMaterialJSONScan) object(depth int, parts []string) error {
	seen := map[string]struct{}{}
	for scan.dec.More() {
		token, err := scan.dec.Token()
		key, ok := token.(string)
		if err != nil || !ok {
			return errResidentMaterialJSON
		}
		if _, duplicate := seen[key]; duplicate {
			return errResidentMaterialJSONDuplicate
		}
		seen[key] = struct{}{}

		var next []string
		if len(parts) > 0 && parts[0] == key {
			next = parts[1:]
		}
		value, err := scan.value(depth+1, next)
		if err != nil {
			return err
		}
		if scan.catalog && depth == 1 {
			scan.addBranch(key, value.kind)
		}
	}
	return scan.close(json.Delim('}'))
}

func (scan *residentMaterialJSONScan) array(depth int, parts []string) error {
	want := -1
	if len(parts) > 0 {
		index, err := strconv.Atoi(parts[0])
		if err == nil && index >= 0 && strconv.Itoa(index) == parts[0] {
			want = index
		}
	}
	for index := 0; scan.dec.More(); index++ {
		var next []string
		if index == want {
			next = parts[1:]
		}
		if _, err := scan.value(depth+1, next); err != nil {
			return err
		}
	}
	return scan.close(json.Delim(']'))
}

func (scan *residentMaterialJSONScan) close(want json.Delim) error {
	token, err := scan.dec.Token()
	if err != nil || token != want {
		return errResidentMaterialJSON
	}
	return nil
}

func (scan *residentMaterialJSONScan) addBranch(key, kind string) {
	if len(scan.branches) == residentMaterialCatalogKeyLimit || len(key) >= residentMaterialCatalogKeyBytes || strings.ContainsRune(key, 0) {
		scan.omitted++
		return
	}
	pointer := "/" + residentMaterialPointerEncode.Replace(key)
	if len(pointer) > residentMaterialCatalogKeyBytes {
		scan.omitted++
		return
	}
	scan.branches = append(scan.branches, residentMaterialBranch{Pointer: residentMaterialLabel(pointer), Type: kind})
}
