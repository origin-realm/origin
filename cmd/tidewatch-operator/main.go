// Command tidewatch-operator creates, inspects and advances explicitly
// authorized work for the sealed ReservoirWork profile.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/reservoirwork"
)

const maxInputBytes = 64 << 10

func main() {
	if code := run(os.Args[1:], os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("tidewatch-operator", flag.ContinueOnError)
	flags.SetOutput(stderr)
	mode := flags.String("mode", "", "create, inspect, prepare, submit, or continue")
	directory := flags.String("dir", "", "absolute installation directory")
	cutFile := flags.String("cut", "", "absolute path of externally retained cut JSON")
	requestID := flags.String("request-id", "", "new request ID for prepare only")
	requestFile := flags.String("request", "", "absolute path of an authored GrantRequest JSON")
	grant := flags.String("grant", "", "current grant ID to continue")
	trusted := flags.Bool("trusted-operator", false, "attest local operator access; required to change the installation or read goal evidence")
	private := flags.Bool("private", false, "include private inspection detail; requires -trusted-operator")
	profile := flags.String("profile", "", "required profile: reservoirwork")
	fixturePlan := flags.String("fixture-plan", "", "optional initial offline content plan")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || *profile != "reservoirwork" {
		fmt.Fprintln(stderr, "tidewatch-operator: this build requires -profile reservoirwork and accepts no positional arguments")
		return 2
	}
	if !ordinaryAbsolute(*directory) {
		fmt.Fprintln(stderr, "tidewatch-operator: -dir must be an ordinary absolute installation path")
		return 2
	}
	if !*trusted && (*mode != "inspect" || *private) {
		fmt.Fprintln(stderr, "tidewatch-operator: effect decisions, request preparation and private inspection require -trusted-operator")
		return 2
	}
	if err := validatePreparationFlags(flags, *mode); err != nil {
		fmt.Fprintf(stderr, "tidewatch-operator: %v\n", err)
		return 2
	}
	settings := reservoirwork.Operation{
		Mode: *mode, Directory: *directory, GrantID: *grant, FixturePlan: *fixturePlan,
		Access: supervision.OperatorAccess{TrustedOperator: *trusted, IncludePrivate: *private},
	}
	if err := loadInputs(&settings, *cutFile, *requestFile, *requestID); err != nil {
		fmt.Fprintf(stderr, "tidewatch-operator: %v\n", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	binding, err := reservoirwork.NewBinding()
	if err == nil {
		var output any
		if settings.Mode == "prepare" {
			request, prepareErr := binding.Prepare(ctx, settings.Directory, *settings.Cut, *requestID, settings.Access)
			err = prepareErr
			if err == nil {
				output = request
			}
		} else {
			result, runErr := binding.Run(ctx, settings)
			err = runErr
			if result != nil {
				output = result
			}
		}
		if output != nil {
			if writeErr := writeJSON(stdout, output); writeErr != nil {
				err = errors.Join(err, fmt.Errorf("write JSON: %w", writeErr))
			}
		}
	}
	if err != nil {
		fmt.Fprintf(stderr, "tidewatch-operator %s: %v\n", *mode, err)
		return 1
	}
	return 0
}

func writeJSON(destination io.Writer, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	written, err := destination.Write(raw)
	if err == nil && written != len(raw) {
		return io.ErrShortWrite
	}
	return err
}

// Check the presence of each flag, not just its value. A blank effect flag
// must not silently become part of a read-only preparation.
func validatePreparationFlags(flags *flag.FlagSet, mode string) error {
	var err error
	flags.Visit(func(f *flag.Flag) {
		if mode == "prepare" {
			switch f.Name {
			case "request", "grant", "fixture-plan", "private":
				err = fmt.Errorf("prepare does not accept -%s", f.Name)
			}
		} else if f.Name == "request-id" {
			err = errors.New("-request-id is only for prepare")
		}
	})
	return err
}

func loadInputs(o *reservoirwork.Operation, cutFile, requestFile, requestID string) error {
	switch o.Mode {
	case "create", "inspect":
		if cutFile != "" || requestFile != "" || o.GrantID != "" {
			return errors.New("create and inspect take no -cut, -request or -grant")
		}
	case "prepare":
		if cutFile == "" || requestID == "" {
			return errors.New("prepare requires -cut and -request-id")
		}
	case "submit":
		if cutFile == "" || requestFile == "" || o.GrantID != "" {
			return errors.New("submit requires -cut and -request, without -grant")
		}
	case "continue":
		if cutFile == "" || requestFile != "" {
			return errors.New("continue requires -cut, without -request")
		}
	default:
		return fmt.Errorf("unknown mode %q (use create, inspect, prepare, submit, continue)", o.Mode)
	}
	if o.FixturePlan != "" && o.Mode != "create" && !(o.Mode == "continue" && o.GrantID == "") {
		return errors.New("-fixture-plan is only for initial content work")
	}
	if o.FixturePlan != "" {
		if _, _, err := reservoirwork.Providers(o.FixturePlan); err != nil {
			return err
		}
	}
	if cutFile == "" {
		return nil
	}
	cutPath, err := externalInput(o.Directory, cutFile)
	if err != nil {
		return err
	}
	var requestPath string
	if requestFile != "" {
		requestPath, err = externalInput(o.Directory, requestFile)
		if err != nil {
			return err
		}
		if samePath(cutPath, requestPath) {
			return errors.New("cut and request must be distinct input files")
		}
	}
	o.Cut = new(supervision.OperatorCut)
	if err := readInput(cutPath, o.Cut); err != nil {
		return err
	}
	if requestPath != "" {
		o.Request = new(supervision.GrantRequest)
		return readInput(requestPath, o.Request)
	}
	return nil
}

func ordinaryAbsolute(path string) bool {
	normalized := strings.ReplaceAll(path, "\\", "/")
	return filepath.IsAbs(path) && !strings.HasPrefix(normalized, "//?/") && !strings.HasPrefix(normalized, "//./")
}

func samePath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if filepath.Separator == '\\' {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func insideInstallation(directory, path string) bool {
	rel, err := filepath.Rel(directory, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func externalInput(directory, path string) (string, error) {
	if !ordinaryAbsolute(path) {
		return "", errors.New("-cut and -request must name ordinary absolute input files")
	}
	if insideInstallation(directory, path) {
		return "", errors.New("cut and request inputs must stay outside the installation")
	}
	// Resolve the parent as well as the installation; an outside-looking
	// path must not re-enter the carrier through a directory alias.
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	target, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return "", err
	}
	resolved := filepath.Join(parent, filepath.Base(path))
	if insideInstallation(target, resolved) {
		return "", errors.New("cut and request inputs must stay outside the installation")
	}
	return resolved, nil
}

// readInput reads a single bounded ordinary file once. Decoding into the typed
// request preserves RawMessage bytes; neither this command nor the supervisor
// refreshes the caller's expected cut from live status.
func readInput(path string, target any) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxInputBytes {
		return fmt.Errorf("%s is not an ordinary input of at most %d bytes", path, maxInputBytes)
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxInputBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxInputBytes {
		return fmt.Errorf("%s exceeds %d bytes", path, maxInputBytes)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode %s: %w", path, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s has trailing JSON or data", path)
	}
	return nil
}
