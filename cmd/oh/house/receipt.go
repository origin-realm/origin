package house

import (
	"encoding/json"
	"errors"
)

// singleValue rejects ambiguous receipt fields. encoding/json would otherwise
// overwrite repeated scalars or merge two partial copies of an object.
type singleValue[T any] struct {
	Value *T
	seen  bool
}

func (v *singleValue[T]) UnmarshalJSON(data []byte) error {
	if v.seen {
		return errors.New("duplicate response field")
	}
	v.seen = true
	return json.Unmarshal(data, &v.Value)
}

func (v singleValue[T]) orZero() T {
	if v.Value != nil {
		return *v.Value
	}
	var zero T
	return zero
}

// Approval is a verdict field that cannot be repeated or silently defaulted.
type Approval = singleValue[bool]
