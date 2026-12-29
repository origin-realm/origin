// Package sample contains the small pieces shared by the built-in examples.
package sample

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/origin-realm/origin/worldpack/pack"
)

// Declare loads a file embedded in the executable. An invalid built-in file
// is a programmer error, not user input; the catalogue test loads every pack.
func Declare(raw []byte, world pack.World) pack.World {
	w, err := pack.LoadInlineDeclaration(raw, world)
	if err != nil {
		panic(world.ID + ": " + err.Error())
	}
	return w
}

func NoInput(raw []byte) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil || len(fields) > 0 {
		return errors.New("This step does not accept changes; use an empty object {}")
	}
	return nil
}

// NoChanges permits forking with the same starting state, but no edits.
func NoChanges(_ int, previous, change []byte) ([]byte, error) {
	if err := NoInput(change); err != nil {
		return nil, err
	}
	return bytes.Clone(previous), nil
}

// Choice accepts the same single string from the CLI or the browser's Hand.
// An omitted choice leaves the world's normal behavior in place.
func Choice(raw []byte, key string) (string, error) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil || fields == nil {
		return "", errors.New("Changes must be an object")
	}
	if len(fields) == 0 {
		return "", nil
	}
	var choice string
	if len(fields) != 1 || json.Unmarshal(fields[key], &choice) != nil || choice == "" {
		return "", fmt.Errorf("Set only %q, and give it a non-empty string", key)
	}
	return choice, nil
}
