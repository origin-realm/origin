package main

import (
	"encoding/binary"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/origin-realm/origin/world/earth/weather/dyn"
)

func run() error {
	initial := flag.String("initial", "", "path to the HS94 128×64×5 T.init")
	steps := flag.Int("steps", 10, "number of 450-second steps (0 for initialization only)")
	days := flag.Int("days", 0, "run the 72×36×8 climate case through this model day (1–1200)")
	summary := flag.String("summaries", "", "write step (short case) or daily (climate case) digests to a new file")
	seals := flag.String("hourly-seals", "", "write only complete hourly seals to a new file")
	checkpoint := flag.String("checkpoint", "", "climate checkpoint file, replaced every 15 days and on completion")
	resume := flag.String("resume", "", "resume climate case from a complete checkpoint")
	dumpDir := flag.String("dump-dir", "", "write optional stage diagnostics to an existing directory")
	phi := flag.String("initial-geopotential", "", "write the first momentum step's geopotential to a new binary file")
	flag.Parse()
	if *initial == "" || flag.NArg() != 0 {
		flag.Usage()
		return fmt.Errorf("supply -initial T.init")
	}
	input, err := os.Open(*initial)
	if err != nil {
		return err
	}
	defer input.Close()
	var summaries io.Writer
	if *summary != "" {
		file, err := os.OpenFile(*summary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		defer file.Close()
		summaries = file
	}
	var hourlySeals io.Writer
	if *seals != "" {
		if *days == 0 && *steps == 0 {
			return fmt.Errorf("hourly seals require a stepped dry run")
		}
		file, err := os.OpenFile(*seals, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		defer file.Close()
		hourlySeals = file
	}
	if *days != 0 {
		if *phi != "" || *dumpDir != "" || *steps != 10 {
			return fmt.Errorf("-days cannot be combined with short-case options")
		}
		initialPath, err := filepath.Abs(*initial)
		if err != nil {
			return err
		}
		if *checkpoint != "" {
			checkpointPath, err := filepath.Abs(*checkpoint)
			if err != nil {
				return err
			}
			if info, err := os.Stat(checkpointPath); err == nil {
				initialInfo, err := input.Stat()
				if err != nil {
					return err
				}
				if os.SameFile(info, initialInfo) {
					return fmt.Errorf("checkpoint cannot replace T.init")
				}
			}
			if checkpointPath == initialPath {
				return fmt.Errorf("checkpoint cannot replace T.init")
			}
		}
		return dyn.RunClimate(input, os.Stdout, dyn.ClimateOptions{
			Days: *days, Resume: *resume, Checkpoint: *checkpoint, Summaries: summaries, HourlySeals: hourlySeals,
		})
	}
	if *checkpoint != "" || *resume != "" {
		return fmt.Errorf("checkpoint options require -days")
	}
	if *steps != 0 {
		if *phi != "" {
			return fmt.Errorf("-initial-geopotential requires -steps 0; use -dump-dir for stepped output")
		}
		var dump dyn.Dump
		if *dumpDir != "" {
			dump = func(step int, field string, data []float64) error {
				name := filepath.Join(*dumpDir, fmt.Sprintf("%02d-%s.bin", step, field))
				file, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
				if err != nil {
					return err
				}
				writeErr := binary.Write(file, binary.BigEndian, data)
				closeErr := file.Close()
				if writeErr != nil {
					return writeErr
				}
				return closeErr
			}
		}
		return dyn.RunHS94(input, os.Stdout, summaries, hourlySeals, *steps, dump)
	}
	var field io.Writer
	if *phi != "" {
		output, err := os.OpenFile(*phi, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		field = output
		defer output.Close()
	}
	return dyn.DiagnoseInitial(input, os.Stdout, field)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "hs94:", err)
		os.Exit(1)
	}
}
