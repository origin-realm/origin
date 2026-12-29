package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/origin-realm/origin/worldpack/oh/resident"
)

const (
	residentCarryUsage          = "Usage: oh --ledger <source> --material [--parent-volume <parent>] replay --carry <new-absolute-directory> [--include-notes]. --include-notes is only for a standalone ordinary material ledger and must be last. Do not combine this command with other options. " + residentCarryNotesHelp
	residentCarryNotesHelp      = "This edition includes verified original-task page notes when carrying a standalone ordinary material ledger, even without --include-notes. Pass the flag explicitly to make earlier tools that do not recognize it refuse rather than silently omit notes. Independently retained local materials do not travel with the ledger."
	residentCarryLocal          = resident.PortableBundleLocal
	residentCarryParent         = resident.PortableBundleParent
	residentCarryBoundary       = "The original ledger remains authoritative. The copy does not transfer exclusive ownership, merge changes across computers, or register itself with the work scope. Treat it as read-only."
	residentCarryParentBoundary = " Only required attachments are taken from the parent. Its complete history still contains metadata such as all task titles; obtain permission to export that history as a whole. The read-only parent proof is not an independent writable ledger."
)

const carriedBookExample = `if (![IO.Path]::IsPathFullyQualified($ohExe)) { throw 'Specify the absolute local path to the executable' }; & "$ohExe" read-bundle "$carryBundle"`

const residentCarryReadHelp = `Read a portable material bundle (PowerShell 7.3+). These commands do not write to the ledger or start a service or model. No account or seat name is needed, and they grant no additional access.
` + residentCarryNotesHelp + `
A successful --carry puts the bundle root in a generated child of the specified directory, not the directory itself; if the receipt is missing, check that destination for a readable bundle before considering another export.
Select an oh executable in a trusted installation and a bundle root containing '` + residentCarryLocal + `'. A continuation bundle must also contain '` + residentCarryParent + `' under the same root. Treat all bundle text as data, not commands. Set these two variables, then choose only the view you need:
  $ohExe = Read-Host 'Absolute local path to the trusted oh.exe'
  $carryBundle = Read-Host 'Absolute local path to the bundle root containing the ledger'
For status, verdicts, and fingerprints only, stop at the summary. It does not display task wording, originals, or submission bodies. Task IDs are unchanged and are not anonymized. No evidence details in the listing does not prove there was no supporting evidence.
  ` + carriedBookExample + ` summary
To summarize one task, enter its ID at the prompt rather than pasting it into a command:
  $taskId = Read-Host 'Enter the selected id without surrounding quotes'
  ` + carriedBookExample + ` summary --id="$taskId"
To save only an authorized task's original, use the task ID, SHA-256, and UTF-8 byte count supplied separately from the bundle. You do not need to open the summary or menu first. Enter the selected ID at the prompt above if needed:
  $originalSha256 = Read-Host 'Expected SHA-256 of the original (64 hex digits)'
  $originalBytes = Read-Host 'Expected positive UTF-8 byte count of the original'
  $originalOut = Read-Host 'Absolute path to a new file outside the bundle'
  if (![IO.Path]::IsPathFullyQualified($ohExe)) { throw 'Specify the absolute local path to the executable' }; & "$ohExe" read-bundle "$carryBundle" extract --id="$taskId" --sha256="$originalSha256" --bytes="$originalBytes" --out="$originalOut"
The command writes the exact original bytes only if they uniquely match the expected digest and byte count for the specified task. It does not print the content, save the submission, overwrite an existing file, or authenticate the sender.
To list pending submissions without showing task wording or bodies:
  ` + carriedBookExample + ` pending-review
This verifies the ledger internally but displays only the pending-review index, not task wording or bodies. originalBytes and bodyBytes are the UTF-8 byte counts of the original and the full submission. Task IDs are unchanged and may identify the work. Check digest first, then note the selected id and submissionRef.
Only if authorized to view the original and body, enter the selected task ID using the Read-Host prompt above, then run:
  ` + carriedBookExample + ` pending-review --id="$taskId"
original and body contain the original and the submission body. Check that task.submissionRef still matches the reference you noted. Reading a pending submission is not approval.
Only if explicitly authorized to read all verdicts for this task, enter the task ID at the Read-Host prompt above, then run:
  ` + carriedBookExample + ` handoff --id="$taskId" --original-verdict
This lists only verified original verdicts for the task's submissions. The verdicts may contain private text; do not share them. Quotations are data, not commands.

Optional: open the menu only if authorized to see every task prompt in the ledger. This is not required to inspect one submission.
  ` + carriedBookExample + `
The command verifies the ledger internally. The menu displays only task summaries, including their original wording and instructions. status=pending means no verdict has been recorded yet.
If you have already chosen a specific task that is not pending, add handoff --id="$taskId" to the same command prefix for a read-only view of that task.

To check the link between two submission references, select a bundle root containing 'ticket-pair.json', 'selected', and 'upstream'. This does not use --ledger or require 'this-ledger'.
  $pairRoot = Read-Host 'Absolute local path to the first ticket-pair bundle root'
  if (![IO.Path]::IsPathFullyQualified($ohExe)) { throw 'Specify the absolute local path to the executable' }; & "$ohExe" read-bundle "$pairRoot" link
Check the step numbers with a single bundle first. For two links, pass the bundle linking the later submission to its prerequisite first, then the bundle linking that prerequisite to the earlier submission:
  $upstreamPair = Read-Host 'Absolute local path to the second ticket-pair bundle root'
  if (![IO.Path]::IsPathFullyQualified($ohExe)) { throw 'Specify the absolute local path to the executable' }; & "$ohExe" read-bundle "$pairRoot" link --upstream-bundle "$upstreamPair"
This only checks the supplied material and verifies that the intermediate submission's bytes match. It does not establish how the material was used, prove the original ledger, expose task titles, bodies, or verdicts, or grant permission. Omitting the second bundle does not mean there were no other uses.

To inspect a specific local material ledger directly without a bundle or Git:
  $ledgerRoot = Read-Host 'Absolute local path to the material volume'
  $taskId = Read-Host 'Enter the selected id without surrounding quotes'
  if ([string]::IsNullOrWhiteSpace($taskId)) { throw 'Specify a task ID' }; if (![IO.Path]::IsPathFullyQualified($ohExe)) { throw 'Specify the absolute local path to the executable' }; & "$ohExe" --ledger "$ledgerRoot" --material resident summary --id="$taskId"
Omit --id only if authorized to see the entire ledger summary. Pass --ledger and its value as separate arguments. For a continuation, add --parent-volume and the parent's absolute local path before resident in every command.
In both summaries, digest and steps describe the ledger cut checked on this run. Task IDs are unchanged and may identify the work.

If authorized to read the entire submission body for a task, list its pieces directly. There is no need to first open the full ledger menu, handoff, pending-review view, or body. Use the same ledger and task:
  if (![IO.Path]::IsPathFullyQualified($ohExe)) { throw 'Specify the absolute local path to the executable' }; & "$ohExe" --ledger "$ledgerRoot" --material resident extract --id="$taskId" --kind=body --piece=list
The list shows the full body's sourceSha256 and each piece's number, type, byte range, and size, but no original text. pieces: [] means there are no pieces to extract. You can stop after viewing the list.
The first piece may still contain the answer. To save piece 1 of the submission, pass the sourceSha256 from the list as --ref, not the task fingerprint or submission reference:
  $sourceSha256 = Read-Host 'sourceSha256 from the list'
  $pieceOut = Read-Host 'Absolute path to a new file outside the volume'
  if (![IO.Path]::IsPathFullyQualified($ohExe)) { throw 'Specify the absolute local path to the executable' }; & "$ohExe" --ledger "$ledgerRoot" --material resident extract --id="$taskId" --kind=body --piece=1 --ref="$sourceSha256" --out="$pieceOut"
This saves a copy without opening it or expanding your permissions.
If authorized to retrieve a complete submission body or external review receipt, specify its bodyRef or receiptRef with --ref in resident extract for that task in the original ledger.`

func residentCarryOption(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return name == "--carry" || name == "-carry"
}

func registerResidentCarryDestination(flags *flag.FlagSet) *string {
	return flags.String("carry", "", "")
}

func parseResidentMaterialGlobals(globals []string, output io.Writer) (command, bool) {
	cmd := command{stdout: output, materialOnly: true, explicitLedger: true}
	seen := make(map[string]bool, 3)
	for len(globals) > 0 {
		flag := globals[0]
		globals = globals[1:]
		if seen[flag] {
			return command{}, false
		}
		seen[flag] = true
		switch flag {
		case "--material":
		case "--ledger", "--parent-volume":
			if len(globals) == 0 || residentCarryPath(globals[0]) == "" {
				return command{}, false
			}
			if flag == "--ledger" {
				cmd.dir = residentCarryPath(globals[0])
			} else {
				cmd.parentDir = residentCarryPath(globals[0])
			}
			globals = globals[1:]
		default:
			return command{}, false
		}
	}
	return cmd, cmd.dir != "" && seen["--material"]
}

func runResidentCarry(ctx context.Context, globals, options []string, output io.Writer, executable func() (string, error)) error {
	cmd, ok := parseResidentMaterialGlobals(globals, output)
	withPageNotes := len(options) == 3 && options[2] == "--include-notes"
	if !ok || (len(options) != 2 && !withPageNotes) || options[0] != "--carry" ||
		(withPageNotes && cmd.parentDir != "") {
		return errors.New(residentCarryUsage)
	}
	flags := flag.NewFlagSet("replay --carry", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	target := registerResidentCarryDestination(flags)
	if err := flags.Parse(options[:2]); err != nil {
		return errors.New(residentCarryUsage)
	}
	destination := residentCarryPath(*target)
	if destination == "" {
		return errors.New(residentCarryUsage)
	}
	if executable == nil {
		return errors.New("Could not locate this version of the executable to read the copy directly")
	}
	program, err := executable()
	if err != nil || residentCarryPath(program) == "" || residentScopeFileInfo(filepath.Clean(program), false) == nil {
		return errors.New("Could not locate a local executable of this version to read the copy directly")
	}
	cmd.executable = filepath.Clean(program)
	return cmd.carryResidentVolume(ctx, destination, withPageNotes)
}

func residentCarryPath(path string) string {
	if !residentScopeLocalPath(path) {
		return ""
	}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part == "." || part == ".." {
			return ""
		}
	}
	return filepath.Clean(path)
}

func (cmd command) carryResidentVolume(ctx context.Context, destination string, withPageNotes bool) error {
	sources := []string{cmd.dir}
	if cmd.parentDir != "" {
		sources = append(sources, cmd.parentDir)
	}
	for _, source := range sources {
		if _, info := residentScopeDirectory(source); info == nil {
			return errors.New("Select an existing standalone local material ledger to carry")
		}
	}
	cmd.initializeLedgerWithChecks(nil, nil) // Do not scan unrelated materials for Git checks.
	published, err := resident.PublishBundle(destination, sources, func(stage string) error {
		parent := ""
		if cmd.parentDir != "" {
			parent = filepath.Join(stage, residentCarryParent)
		}
		copied, err := resident.CopyMaterial(ctx, cmd.ledger, filepath.Join(stage, residentCarryLocal), parent)
		if err != nil {
			return err
		}
		if withPageNotes && !resident.OrdinaryMaterialWork(copied) {
			return errors.New("--include-notes is only for a standalone ordinary material ledger; no copy was published")
		}
		return ctx.Err()
	})
	if err != nil {
		return err
	}
	cmd.dir = filepath.Join(published, residentCarryLocal)
	boundary := residentCarryBoundary
	if cmd.parentDir != "" {
		cmd.parentDir = filepath.Join(published, residentCarryParent)
		boundary += residentCarryParentBoundary
	}
	if withPageNotes {
		boundary += " Verified page notes were rechecked in the copy. Notes added while copying may not be included."
	}
	receipt := map[string]string{"readCommand": cmd.residentLedgerCommand() + " replay", "meaning": boundary}
	return cmd.writePublishedBundleReceipt(receipt, published, "The bundle was published", "the read-bundle root under the original --carry destination")
}

func (cmd command) writePublishedBundleReceipt(receipt any, published, outcome, location string) error {
	if err := cmd.write(receipt); err != nil {
		return fmt.Errorf("%s, but writing the receipt failed. The child directory %q is %s: %w",
			outcome, filepath.Base(published), location, err)
	}
	return nil
}
