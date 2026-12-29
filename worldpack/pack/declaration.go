package pack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Declaration is the optional presentation and provenance of a world.
// Its absence does not change the behavior of an existing world package.
type Declaration struct {
	Clock      *Clock     `json:"clock,omitempty"`
	Ink        string     `json:"ink,omitempty"`
	Paper      string     `json:"paper,omitempty"`
	Fresh      string     `json:"fresh,omitempty"`
	Layout     string     `json:"layout,omitempty"`
	Space      *Space     `json:"space,omitempty"`
	Quantities []Quantity `json:"quantities,omitempty"`
	Sources    []Source   `json:"sources,omitempty"`
	Checks     []Check    `json:"checks,omitempty"`
	UI         []string   `json:"ui,omitempty"`
	inputs     SourceInputs
}

type Clock struct {
	Unit    string  `json:"unit,omitempty"`
	Seconds int64   `json:"seconds,omitempty"`
	Anchor  *string `json:"anchor,omitempty"`
}

// Start returns the explicit calendar anchor, not an invented epoch.
func (c Clock) Start() (time.Time, bool) {
	if c.Anchor == nil || c.Seconds <= 0 {
		return time.Time{}, false
	}
	start, err := time.Parse(time.RFC3339Nano, *c.Anchor)
	if err != nil {
		start, err = time.Parse(time.DateOnly, *c.Anchor)
	}
	return start, err == nil
}

type Space struct {
	Kind    string           `json:"kind,omitempty"`
	Levels  []Level          `json:"levels,omitempty"`
	Nodes   []map[string]any `json:"nodes,omitempty"`
	Links   [][]any          `json:"links,omitempty"`
	RadiusM float64          `json:"radius_m,omitempty"`
}

type Level struct {
	ID    string  `json:"id"`
	Name  string  `json:"name"`
	SizeM float64 `json:"size_m,omitempty"`
}

type Quantity struct {
	Key    string       `json:"key"`
	Name   string       `json:"name"`
	Unit   string       `json:"unit"`
	Kind   string       `json:"kind,omitempty"`
	Up     string       `json:"up,omitempty"`
	Range  []float64    `json:"range,omitempty"`
	From   []Provenance `json:"from,omitempty"`
	Every  int64        `json:"every,omitempty"` // Seconds per sample.
	Weight string       `json:"weight,omitempty"`
	Per    string       `json:"per,omitempty"`
}

type Provenance struct {
	To   string   `json:"to,omitempty"`
	How  string   `json:"how,omitempty"`
	By   string   `json:"by,omitempty"`
	Eats []string `json:"eats,omitempty"`
}

type Source struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	How  string `json:"how"`
	By   string `json:"by,omitempty"`
	File string `json:"file,omitempty"` // A package-relative JSON input.
}

type Check struct {
	Key    string  `json:"key"`
	Name   string  `json:"name"`
	Equals float64 `json:"equals"`
	Unit   string  `json:"unit,omitempty"`
}

// UIBlockFiles yields supported blocks and their package-relative paths in
// declaration order. Only the current English slot names are recognized.
// To migrate a package from an earlier naming scheme, rename assets in a
// new copy and treat it as a new snapshot; use the original reader and
// package to reproduce histories tied to an earlier snapshot.
func UIBlockFiles(yield func(name, path string) bool) {
	for _, name := range [...]string{"map", "scale", "clock", "reply-slip", "hand"} {
		if !yield(name, filepath.Join("ui", name+".html")) {
			return
		}
	}
}

// ReadUIBlock returns an allowed replacement as data, never as a webpage.
func ReadUIBlock(dir, block string) ([]byte, error) {
	for name, path := range UIBlockFiles {
		if name == block {
			return readLocal(dir, path)
		}
	}
	return nil, os.ErrNotExist
}

type spaceFile struct {
	Space
	Nodes json.RawMessage `json:"nodes"`
	Links json.RawMessage `json:"links"`
}

type declarationFile struct {
	Declaration
	ID        string     `json:"id"`
	Name      *string    `json:"name"`
	Steps     *int       `json:"steps"`
	StepUnit  *string    `json:"step_unit"`
	Controls  *[]Control `json:"controls"`
	Metrics   *[]Metric  `json:"metrics"`
	Conserves *[]Balance `json:"conserves"`
	Seats     *[]string  `json:"seats"`
	Space     *spaceFile `json:"space"`
}

// LoadDeclaration reads optional world.json and the files explicitly named in
// it. The caller supplies the executable rule; nothing in JSON can replace it.
func LoadDeclaration(dir string, base World) (World, error) {
	if dir == "" {
		return base, nil
	}
	raw, err := readLocal(dir, "world.json")
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return base, fmt.Errorf("world.json: %w", err)
	}
	return loadDeclaration(dir, raw, base)
}

// LoadInlineDeclaration applies the same world.json schema to a built-in pack.
// Without a package directory, file references are rejected rather than read
// from the caller's working directory.
func LoadInlineDeclaration(raw []byte, base World) (World, error) {
	if len(raw) == 0 {
		return base, errors.New("world.json: empty built-in declaration")
	}
	return loadDeclaration("", raw, base)
}

func loadDeclaration(dir string, raw []byte, base World) (World, error) {
	var files declarationFile
	if raw != nil {
		if err := readDeclarationJSON(raw, &files); err != nil {
			var location jsonLocation
			if errors.As(err, &location) {
				return base, fmt.Errorf("world.json:%d: %w", location.line, location.err)
			}
			return base, fmt.Errorf("world.json:1: %w", err)
		}
	}
	d := files.Declaration
	if raw == nil && base.Declaration != nil {
		d = *base.Declaration
		d.Quantities = slices.Clone(d.Quantities)
	}
	d.UI = nil // Only actual, allowed files are advertised.
	for block, path := range UIBlockFiles {
		if _, err := readLocal(dir, path); err == nil {
			d.UI = append(d.UI, block)
		}
	}
	if files.Space != nil {
		d.Space = &files.Space.Space
		if err := readSpaceArray(dir, files.Space.Nodes, &d.Space.Nodes); err != nil {
			return base, declarationError(raw, atField(fmt.Errorf("space.nodes: %w", err), "space", "nodes"))
		}
		if err := readSpaceArray(dir, files.Space.Links, &d.Space.Links); err != nil {
			return base, declarationError(raw, atField(fmt.Errorf("space.links: %w", err), "space", "links"))
		}
	}
	if err := d.validate(); err != nil {
		return base, declarationError(raw, err)
	}
	if files.ID != "" {
		if base.ID != "" && base.ID != files.ID {
			return base, declarationError(raw, atField(fmt.Errorf("id %q does not match rule id %q", files.ID, base.ID), "id"))
		}
		base.ID = files.ID
	}
	assign(files.Name, &base.Name)
	assign(files.Steps, &base.Steps)
	assign(files.StepUnit, &base.StepUnit)
	assign(files.Controls, &base.Controls)
	assign(files.Metrics, &base.Metrics)
	assign(files.Seats, &base.Seats)
	assign(files.Conserves, &base.Conserves)
	for i, b := range base.Conserves {
		if len(b.Sum) == 0 || !(b.Within >= 0) || b.In == "" && (b.Amounts != nil || b.Only != nil) {
			return base, declarationError(raw, atField(errors.New("conserves: needs sum, a non-negative within, and in before amounts or only"), "conserves", i))
		}
	}
	if files.Steps != nil && base.Steps < 1 {
		return base, declarationError(raw, atField(errors.New("steps must be positive"), "steps"))
	}
	if d.Quantities != nil && len(base.Metrics) == 0 {
		for _, q := range d.Quantities {
			if q.Kind == "category" || (d.Space != nil && d.Space.Kind == "net" && q.Up != "sum" && q.Up != "mean") {
				continue
			}
			base.Metrics = append(base.Metrics, Metric{Key: q.Key, Name: q.Name, Unit: q.Unit})
		}
	}
	if raw != nil || base.Declaration != nil || len(d.UI) > 0 || base.BindSources != nil {
		base.Declaration = &d
	}
	if err := base.loadInputs(dir); err != nil {
		return base, declarationError(raw, err)
	}
	return base, nil
}

func assign[T any](src *T, dst *T) {
	if src != nil {
		*dst = *src
	}
}

func readDeclarationJSON(raw []byte, out any) error {
	if !utf8.Valid(raw) {
		return errors.New("expected UTF-8 JSON")
	}
	if err := json.Unmarshal(raw, out); err != nil {
		var off int64
		var syntax *json.SyntaxError
		var field *json.UnmarshalTypeError
		switch {
		case errors.As(err, &syntax):
			off = syntax.Offset
		case errors.As(err, &field):
			off = field.Offset
		}
		line := 1 + bytes.Count(raw[:max(0, off-1)], []byte{'\n'})
		return jsonLocation{line, err}
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return errors.New("expected a declaration, got null")
	}
	return nil
}

func readSpaceArray(dir string, raw json.RawMessage, out any) error {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	if raw[0] == '"' {
		var path string
		if err := json.Unmarshal(raw, &path); err != nil {
			return err
		}
		external, err := readLocal(dir, path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if err := readDeclarationJSON(external, out); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return nil
	}
	return readDeclarationJSON(raw, out)
}

const maxLocalFile = 8 << 20

func readLocal(dir, name string) ([]byte, error) {
	if dir == "" {
		return nil, os.ErrNotExist
	}
	if !filepath.IsLocal(name) || strings.EqualFold(filepath.Base(name), "auth.json") {
		return nil, errors.New("expected a local package path")
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	target, err := filepath.EvalSymlinks(filepath.Join(root, name))
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || !filepath.IsLocal(rel) || strings.EqualFold(filepath.Base(target), "auth.json") {
		return nil, errors.New("file is outside the package or not an allowed input")
	}
	info, err := os.Stat(target)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxLocalFile {
		return nil, errors.New("expected a regular file no larger than 8 MiB")
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxLocalFile+1))
	if len(raw) > maxLocalFile {
		return nil, errors.New("file exceeds 8 MiB")
	}
	return raw, err
}

var inkColor = regexp.MustCompile("^#[0-9a-fA-F]{6}$")

func (d *Declaration) validate() error {
	if d.Clock != nil {
		if d.Clock.Seconds < 0 || d.Clock.Anchor != nil && d.Clock.Seconds == 0 {
			return atField(errors.New("clock.seconds must be positive when set"), "clock", "seconds")
		}
		if _, ok := d.Clock.Start(); d.Clock.Anchor != nil && !ok {
			return atField(errors.New("clock.anchor needs an RFC3339 date/time or YYYY-MM-DD"), "clock", "anchor")
		}
	}
	for _, field := range []struct{ name, color string }{{"ink", d.Ink}, {"paper", d.Paper}, {"fresh", d.Fresh}} {
		if field.color != "" && !inkColor.MatchString(field.color) {
			return atField(fmt.Errorf("%s must be a six-digit hexadecimal color", field.name), field.name)
		}
	}
	if d.Layout != "" && d.Layout != "full" && d.Layout != "thin" {
		return atField(errors.New("layout must be full or thin"), "layout")
	}
	levels := map[string]int{}
	if d.Space != nil {
		for i, level := range d.Space.Levels {
			if level.ID == "" || levels[level.ID] != 0 {
				return atField(fmt.Errorf("space.levels: invalid or repeated level %q", level.ID), "space", "levels", i, "id")
			}
			if level.SizeM < 0 {
				return atField(fmt.Errorf("space.levels: negative size for level %q", level.ID), "space", "levels", i, "size_m")
			}
			levels[level.ID] = i + 1
		}
		if d.Space.Kind == "net" {
			if err := d.Space.validateNet(); err != nil {
				return err
			}
		}
	}
	keys := map[string]bool{}
	for i := range d.Quantities {
		q := &d.Quantities[i]
		if !usableKey(q.Key) || keys[q.Key] {
			return atField(fmt.Errorf("quantities: invalid or repeated key %q", q.Key), "quantities", i, "key")
		}
		if q.Every < 0 {
			return atField(fmt.Errorf("quantities: negative every for %q", q.Key), "quantities", i, "every")
		}
		keys[q.Key] = true
		if q.Name == "" {
			q.Name = q.Key
		}
		if q.Up != "" && q.Up != "none" && q.Up != "sum" && q.Up != "mean" {
			return atField(fmt.Errorf("quantities: unknown aggregation %q for %q", q.Up, q.Key), "quantities", i, "up")
		}
		if len(q.Range) != 0 && (len(q.Range) != 2 || q.Range[0] >= q.Range[1]) {
			return atField(fmt.Errorf("quantities: %q needs an increasing two-number range", q.Key), "quantities", i, "range")
		}
		last := 0
		for j, f := range q.From {
			n := levels[f.To]
			if f.To == "" {
				n = max(1, len(levels))
			}
			if n <= last {
				return atField(fmt.Errorf("quantities: %q has an invalid provenance at level %q", q.Key, f.To), "quantities", i, "from", j, "to")
			}
			if !slices.Contains([]string{"", "none", "calc", "split", "made", "copy", "data"}, f.How) {
				return atField(fmt.Errorf("quantities: %q has an invalid provenance at level %q", q.Key, f.To), "quantities", i, "from", j, "how")
			}
			last = n
		}
	}
	for i, source := range d.Sources {
		if !usableKey(source.Key) || keys[source.Key] {
			return atField(fmt.Errorf("sources: invalid or repeated key %q", source.Key), "sources", i, "key")
		}
		keys[source.Key] = true
	}
	checks := map[string]bool{}
	for i, check := range d.Checks {
		if !usableKey(check.Key) || checks[check.Key] {
			return atField(fmt.Errorf("checks: invalid or repeated key %q", check.Key), "checks", i, "key")
		}
		checks[check.Key] = true
	}
	return nil
}

func usableKey(key string) bool {
	return key != "" && key == strings.TrimSpace(key) && !strings.ContainsAny(key, ",:")
}

func (s Space) validateNet() error {
	if len(s.Levels) < 2 {
		return atField(errors.New("space: a net needs at least two levels"), "space", "levels")
	}
	parents := make([]map[string]string, len(s.Levels))
	for i := range parents {
		parents[i] = map[string]string{}
	}
	places := map[string]int{s.Levels[0].ID: 0}
	for index, node := range s.Nodes {
		parent := s.Levels[0].ID
		for i := 1; i < len(s.Levels); i++ {
			id := s.CellID(node, i)
			if id == "" {
				return atField(fmt.Errorf("space.nodes: a node is missing its place at level %q", s.Levels[i].ID), "space", "nodes", index)
			}
			if earlier, known := places[id]; known && earlier != i {
				return atField(fmt.Errorf("space.nodes: place %q occurs at more than one level", id), "space", "nodes", index)
			}
			if earlier, known := parents[i][id]; known && (earlier != parent || i == len(s.Levels)-1) {
				return atField(fmt.Errorf("space.nodes: place %q repeats or belongs to two parents", id), "space", "nodes", index)
			}
			parents[i][id], places[id], parent = parent, i, id
		}
	}
	for index, link := range s.Links {
		if (len(link) != 2 && len(link) != 3) || !s.hasNodeID(placeID(link[0]), parents) || !s.hasNodeID(placeID(link[1]), parents) {
			return atField(errors.New("space.links: each link needs two known node IDs and optional positive weight"), "space", "links", index)
		}
		if len(link) == 3 {
			weight, ok := link[2].(float64)
			if !ok || weight <= 0 {
				return atField(errors.New("space.links: weight must be positive"), "space", "links", index, 2)
			}
		}
	}
	return nil
}

// At resolves the optional net topology in a frame's View. Levels and kind
// still come from the declaration. Omitted fields inherit; [] clears a field.
func (s *Space) At(value any) (*Space, bool, error) {
	if s == nil || s.Kind != "net" || value == nil {
		return s, false, nil
	}
	raw, err := json.Marshal(value)
	var fields struct{ Nodes, Links json.RawMessage }
	if err == nil {
		err = json.Unmarshal(raw, &fields)
	}
	if err != nil {
		return nil, false, fmt.Errorf("view.space: %w", err)
	}
	if fields.Nodes == nil && fields.Links == nil {
		return s, false, nil
	}
	out := *s
	if fields.Nodes != nil {
		out.Nodes = nil
		if err := readDeclarationJSON(fields.Nodes, &out.Nodes); err != nil {
			return nil, false, fmt.Errorf("view.space.nodes: %w", err)
		}
	}
	if fields.Links != nil {
		out.Links = nil
		if err := readDeclarationJSON(fields.Links, &out.Links); err != nil {
			return nil, false, fmt.Errorf("view.space.links: %w", err)
		}
	}
	if err := out.validateNet(); err != nil {
		return nil, false, fmt.Errorf("view.%w", err)
	}
	return &out, true, nil
}

func (s Space) hasNodeID(id string, parents []map[string]string) bool {
	_, ok := parents[len(s.Levels)-1][id]
	return ok
}

// CellID maps a leaf to one of its ancestor places, including itself.
func (s Space) CellID(node map[string]any, level int) string {
	switch level {
	case 0:
		return s.Levels[0].ID
	case len(s.Levels) - 1:
		return placeID(node["id"])
	default:
		return placeID(node[s.Levels[level].ID])
	}
}

func placeID(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return fmt.Sprint(x)
	}
	return ""
}

// DeclarationCatalog returns supplemental list fields; older metadata remains
// on the base catalog row even when this map is empty.
func (w World) DeclarationCatalog() map[string]any {
	fields := map[string]any{}
	d := w.Declaration
	if d == nil {
		return fields
	}
	if d.Clock != nil {
		fields["clock"] = d.Clock
	}
	if d.Ink != "" {
		fields["ink"] = d.Ink
	}
	if d.Paper != "" {
		fields["paper"] = d.Paper
	}
	if d.Fresh != "" {
		fields["fresh"] = d.Fresh
	}
	if d.Layout != "" {
		fields["layout"] = d.Layout
	}
	if d.Space != nil {
		fields["space"] = d.Space
	}
	if d.Quantities != nil {
		fields["quantities"] = d.Quantities
	}
	if len(d.Sources) != 0 {
		fields["sources"] = d.Sources
	}
	if len(d.Checks) != 0 {
		fields["checks"] = d.Checks
	}
	if len(d.UI) != 0 {
		fields["ui"] = d.UI
	}
	return fields
}

// Quantities returns the declarations or the unchanged legacy metric fields.
func (w World) Quantities() []Quantity {
	if w.Declaration != nil && w.Declaration.Quantities != nil {
		return w.Declaration.Quantities
	}
	out := make([]Quantity, 0, len(w.Metrics))
	for _, m := range w.Metrics {
		out = append(out, Quantity{Key: m.Key, Name: m.Name, Unit: m.Unit})
	}
	return out
}
