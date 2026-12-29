package pack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

type jsonLocation struct {
	line int
	err  error
}

func (e jsonLocation) Error() string { return fmt.Sprintf("line %d: %v", e.line, e.err) }
func (e jsonLocation) Unwrap() error { return e.err }

type declarationField struct {
	err  error
	path []any // object keys and zero-based array indexes
}

func atField(err error, path ...any) error { return declarationField{err, path} }
func (e declarationField) Error() string   { return e.err.Error() }
func (e declarationField) Unwrap() error   { return e.err }

// DeclarationFieldError locates a semantic error in the original, decoded
// world.json. Path components are JSON field names and zero-based indexes.
func DeclarationFieldError(raw []byte, err error, path ...any) error {
	return declarationError(raw, atField(err, path...))
}

func declarationError(raw []byte, err error) error {
	var field declarationField
	if len(raw) == 0 || !errors.As(err, &field) {
		return fmt.Errorf("world.json: %w", err)
	}
	offset := jsonFieldOffset(raw, field.path)
	line := 1 + bytes.Count(raw[:offset], []byte{'\n'})
	var location jsonLocation
	if raw[offset] != '"' && errors.As(err, &location) {
		line += location.line - 1 // An inline array's decoder counts from its opening bracket.
	}
	return fmt.Errorf("world.json:%d: %w", line, err)
}

// Locate a semantic error in the original JSON, not in a re-encoded object.
// If a required member was omitted, point to the containing object.
func jsonFieldOffset(raw []byte, path []any) int {
	position := fieldPosition{value: -1}
	position.visit(raw, 0, path, reflect.TypeFor[declarationFile]())
	if position.value >= 0 {
		return position.value
	}
	return position.container
}

type fieldPosition struct {
	value     int // -1 until an effective value is encountered
	container int
}

func (p *fieldPosition) visit(raw []byte, base int, path []any, field reflect.Type) {
	first := len(raw) - len(bytes.TrimLeft(raw, " \t\r\n"))
	start := base + first
	isNull := bytes.Equal(raw[first:], []byte("null"))
	if isNull && field != nil {
		switch field.Kind() {
		case reflect.Pointer, reflect.Slice:
			// Null clears these declaration fields.
		default:
			// encoding/json ignores null for non-pointer structs and scalars.
			// If there is no effective value yet, point at the explicit null.
			if p.value < 0 {
				p.container = start
			}
			return
		}
	}
	if len(path) == 0 {
		p.value = start
		return
	}
	p.container = start
	// Inline raw arrays are replaced wholesale, unlike repeated struct objects.
	if isNull || field == reflect.TypeFor[json.RawMessage]() {
		p.value = -1
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	open, _ := d.Token() // the declaration was already decoded successfully
	if open != json.Delim('{') && open != json.Delim('[') {
		return
	}
	if open == json.Delim('[') && !d.More() {
		p.value = -1 // An empty slice is assigned anew by encoding/json.
	}
	member := declarationMember(field, path[0])
	for index := 0; d.More(); index++ {
		var key any = index
		if open == json.Delim('{') {
			key, _ = d.Token()
		}
		var value json.RawMessage
		if d.Decode(&value) != nil {
			break
		}
		matches := key == path[0]
		if name, ok := key.(string); ok {
			want, ok := path[0].(string)
			matches = ok && strings.EqualFold(name, want)
		}
		if matches {
			p.visit(value, base+int(d.InputOffset())-len(value), path[1:], member)
		}
	}
}

// The diagnostic paths use the declaration's JSON field names. Only the
// member type is needed here, to tell whether null clears it or is ignored.
func declarationMember(container reflect.Type, key any) reflect.Type {
	if container == nil || container == reflect.TypeFor[json.RawMessage]() {
		return nil
	}
	if container.Kind() == reflect.Pointer {
		container = container.Elem()
	}
	switch key := key.(type) {
	case string:
		if container.Kind() == reflect.Struct {
			for _, field := range reflect.VisibleFields(container) {
				name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
				if name == key {
					return field.Type
				}
			}
		}
	case int:
		if container.Kind() == reflect.Slice {
			return container.Elem()
		}
	}
	return nil
}
