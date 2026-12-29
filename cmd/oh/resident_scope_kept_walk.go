package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"path/filepath"

	"github.com/origin-realm/origin/worldpack/oh"
	"github.com/origin-realm/origin/worldpack/oh/resident"
	"github.com/origin-realm/origin/worldpack/oh/rules"
)

const (
	residentKeptWalkArgs       = "--work-scope resident browse"
	residentKeptWalkHint       = "Browse shared materials: oh " + residentKeptWalkArgs + ". Lists only individual items explicitly shared in this scope; no seat name required."
	residentKeptWalkWayfinding = "Run the following with the same authorized executable: " + residentKeptWalkArgs + ". This points to the browse view; it does not imply any material is available."
)

const residentKeptWalkMeaning = "Only items currently confirmed as shared are listed. This is not a full material index, and the source files have not been checked yet. Use the selected item's openCommand to open just that item."

type keptWalkCard struct {
	Hint        string `json:"hint"`
	OpenCommand string `json:"openCommand"`
}

type keptWalkMenu struct {
	Items   []keptWalkCard `json:"items"`
	Meaning string         `json:"meaning"`
}

func runResidentKeptWalk(ctx context.Context, args []string, output io.Writer, executable func() (string, error)) error {
	flags := flag.NewFlagSet("--work-scope resident browse", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	selection := flags.String("select", "", "")
	if len(args) != 0 && (validateResidentPickFlags(flags, args) != nil || parse(flags, args) != nil ||
		!rules.ValidRef(oh.Ref(*selection))) {
		return errors.New("Use oh --work-scope resident browse to list the explicitly shared items, then use the selected item's openCommand")
	}
	if executable == nil {
		return errors.New("Could not locate the local executable for the work scope")
	}
	program, err := executable()
	if err != nil {
		return errors.New("Could not locate the local executable for the work scope")
	}
	scope, err := resident.ReadKeptWalkScope(program)
	if err != nil {
		return err
	}

	var original *resident.KeptWalkOriginal
	writer := command{stdout: residentScopeMenuWriter(func(p []byte) (int, error) {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if original != nil {
			if err := scope.RecheckSelection(ctx, *original); err != nil {
				return 0, err
			}
		} else if err := scope.Unchanged(); err != nil {
			return 0, err
		}
		n, err := output.Write(p)
		if err == nil && n != len(p) {
			err = io.ErrShortWrite
		}
		return n, err
	})}

	if *selection != "" {
		selected, err := scope.Read(ctx, oh.Ref(*selection))
		if err != nil {
			return err
		}
		original = &selected
		return writer.write(struct {
			Body string `json:"body"`
		}{Body: string(selected.Body)})
	}

	hints, err := scope.Hints(ctx)
	if err != nil {
		return err
	}
	programCommand := (command{executable: filepath.Clean(program)}).residentProgramCommand()
	base := programCommand + " --work-scope resident browse --select "
	menu := keptWalkMenu{Items: make([]keptWalkCard, 0, len(hints)), Meaning: residentKeptWalkMeaning}
	for _, hint := range hints {
		menu.Items = append(menu.Items, keptWalkCard{Hint: hint.Hint, OpenCommand: base + string(hint.Selection)})
	}
	return writer.write(menu)
}
