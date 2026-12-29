package pack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"unicode/utf8"
)

// SourceInputs is an immutable snapshot of the JSON files named by the
// declaration. Accessors return copies, so a rule cannot mutate the snapshot.
type SourceInputs struct {
	files   map[string][]byte
	probe   string
	wasRead *atomic.Bool
}

func (in SourceInputs) Bytes(key string) ([]byte, bool) {
	raw, ok := in.TransportBytes(key)
	if ok {
		in.RecordRead(key)
	}
	return raw, ok
}

// TransportBytes copies bytes into a subprocess without claiming that its
// rule actually read them. The adapter reports the rule's read separately.
func (in SourceInputs) TransportBytes(key string) ([]byte, bool) {
	raw, ok := in.files[key]
	return bytes.Clone(raw), ok
}

// RecordRead acknowledges an explicit rule read from a subprocess adapter.
func (in SourceInputs) RecordRead(key string) {
	if in.wasRead != nil && in.probe == key {
		in.wasRead.Store(true)
	}
}

func (in SourceInputs) JSON(key string, out any) error {
	raw, ok := in.Bytes(key)
	if !ok {
		return fmt.Errorf("source %q has no explicit input file", key)
	}
	return json.Unmarshal(raw, out)
}

// SourceRules are the deterministic entry points using one input snapshot.
type SourceRules struct {
	Initial func() ([]byte, error)
	Advance func(step int, prev, input []byte) ([]byte, error)
	Change  func(at int, prev, change []byte) ([]byte, error)
	View    func(state []byte) (map[string]any, error)
	Cells   func(state []byte) (map[string][]any, error)
	Point   func(state []byte, where, level string) (map[string]any, error)
}

func (w *World) loadInputs(dir string) error {
	if w.Declaration == nil {
		return nil
	}
	in := SourceInputs{files: make(map[string][]byte)}
	for i, source := range w.Declaration.Sources {
		if source.File == "" {
			continue
		}
		raw, err := readLocal(dir, source.File)
		if err != nil {
			return atField(fmt.Errorf("sources[%d].file: source %q: %w", i, source.Key, err), "sources", i, "file")
		}
		if !utf8.Valid(raw) || !json.Valid(raw) {
			return atField(fmt.Errorf("sources[%d].file: source %q: expected UTF-8 JSON", i, source.Key), "sources", i, "file")
		}
		in.files[source.Key] = raw
	}
	w.Declaration.inputs = in
	if w.BindSources == nil {
		return nil
	}
	bound, err := w.BindDeclaredSources()
	if err != nil {
		return fmt.Errorf("bind local sources: %w", err)
	}
	*w = bound
	return nil
}

// BindDeclaredSources binds the already loaded snapshot. Subprocess adapters
// can install BindSources after parsing the declaration and starting the rule.
func (w World) BindDeclaredSources() (World, error) {
	if w.BindSources == nil || w.Declaration == nil {
		return w, nil
	}
	return w.bind(w.Declaration.inputs)
}

func (w World) bind(in SourceInputs) (World, error) {
	rules, err := w.BindSources(in)
	if err != nil {
		return w, err
	}
	if rules.Initial == nil || rules.Advance == nil || rules.Change == nil || rules.View == nil {
		return w, errors.New("source rules need Initial, Advance, Change and View")
	}
	w.Initial, w.Advance, w.Change, w.View = rules.Initial, rules.Advance, rules.Change, rules.View
	if rules.Cells != nil {
		w.Cells = rules.Cells
	}
	if rules.Point != nil {
		w.Point = rules.Point
	}
	return w, nil
}

// PerturbSource binds the same rule to a deterministic substitute for exactly
// one input, leaving the other real files and original snapshot untouched.
// It is a falsification probe, not proof that a rule has no other inputs.
func (w World) PerturbSource(key string) (World, error) {
	if w.Declaration == nil || w.BindSources == nil {
		return w, errors.New("rule has no explicit local source input binding")
	}
	in := w.Declaration.inputs
	raw, ok := in.Bytes(key)
	if !ok {
		return w, errors.New("source has no explicit input file")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var v any
	if err := decoder.Decode(&v); err != nil {
		return w, err
	}
	replacement, changed := perturb(v, rand.New(rand.NewSource(1)))
	if !changed {
		return w, errors.New("source has no values to perturb")
	}
	replaced, err := json.Marshal(replacement)
	if err != nil {
		return w, err
	}
	files := make(map[string][]byte, len(in.files))
	for name, content := range in.files {
		files[name] = content
	}
	files[key] = replaced
	d := *w.Declaration
	d.inputs = SourceInputs{files: files, probe: key, wasRead: new(atomic.Bool)}
	w.Declaration = &d
	return w.bind(d.inputs)
}

// ObservedSource reports a rule read of the current substitute input, not
// merely that the package loader sent those bytes to the rule process.
func (w World) ObservedSource(key string) bool {
	if w.Declaration == nil {
		return false
	}
	in := w.Declaration.inputs
	return in.wasRead != nil && in.probe == key && in.wasRead.Load()
}

func perturb(v any, rng *rand.Rand) (any, bool) {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for key := range x {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		changed := false
		for _, key := range keys {
			replacement, differs := perturb(x[key], rng)
			x[key], changed = replacement, changed || differs
		}
		return x, changed
	case []any:
		changed := false
		for i, item := range x {
			replacement, differs := perturb(item, rng)
			x[i], changed = replacement, changed || differs
		}
		return x, changed
	case json.Number:
		n := rng.Intn(16) + 1
		if x == json.Number(strconv.Itoa(n)) {
			n++
		}
		return json.Number(strconv.Itoa(n)), true
	case bool:
		return !x, true
	case string:
		if x == "" {
			return x, false
		}
		var b strings.Builder
		for _, r := range x {
			switch {
			case r >= '0' && r <= '9':
				r = '0' + (r-'0'+1+rune(rng.Intn(9)))%10
			case r >= 'A' && r <= 'Z':
				r = 'A' + (r-'A'+1+rune(rng.Intn(25)))%26
			case r >= 'a' && r <= 'z':
				r = 'a' + (r-'a'+1+rune(rng.Intn(25)))%26
			default:
				r = rune('a' + rng.Intn(26))
			}
			b.WriteRune(r)
		}
		return b.String(), true
	default:
		return x, false
	}
}
