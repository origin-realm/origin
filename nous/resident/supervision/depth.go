package supervision

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// A journal is read back by encoding/json, which stops at this many nested
// arrays and objects. Marshaling checks each raw value on its own, so a record
// can be written and never read again. Every write is checked by the reader's
// own rule before its first byte; the walk below only names the cell.
const decoderDepth = 10000

var errTooDeep = fmt.Errorf("%w: nested too deeply to be read back", ErrInvalid)

// readableCopy runs a copy that decodes what it encodes, as a reopen does.
// Such a copy panics on a value that cannot be read back: refuse that value.
// Any other panic is not ours to answer.
func readableCopy[T any](copyValue func(T) T, value T, path string, outer int) (out T, err error) {
	defer func() {
		if raised := recover(); raised != nil {
			if cell, levels := deepestCell(value, path, outer); levels >= decoderDepth {
				err = tooDeep(cell, levels)
				// Keep the reader's own complaint behind the refusal.
				if cause, ok := raised.(error); ok {
					err = errors.Join(err, cause)
				}
				return
			}
			panic(raised)
		}
	}()
	return copyValue(value), nil
}

func tooDeep(cell string, levels int) error {
	return fmt.Errorf("%w: %s reaches %d levels", errTooDeep, cell, levels)
}

// recordFits checks one memory record at the depth it has inside a State.
func recordFits(index int, record MemoryRecord) error {
	raw, err := json.Marshal(State{Memory: MemoryState{Records: []MemoryRecord{record}}})
	if err == nil && json.Valid(raw) {
		return nil
	}
	// The State, its memory and the record list are above the record.
	if cell, levels := deepestCell(record, fmt.Sprintf("memory.records[%d]", index), 3); levels >= decoderDepth {
		return tooDeep(cell, levels)
	}
	return fmt.Errorf("%w: memory cannot be read in state", ErrInvalid)
}

// deepestCell finds the raw JSON field that reaches furthest down, counting the
// outer containers already above value.
func deepestCell(value any, path string, outer int) (cell string, levels int) {
	var walk func(reflect.Value, string, int)
	walk = func(v reflect.Value, at string, above int) {
		switch v.Kind() {
		case reflect.Pointer:
			if !v.IsNil() {
				walk(v.Elem(), at, above)
			}
		case reflect.Struct:
			for i := range v.NumField() {
				field := v.Type().Field(i)
				name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
				switch {
				case !field.IsExported() || name == "-":
				case field.Anonymous && name == "":
					walk(v.Field(i), at, above)
				case at == "":
					walk(v.Field(i), name, above+1)
				default:
					walk(v.Field(i), at+"."+name, above+1)
				}
			}
		case reflect.Slice:
			if v.Type().Elem().Kind() == reflect.Uint8 {
				if raw, ok := v.Interface().(json.RawMessage); ok {
					if total := above + rawDepth(raw); total > levels {
						cell, levels = at, total
					}
				}
				return
			}
			for i := range v.Len() {
				walk(v.Index(i), fmt.Sprintf("%s[%d]", at, i), above+1)
			}
		}
	}
	walk(reflect.ValueOf(value), path, outer)
	return cell, levels
}

func rawDepth(raw []byte) (deepest int) {
	depth, quoted := 0, false
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case quoted && c == '\\':
			i++
		case c == '"':
			quoted = !quoted
		case quoted:
		case c == '[' || c == '{':
			depth++
			deepest = max(deepest, depth)
		case c == ']' || c == '}':
			depth--
		}
	}
	return deepest
}
