package counter

// The prover and the second judge are Python. Both travel inside the binary.

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

//go:embed prove.py
var proveScript string

//go:embed checker.py
var checkerScript string

// PythonLimit bounds one prover call and one in-process judge call.
const PythonLimit = 5 * time.Second

func python(parent context.Context, limit time.Duration, script string, input []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	name := os.Getenv("OH_PYTHON")
	if name == "" {
		name = "python3"
		if _, err := exec.LookPath(name); err != nil || os.PathSeparator == '\\' {
			name = "python"
		}
	}
	// The scripts are too long for a command line; a private directory holds
	// each one, and -I keeps the current directory out of module lookup.
	dir, err := os.MkdirTemp("", "counter-py-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "script.py")
	if err := os.WriteFile(file, []byte(script), 0600); err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, name, "-I", "-B", "-X", "utf8", file)
	command.Stdin = bytes.NewReader(input)
	command.WaitDelay = time.Second
	out, err := command.Output()
	if parent.Err() != nil {
		return nil, parent.Err()
	}
	var exit *exec.ExitError
	// Exit 3 is the judge saying it ran out; -1 is a kill by signal.
	if ctx.Err() != nil || errors.As(err, &exit) && (exit.ExitCode() == 3 || exit.ExitCode() == -1) {
		return nil, ErrUnfinished
	}
	if errors.As(err, &exit) {
		tail := exit.Stderr[max(0, len(exit.Stderr)-400):]
		return nil, errors.New("Python script error: " + string(tail))
	}
	if err != nil {
		return nil, errors.New("could not run Python script: " + err.Error())
	}
	return out, nil
}

// Prove turns rule lines into certificates. It only proposes.
func Prove(ctx context.Context, request []byte) ([]byte, error) {
	return python(ctx, PythonLimit, proveScript, request)
}
