package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Exports are replaceable views, never restart inputs. Publish by rename so
// a renderer cannot observe half a profile if the producing process dies.
func publish(name string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(name), ".solar-export-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(append(data, '\n')); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), name)
}

func checkFile(name string, v any) error {
	actual, err := os.ReadFile(name)
	if err != nil {
		return err
	}
	expected, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if !bytes.Equal(actual, append(expected, '\n')) {
		return fmt.Errorf("%s does not match the export from step-by-step replay", name)
	}
	return nil
}
