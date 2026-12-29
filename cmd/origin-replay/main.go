// Command origin-replay verifies a product aion's carved evidence without
// writing Go: it raises a ledger read-only, re-executes every carved deed
// against a fresh runtime summoned from the named aion, and reports the first
// divergence.
//
// The command is a thin wrapper over pieces that already exist — the summoning
// gate, the read-only raise, the kernel's own replay executor, and chronos's
// normative comparison. It chooses the world and renders the answer; it never
// re-implements a comparison, invents a golden, or repairs the stone it reads.
// chronos.InspectJournalWithEvidence leaves an unclosed tail intact and
// identifies the physical bytes parsed through its read-only file handle.
//
// compat identifies historical journals and prepares separate working copies.
// Its storage and continuity checks never replace verify or relax admission.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
)

const usageProse = `usage: origin-replay verify -aion <directory> -ledger <file> [-run R] [-resident S] [-expect-terminal CUT | -expect-prefix CUT] [-retain-cut]
       origin-replay compat -ledger <file or directory> [-out <new directory> | -check <copy>] [-text]
       origin-replay workroom -ledger <job directory or steps.jsonl>
       origin-replay atlas-view -ledger <paired archive directory> -expect <cursor> [-run ID] [-legacy] [-at N | -after CURSOR]

compat   identify, inspect, copy or continue an old journal; run compat -h
         for examples, loss reports and exit codes. Never changes the source.

workroom verify a stopped origin.workroom/2 job without changing the source
         or running the recorded work. Classic archives need their original reader.

atlas-view show the original ATLAS decision rows and cards from a verified cut
         without serving HTTP, resuming work or writing either journal.

verify   raise the ledger read-only, re-execute every carved deed of the named
         aion against a fresh runtime, and report the answer as one JSON record
         on standard output.

-aion names a directory holding the aion's aion.json. The aion is resolved
through this binary's in-tree implementation registry; an aion this build does
not carry is refused by name. -run and -resident name the standing the evidence
was carved under and default to the aion's declared golden standing.

The ledger is never written. A tail that would need repair — an interrupted
last verse, a lawful verse without its closing newline, or a closed verse that
cannot be read — is refused with exit 1 and left exactly as it was found.
Repair is a separate act this command does not perform.

The record names the bytes parsed during inspection and their hash.
A CUT is a positive decimal deed count, @sha256:, and 64 lowercase
hexadecimal digits. To retain an author's cut, run:
  origin-replay verify -aion DIR -ledger before.jsonl -retain-cut
Save the reported retained_cut separately before handing off the journal. To
check the returned journal, copy that saved value in place of SAVED_CUT:
  origin-replay verify -aion DIR -ledger returned.jsonl -expect-prefix SAVED_CUT
This replays the whole returned journal and checks its first count deeds.
A matching prefix (including an equal-length journal) reports the current
retained_cut. Neither the cut nor a match proves byte identity, completeness,
provenance, the only possible continuation, or authority over any new deeds.
Use -expect-terminal CUT instead to require that exact history and deed count.

Exit codes: 0 the history re-executed identically; 1 the question was refused
or the report could not be delivered — the stone could not be raised, the stone
ends in a tail that would need repair, the aion is not registered, the aion's
seal does not match its content, the stone bears no deed; 2 a refused argument,
before any read; 3 the history diverged, and the report on standard output
names the first position, deed, and aspect; 4 the replay succeeded but its
deed count or canonical history hash differed from the expected terminal,
or the replay has too few deeds for the expected prefix or its content differs.
`

func main() {
	if code := run(os.Args[1:], os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

// run is the whole command: one subcommand gate, one verification, one report.
// main alone exits, so a trial can drive every path without ending a process.
func run(arguments []string, report, lament io.Writer) int {
	if len(arguments) == 0 {
		fmt.Fprint(lament, usageProse)
		return 2
	}
	mode, rest := arguments[0], arguments[1:]
	if mode == "compat" {
		return runCompat(rest, report, lament)
	}
	if mode == "workroom" {
		return runWorkroom(rest, report, lament)
	}
	if mode == "atlas-view" {
		return runAtlasView(rest, report, lament)
	}
	if mode == "-h" || mode == "--help" {
		fmt.Fprint(report, usageProse)
		return 0
	}
	if mode != "verify" {
		fmt.Fprintf(lament,
			"origin-replay: unknown subcommand %q; use verify, compat, workroom or atlas-view\n\n%s",
			mode, usageProse)
		return 2
	}

	gate := flag.NewFlagSet("origin-replay verify", flag.ContinueOnError)
	gate.SetOutput(lament)
	gate.Usage = func() { fmt.Fprint(lament, usageProse) }
	aion := gate.String("aion", "", "directory holding the aion's aion.json")
	ledger := gate.String("ledger", "", "the journal file to verify")
	runID := gate.String("run", "", "the run the evidence was carved under (default: the aion's golden run)")
	resident := gate.String("resident", "", "the resident the evidence is verified for (default: the aion's golden resident)")
	var terminalArgument string
	var terminalArguments int
	gate.Func("expect-terminal", "expected deed count and canonical history hash", func(value string) error {
		// Parse separately because flag echoes values rejected by a callback.
		terminalArgument = value
		terminalArguments++
		return nil
	})
	cutArgs := bindRetainedCutFlags(gate)
	if err := gate.Parse(rest); err != nil {
		return 2
	}
	var options verifyOptions
	switch terminalArguments {
	case 0:
	case 1:
		var err error
		options.terminal, err = parseTerminalExpectation(terminalArgument)
		if err != nil {
			fmt.Fprintf(lament, "origin-replay verify: %v\n", err)
			return 2
		}
	default:
		fmt.Fprintln(lament, "origin-replay verify: supply the expected terminal once")
		return 2
	}
	if err := cutArgs.parse(&options); err != nil {
		fmt.Fprintf(lament, "origin-replay verify: %v\n", err)
		return 2
	}
	// Validate expectations first so a split value produces a redacted error.
	if gate.NArg() != 0 {
		fmt.Fprintf(lament, "origin-replay verify: unexpected argument %q\n\n%s", gate.Arg(0), usageProse)
		return 2
	}
	if *aion == "" || *ledger == "" {
		fmt.Fprint(lament, usageProse)
		return 2
	}

	code, failure := verify(*aion, *ledger, *runID, *resident, options, report)
	if failure != nil {
		fmt.Fprintf(lament, "origin-replay verify: %v\n", failure)
	}
	return code
}
