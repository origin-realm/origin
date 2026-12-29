package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const originalReplayUsage = "Read-only lookup by original: oh --ledger <standalone-local-material-volume-you-may-read-in-full> --material replay --original <original-file>. Do not combine with other options."

var errOriginalReplayUsage = errors.New(originalReplayUsage)

func originalReplayOption(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return name == "--original" || name == "-original"
}

// Let Go's flag parser claim argument values before treating an original-like
// token as this mode's flag. Use the same registrations as the older commands.
func parseOriginalReplayOptions(options []string) (path string, requested, valid bool) {
	if !slices.ContainsFunc(options, originalReplayOption) {
		return "", false, false
	}
	flags := flag.NewFlagSet("replay", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var replay replayOptions
	registerReplayOptions(flags, true, &replay)
	registerResidentCarryDestination(flags)
	count := 0
	flags.Func("original", "", func(value string) error {
		count++
		path = value
		return nil
	})
	err := flags.Parse(options)
	if count == 0 {
		// A missing value leaves no parsed flag; the fixed parser error or
		// an original flag stranded after invalid/positional args must refuse.
		missing := err != nil && err.Error() == "flag needs an argument: -original"
		return "", missing || slices.ContainsFunc(flags.Args(), originalReplayOption), false
	}
	valid = err == nil && count == 1 && flags.NFlag() == 1 && flags.NArg() == 0 &&
		!slices.Contains(options, "--") && strings.TrimSpace(path) != "" && !strings.HasPrefix(path, "-")
	return path, true, valid
}

func runOriginalReplay(ctx context.Context, globals []string, path string, output io.Writer) error {
	global := flag.NewFlagSet("oh", flag.ContinueOnError)
	global.SetOutput(io.Discard)
	var dir string
	global.Func("ledger", "", func(value string) error {
		if dir != "" || strings.TrimSpace(value) == "" {
			return errOriginalReplayUsage
		}
		dir = value
		return nil
	})
	material := false
	global.BoolFunc("material", "", func(value string) error {
		if material || value != "true" {
			return errOriginalReplayUsage
		}
		material = true
		return nil
	})
	if err := global.Parse(globals); err != nil || !material || dir == "" || global.NArg() != 0 {
		return errOriginalReplayUsage
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	dir, err := filepath.Abs(dir)
	if err != nil || !residentScopeLocalPath(dir) {
		return errors.New("Invalid volume path; specify a standalone local material volume")
	}
	info, err := os.Stat(dir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return errors.New("The target material volume was not found; no records were checked")
	case err != nil:
		return errors.New("Could not read the target material volume; no records were checked")
	case !info.IsDir():
		return errors.New("The target is not a material volume directory; no records were checked")
	}
	path, err = filepath.Abs(path)
	if err != nil || !residentScopeLocalPath(path) {
		return errors.New("Pass the path to a readable local original file to --original, not the file contents")
	}
	original, err := readResidentFlagInput(path, "Pass the path to a readable local original file to --original, not the file contents")
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(original)) == 0 {
		return errors.New("The --original file must be nonempty UTF-8 and at most 2 MiB")
	}

	cmd := command{dir: dir, stdout: output, materialOnly: true, explicitLedger: true}
	cmd.initializeLedger(nil)
	return cmd.showResult(ctx, false, false, "", "", nil, original)
}

type originalReplayResult struct {
	Matches  []resident.OriginalMatch `json:"matches"`
	FollowUp string                   `json:"followUp,omitempty"`
}

// The snapshot has already been verified. Read the exact opening object once
// for all matching questions; the history projector never reads the archive.
func lookupReplayedOriginal(ctx context.Context, dir string, s oh.Snapshot, original []byte) (originalReplayResult, error) {
	ref := oh.BytesDigest(original)
	checked := false
	matches, err := resident.ProjectOriginalHistory(ctx, s, func(q oh.Question) (bool, error) {
		if q.Material != ref {
			return false, nil
		}
		if !resident.IsQuestion(q) || len(q.Check) < 2 || oh.Ref(q.Check[1]) != q.Material {
			return false, errors.New("Could not verify the original used to open the task")
		}
		if !checked {
			archive, err := resident.Open(dir)
			if err != nil {
				return false, errors.New("Could not open the archive for the original used to open the task")
			}
			raw, err := archive.Raw(ctx, q.Material)
			if err != nil || !bytes.Equal(raw, original) {
				return false, errors.New("Could not verify the original bytes used to open the task")
			}
			checked = true
		}
		return true, nil
	})
	if err != nil {
		var matchErr *resident.OriginalMatchError
		if errors.As(err, &matchErr) && matchErr.Cause != nil {
			return originalReplayResult{}, originalStepFailure(matchErr.Cause.Error(), matchErr.Step)
		}
		return originalReplayResult{}, err
	}

	result := originalReplayResult{Matches: matches}
	for _, match := range matches {
		if len(match.Submissions) != 0 {
			result.FollowUp = "replay --submission <complete-submission-ticket>"
			break
		}
	}
	return result, nil
}

func originalStepFailure(stage string, step int) error {
	return fmt.Errorf("%s at step %d", stage, step)
}

// Replay errors predate this narrow view. Keep only trusted stage text and
// step numbers from the replay's fixed prefixes, never the underlying message.
func originalReplayFailure(stage string, err error) error {
	for _, format := range []string{"step %d", "timeline: step %d", "timeline: genesis (step %d", "unexpected acceptance event at step %d", "old volume: step %d"} {
		var step int
		if _, scanErr := fmt.Sscanf(err.Error(), format, &step); scanErr == nil && step >= 0 {
			return originalStepFailure(stage, step)
		}
	}
	return errors.New(stage)
}

func originalMaterialCheckFailure(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// resident.Check wraps the failing row's detail error; only inspect the
	// inner entry prefix so a quoted task cannot be mistaken for a step.
	const stage = "Could not verify material across the volume"
	if detail := errors.Unwrap(err); detail != nil {
		var step int
		if _, scanErr := fmt.Sscanf(detail.Error(), "Resident ledger step %d: ", &step); scanErr == nil && step > 0 {
			return originalStepFailure(stage, step)
		}
		if strings.HasPrefix(detail.Error(), "Question original could not be verified\n") {
			return errors.New(stage + ": could not verify the original used to open the task")
		}
		if strings.HasPrefix(detail.Error(), "Could not open the resident originals archive: ") {
			return errors.New(stage + ": Could not open the archive for the original used to open the task")
		}
	}
	return errors.New(stage)
}
