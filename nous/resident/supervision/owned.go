package supervision

import (
	"encoding/json"
	"reflect"
)

// Internal values have only typed JSON fields. No authoritative pointers cross
// the operational store boundary.
func owned[T any](value T) T {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	var copy T
	if err := json.Unmarshal(raw, &copy); err != nil {
		panic(err)
	}
	return copy
}

func ownState(state State) State { return owned(state) }

// copyCheckpoint is for the installation's own state after a typed JSON
// round trip (Load or save), never for a new submission. A checkpoint with
// no work authority has only normalized ordinary fields. Keep the grant
// codec and its seal check on the original path when authority is present.
func copyCheckpoint(state State) State {
	if state.WorkAuthority == nil {
		out := state
		if detachRecords(reflect.ValueOf(&out).Elem()) {
			return out
		}
		return ownState(state)
	}

	// Detach the growing ordinary history, but keep the codec for the rest.
	phases, memory := state.Phases, state.Memory
	if !detachRecords(reflect.ValueOf(&phases).Elem()) || !detachRecords(reflect.ValueOf(&memory).Elem()) {
		return ownState(state)
	}
	state.Phases, state.Memory = nil, MemoryState{}
	out := ownState(state)
	out.Phases, out.Memory = phases, memory
	return out
}

// Work on a value copy. Replace each pointer or slice before descending, so
// even a fallback leaves the source untouched. Keep [] distinct from null.
func detachRecords(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			p := reflect.New(v.Type().Elem())
			p.Elem().Set(v.Elem())
			v.Set(p)
			return detachRecords(p.Elem())
		}
	case reflect.Slice:
		if v.IsNil() {
			return true
		}
		items := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		reflect.Copy(items, v)
		v.Set(items)
		switch v.Type().Elem().Kind() {
		case reflect.String, reflect.Uint8:
			return true
		}
		for i := 0; i < v.Len(); i++ {
			if !detachRecords(v.Index(i)) {
				return false
			}
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			field := v.Field(i)
			if !field.CanSet() || !detachRecords(field) {
				return false
			}
		}
	case reflect.Bool, reflect.Int, reflect.Uint32, reflect.Uint64, reflect.String:
	default:
		return false
	}
	return true
}
