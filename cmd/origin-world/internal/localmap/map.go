// Package localmap binds one explicitly selected data snapshot to the
// built-in map law. No declaration selects code, paths, or a seat.
package localmap

import (
	"bytes"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/origin-realm/origin/worldpack/timeline"
)

const (
	sourceLimit      = 32 << 10
	titleLimit       = 96
	descriptionLimit = 120
	textLimit        = 160
	placeLimit       = 16
	itemLimit        = 12
	routeLimit       = 32
	exitLimit        = 8
)

var idPattern = regexp.MustCompile("^[a-z][a-z0-9_-]{0,31}$")

type Map struct {
	id     string
	title  string
	start  string
	places map[string]description
	items  []item
	routes map[string][]route
}

type description struct {
	ID   string
	Text string
}

func (d *description) UnmarshalJSON(raw []byte) error {
	return exactObject(raw, map[string]any{"id": &d.ID, "description": &d.Text})
}

type item struct {
	description
	At string
}

func (i *item) UnmarshalJSON(raw []byte) error {
	return exactObject(raw, map[string]any{"id": &i.ID, "description": &i.Text, "at": &i.At})
}

type route struct {
	From, To string
	Requires *string
}

func (r *route) UnmarshalJSON(raw []byte) error {
	return exactObject(raw, map[string]any{"from": &r.From, "to": &r.To, "requires": &r.Requires})
}

// Load reads one bounded, plain local .json file. Every subsequent operation,
// including verification, uses only the selected bytes, never the file path.
func Load(path string) (*Map, error) {
	m, _, err := LoadSnapshot(path)
	return m, err
}

// LoadSnapshot also returns the original bytes that determine the map ID.
// Carry must not reopen the source path after verifying the selected map.
func LoadSnapshot(path string) (*Map, []byte, error) {
	if !filepath.IsAbs(path) || !strings.EqualFold(filepath.Ext(path), ".json") {
		return nil, nil, errors.New("Please explicitly select an absolute path to a local .json file")
	}
	file, err := timeline.OpenPortableFile(filepath.Dir(path), filepath.Base(path))
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if before.Size() > sourceLimit {
		return nil, nil, errors.New("Map file exceeds 32 KiB")
	}
	raw, err := io.ReadAll(io.LimitReader(file, sourceLimit+1))
	if err != nil {
		return nil, nil, err
	}
	if len(raw) > sourceLimit {
		return nil, nil, errors.New("Map file exceeds 32 KiB")
	}
	after, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if int64(len(raw)) != before.Size() || after.Size() != before.Size() || !before.ModTime().Equal(after.ModTime()) {
		return nil, nil, errors.New("Map file changed while being read")
	}
	if err := timeline.RecheckPortableFile(file); err != nil {
		return nil, nil, err
	}
	m, err := parse(raw)
	if err != nil {
		return nil, nil, err
	}
	return m, raw, nil
}

func parse(raw []byte) (*Map, error) {
	var version int
	var m Map
	var places []description
	var routes []route
	if err := exactObject(raw, map[string]any{
		"version": &version, "title": &m.title, "start": &m.start,
		"places": &places, "items": &m.items, "routes": &routes,
	}); err != nil {
		return nil, err
	}
	if version != 1 || !validText(m.title, titleLimit) || len(places) == 0 ||
		len(places) > placeLimit || m.items == nil || len(m.items) > itemLimit ||
		routes == nil || len(routes) > routeLimit {
		return nil, errors.New("Requires version 1, a title within the length limit, 1–16 places, 0–12 items, and 0–32 routes")
	}
	m.places = make(map[string]description, len(places))
	for _, p := range places {
		if !idPattern.MatchString(p.ID) || !validText(p.Text, descriptionLimit) || m.hasPlace(p.ID) {
			return nil, fmt.Errorf("Invalid place ID or description, or duplicate place: %q", p.ID)
		}
		m.places[p.ID] = p
	}
	if !m.hasPlace(m.start) {
		return nil, errors.New("start must refer to a declared place")
	}
	items := make(map[string]bool, len(m.items))
	for _, i := range m.items {
		if !idPattern.MatchString(i.ID) || !validText(i.Text, descriptionLimit) ||
			!m.hasPlace(i.At) || items[i.ID] {
			return nil, fmt.Errorf("Invalid item ID, description, or location, or duplicate item: %q", i.ID)
		}
		items[i.ID] = true
	}
	m.routes = make(map[string][]route)
	for _, r := range routes {
		if !m.hasPlace(r.From) || !m.hasPlace(r.To) || r.From == r.To ||
			r.Requires != nil && !items[*r.Requires] ||
			len(m.routes[r.From]) == exitLimit || m.hasRoute(r.From, r.To) {
			return nil, fmt.Errorf("Routes must connect distinct existing places and be unique, with at most 8 outgoing routes per place; requires must refer to an existing item: %q → %q", r.From, r.To)
		}
		m.routes[r.From] = append(m.routes[r.From], r)
	}
	// Encode the full snapshot digest compactly enough for the host's 63-byte ID.
	digest := sha256.Sum256(raw)
	m.id = "map-v1-" + strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:]))
	return &m, nil
}

func (m *Map) hasPlace(id string) bool {
	_, found := m.places[id]
	return found
}

func (m *Map) hasRoute(from, to string) bool {
	for _, r := range m.routes[from] {
		if r.To == to {
			return true
		}
	}
	return false
}

func validText(s string, limit int) bool {
	return len(s) <= limit && strings.TrimSpace(s) != "" && strings.IndexFunc(s, unicode.IsControl) == -1
}

// exactObject decodes only the exact declared spellings, once each. The
// concrete decoder rejects null and trailing JSON; required fields are
// checked by the containing declaration or action.
func exactObject(raw []byte, fields map[string]any) error {
	if !utf8.Valid(raw) {
		return errors.New("UTF-8 JSON required")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return errors.New("JSON object required")
	}
	seen := make(map[string]bool, len(fields))
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return err
		}
		key, _ := token.(string)
		dst, ok := fields[key]
		if !ok || seen[key] {
			return fmt.Errorf("Unknown or duplicate field %q", key)
		}
		var field json.RawMessage
		if err := d.Decode(&field); err != nil {
			return err
		}
		if bytes.Equal(field, []byte("null")) {
			return fmt.Errorf("Field %q cannot be null", key)
		}
		if err := json.Unmarshal(field, dst); err != nil {
			return fmt.Errorf("Field %q: %w", key, err)
		}
		seen[key] = true
	}
	if _, err := d.Token(); err != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("Accepts exactly one complete JSON object")
	}
	return nil
}
