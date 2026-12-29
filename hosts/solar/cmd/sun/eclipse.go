package main

import (
	"errors"
	"flag"
	"fmt"
	"io"

	"github.com/origin-realm/origin/hosts/solar/eclipse"
)

const eclipseHelp = "sun eclipse hindcast -ref NASA.json -eop dut1.csv [-rehearsal-sites sites.json]\n" +
	"sun eclipse seal -ledger ledger-dir -config seal-input.json\n" +
	"sun eclipse replay -ledger ledger-dir\n" +
	"sun eclipse fingerprint -ledger ledger-dir"

func runEclipse(args []string, w, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(w, eclipseHelp)
		return 0
	}
	result, err := eclipseAction(args)
	if err == nil {
		_, err = w.Write(result)
	}
	if err != nil {
		fmt.Fprintf(stderr, "sun eclipse %s: %v (run sun eclipse help for commands)\n", args[0], err)
		return 1
	}
	return 0
}

func eclipseAction(args []string) ([]byte, error) {
	action := args[0]
	flags := flag.NewFlagSet("sun eclipse "+action, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var dir, config, reference, eop, rehearsal string
	switch action {
	case "hindcast":
		flags.StringVar(&reference, "ref", "", "historical reference file")
		flags.StringVar(&eop, "eop", "", "historical UT1−UTC data")
		flags.StringVar(&rehearsal, "rehearsal-sites", "", "historical rehearsal sites")
	case "seal":
		flags.StringVar(&config, "config", "", "seal input file")
		fallthrough
	case "replay", "fingerprint":
		flags.StringVar(&dir, "ledger", "", "ORIGIN ledger directory")
	default:
		return nil, fmt.Errorf("unknown command %q", action)
	}
	if err := flags.Parse(args[1:]); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 {
		return nil, fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	switch action {
	case "hindcast":
		if reference == "" || eop == "" {
			return nil, errors.New("hindcast requires -ref and -eop")
		}
		return eclipse.Hindcast(reference, eop, rehearsal)
	case "seal":
		if dir == "" || config == "" {
			return nil, errors.New("seal requires -ledger and -config")
		}
		return eclipse.Seal(dir, config)
	case "replay", "fingerprint":
		if dir == "" {
			return nil, errors.New("missing -ledger directory")
		}
		if action == "replay" {
			return eclipse.Replay(dir)
		}
		return eclipse.Fingerprint(dir)
	}
	panic("unreachable eclipse action")
}
