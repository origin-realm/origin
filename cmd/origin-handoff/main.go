package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

const usage = `Usage:
  origin-handoff pack -profile host|resident|research -out ARCHIVE.zip
  origin-handoff unpack -archive ARCHIVE.zip -out NEW_ROOT -archive-sha256 HEX -inventory-sha256 HEX
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "origin-handoff:", err)
		os.Exit(1)
	}
}

func run(args []string, output, diagnostics io.Writer) error {
	if len(args) == 0 {
		fmt.Fprint(diagnostics, usage)
		return errors.New("choose pack or unpack")
	}
	if args[0] == "-h" || args[0] == "--help" {
		_, err := fmt.Fprint(output, usage)
		return err
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	destination := flags.String("out", "", "new output path")
	switch args[0] {
	case "pack":
		profile := flags.String("profile", "", "host, resident, or research")
		if err := parseFlags(flags, args[1:]); err != nil {
			return helpOrError(err)
		}
		if *destination == "" || *profile == "" {
			return errors.New("pack requires -profile and -out")
		}
		pins, err := pack(".", *profile, *destination)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(output, "archive SHA-256 %s\ninventory SHA-256 %s\n", pins.archive, pins.inventory)
		return err
	case "unpack":
		archive := flags.String("archive", "", "handoff ZIP")
		archivePin := flags.String("archive-sha256", "", "independently retained archive SHA-256")
		inventoryPin := flags.String("inventory-sha256", "", "independently retained inventory SHA-256")
		if err := parseFlags(flags, args[1:]); err != nil {
			return helpOrError(err)
		}
		if *archive == "" || *destination == "" {
			return errors.New("unpack requires -archive and -out")
		}
		return unpack(*archive, *destination, pins{archive: *archivePin, inventory: *inventoryPin})
	default:
		fmt.Fprint(diagnostics, usage)
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	return nil
}

func helpOrError(err error) error {
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	return err
}
