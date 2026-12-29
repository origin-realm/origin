package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/cmd/origin-world/entry"
	"github.com/origin-realm/origin/cmd/origin-world/internal/sightings"
	"github.com/origin-realm/origin/cmd/origin-world/packs/winter"
)

const sightingsLiveSelection = "--world " + winter.ID + " --public-root absolute public root --source history[,direct parent,higher ancestor] [--source ...]"
const sightingsQueryFlags = " [--from physical step --to physical step] [--min-span consecutive steps] [--min-loss N --max-loss N | --barred] [--witnesses] [--cell row,column] [--json]"
const sightingsStepsUsage = "sightings --collection absolute collection directory --approved-sha256 sha256:<64 lowercase hexadecimal characters> --steps-of first history --from physical step --to physical step --json"
const sightingsUsage = "sightings (observations) " + sightingsLiveSelection + sightingsQueryFlags +
	"\nSeal: sightings " + sightingsLiveSelection + " --seal new absolute collection directory [--json]" +
	"\nQuery: sightings --collection absolute collection directory --approved-sha256 sha256:<64 lowercase hexadecimal characters>" + sightingsQueryFlags +
	"\nExtract physical steps: " + sightingsStepsUsage

const sightingsHelp = sightingsUsage +
	"\nOnly explicitly selected first histories participate in discovery; parent histories are checked only. Sealing does not ask questions; querying a collection does not read the source database. Physical steps default to 1–60, with a minimum span of 1 step. Filter by loss bounds, or use --barred to check barred points only." +
	"\n--cell row,column preserves per-step observations for the full winter, even if the raw value is outside the query window. The JSON report.findings may be empty even when observations exist." +
	"\nSee report.cell_inspection.recognized_rules: days_per_step is the number of days per step; loss_per_person is the cumulative loss threshold that usually corresponds to one fewer person; both_barred explains the exception when both points are barred and movement is trapped. Unrecognized rules do not include these details." +
	"\nSee report.cell_inspection.sources[].standing_at and steps[].fact/filter: they are the steps at which the resident stood, map facts, and filter results, respectively. When --witnesses is explicitly selected, report.findings[].witnesses are supporting records of actual presence at this point after that step (the resident may also have stayed there)." +
	"\n--steps-of accepts only the six explicit parameters above; do not combine it with discovery filters. The map at tick s is for s+1; before the first step, only position and map are available, and the last step has no map for the following step. Missing maps and unrecorded loss are not filled in."

func sightingsStepsSelected(args []string) bool {
	return slices.ContainsFunc(args, func(arg string) bool {
		name, _, _ := strings.Cut(arg, "=")
		return name == "--steps-of" || name == "-steps-of"
	})
}

func winterSightings(ctx context.Context, args []string, emit entry.Emit) error {
	if slices.Contains(args, "--help") || slices.Contains(args, "-h") {
		if sightingsStepsSelected(args) {
			return entry.Invalid("Physical-step extraction cannot be combined with a help flag; invoke sightings --help separately")
		}
		enableWorldCLIJSON(ctx, slices.Contains(args, "--json"))
		return emit(entry.Row{"v": 1, "ok": true, "type": "sightings-help", "message": sightingsHelp})
	}
	opts := sightings.WinterSightingsOptions{
		Query: winter.SightingQuery{From: 1, To: winter.Steps, MinSpan: 1},
	}
	var world, publicRoot, seal, collection, approved, stepsOf string
	seen := make(map[string]bool)
	flags := flag.NewFlagSet("sightings", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	once := func(name string, parse func(string) error) func(string) error {
		return func(value string) error {
			if seen[name] {
				return fmt.Errorf("Parameter --%s may be specified only once", name)
			}
			seen[name] = true
			return parse(value)
		}
	}
	stringFlag := func(name string, dest *string) {
		flags.Func(name, "", once(name, func(value string) error {
			*dest = value
			return nil
		}))
	}
	intFlag := func(name string, set func(int)) {
		flags.Func(name, "", once(name, func(value string) error {
			n, err := strconv.Atoi(value)
			if err != nil {
				return fmt.Errorf("--%s must be an integer", name)
			}
			set(n)
			return nil
		}))
	}
	onFlag := func(name string, dest *bool) {
		flags.BoolFunc(name, "", once(name, func(value string) error {
			if value != "true" {
				return fmt.Errorf("--%s must be explicitly enabled or omitted", name)
			}
			if dest != nil {
				*dest = true
			}
			return nil
		}))
	}
	stringFlag("world", &world)
	stringFlag("public-root", &publicRoot)
	stringFlag("seal", &seal)
	stringFlag("collection", &collection)
	stringFlag("approved-sha256", &approved)
	stringFlag("steps-of", &stepsOf)
	flags.Func("source", "", func(value string) error {
		opts.Sources = append(opts.Sources, strings.Split(value, ","))
		return nil
	})
	flags.Func("cell", "", once("cell", func(value string) error {
		cell, err := parseSightingsCell(value)
		if err != nil {
			return err
		}
		opts.Cell = &cell
		return nil
	}))
	intFlag("from", func(n int) { opts.Query.From = n })
	intFlag("to", func(n int) { opts.Query.To = n })
	intFlag("min-span", func(n int) { opts.Query.MinSpan = n })
	intFlag("min-loss", func(n int) { opts.Query.MinLoss = n })
	intFlag("max-loss", func(n int) { opts.Query.MaxLoss = &n })
	onFlag("barred", &opts.Query.Barred)
	onFlag("witnesses", &opts.Witnesses)
	onFlag("json", nil)
	if err := flags.Parse(args); err != nil {
		return entry.Invalid("Invalid observations arguments: " + err.Error() + ". Usage: " + sightingsUsage)
	}
	enableWorldCLIJSON(ctx, seen["json"] && slices.Contains(args, "--json"))
	if flags.NArg() != 0 || (seen["json"] && !slices.Contains(args, "--json")) {
		return entry.Invalid("Usage: " + sightingsUsage)
	}
	if seen["steps-of"] {
		if len(seen) != 6 || !seen["collection"] || !seen["approved-sha256"] ||
			!seen["from"] || !seen["to"] || !seen["json"] || len(opts.Sources) != 0 || slices.Contains(args, "--") ||
			collection == "" || approved == "" {
			return entry.Invalid("Physical-step extraction accepts only the six explicit parameters below: " + sightingsStepsUsage)
		}
		steps, err := sightings.ReadWinterSightingSteps(ctx, collection, approved, stepsOf, opts.Query.From, opts.Query.To)
		if err != nil {
			return err
		}
		return emit(entry.Row{"v": 1, "ok": true, "type": "sightings-steps", "world": winter.ID, "report": steps})
	}
	if opts.Query.Barred && (seen["min-loss"] || seen["max-loss"]) {
		return entry.Invalid("--barred cannot be combined with loss bounds; a barred point is not negative loss.")
	}
	if seen["seal"] {
		if world != winter.ID || publicRoot == "" || len(opts.Sources) == 0 || seal == "" ||
			seen["collection"] || seen["approved-sha256"] || seen["from"] || seen["to"] ||
			seen["min-span"] || seen["min-loss"] || seen["max-loss"] || seen["barred"] || seen["witnesses"] || seen["cell"] {
			return entry.Invalid("Sealing accepts only explicitly selected first histories, a verified parent chain, and a new collection directory; it does not accept query or collection-input parameters.")
		}
		receipt, err := sightings.SealWinterSightings(ctx, installedWorldEngine(publicRoot, entry.Residences{}), opts.Sources, seal)
		if err != nil {
			return err
		}
		return emit(entry.Row{"v": 1, "ok": true, "type": "sightings-sealed", "world": winter.ID, "receipt": receipt})
	}
	var report sightings.WinterSightingsReport
	var err error
	if seen["collection"] || seen["approved-sha256"] {
		if collection == "" || approved == "" || seen["world"] || seen["public-root"] || len(opts.Sources) != 0 {
			return entry.Invalid("Querying a collection requires its directory and an externally approved fingerprint; it does not accept a world, source database, or source-history selection.")
		}
		report, err = sightings.QueryWinterSightingsCollection(ctx, collection, approved, opts.Query, opts.Witnesses, opts.Cell)
	} else {
		if world != winter.ID || publicRoot == "" || len(opts.Sources) == 0 {
			return entry.Invalid("Usage: " + sightingsUsage)
		}
		report, err = sightings.WinterSightings(ctx, installedWorldEngine(publicRoot, entry.Residences{}), opts)
	}
	if err != nil {
		return err
	}
	return emit(entry.Row{"v": 1, "ok": true, "type": "sightings", "world": winter.ID, "report": report})
}

func plainWinterSightings(report sightings.WinterSightingsReport) string {
	var text strings.Builder
	fmt.Fprintf(&text, "Winter scan: physical steps %d–%d; %d intervals with no recorded visit (checked %d explicitly selected source histories).\n",
		report.Query.From, report.Query.To, len(report.Findings), len(report.Sources))
	if report.CellInspection != nil {
		plainSightingsCell(&text, report)
	} else {
		for _, finding := range report.Findings {
			fmt.Fprintf(&text, "Steps %d–%d (%d steps) · row %d, column %d | Never visited in the full recorded histories: %s\n",
				finding.From, finding.To, finding.Span, finding.Row, finding.Col, strings.Join(finding.UnvisitedIn, ", "))
			for begin := 0; begin < len(finding.Observations); {
				first := finding.Observations[begin]
				end := begin + 1
				for end < len(finding.Observations) && finding.Observations[end].History == first.History {
					end++
				}
				fmt.Fprintf(&text, "  %s · map ticks %d–%d (for the next physical step)",
					first.History, first.ObservedAt, finding.Observations[end-1].ObservedAt)
				if report.Query.Barred {
					fmt.Fprint(&text, ": barred throughout (-1)")
				} else {
					fmt.Fprint(&text, " · loss per step:")
					for _, sample := range finding.Observations[begin:end] {
						fmt.Fprintf(&text, " %d", sample.Loss)
					}
				}
				fmt.Fprintln(&text)
				begin = end
			}
			plainSightingWitnesses(&text, finding.Witnesses)
		}
	}
	if report.CollectionSHA256 != "" {
		fmt.Fprintf(&text, "Frozen collection · %s\n", report.CollectionSHA256)
	} else {
		fmt.Fprintf(&text, "Public root: %s\n", report.PublicRoot)
	}
	fmt.Fprintf(&text, "Rule: %s\n", report.Rule)
	for _, source := range report.Sources {
		fmt.Fprintf(&text, "Source history %s · through step %d · %s\n", source.History, source.Through, source.Digest)
	}
	if report.CollectionSHA256 != "" {
		fmt.Fprintln(&text, "Review: query the same approved collection again; to verify the map at tick s, use --from s+1 --to s+1 --min-span 1 --json.")
	} else {
		fmt.Fprintln(&text, "Review: origin-world inspect --world "+winter.ID+" --root <public root above> --history <observed history> --at <map tick> --json")
	}
	if report.WitnessesIncluded {
		fmt.Fprintln(&text, "Witnesses identify actual occupancy under the same rule, at the same point and step only; a shared ancestor does not count as independent verification.")
	}
	fmt.Fprint(&text, "This reports only what was seen at the time; it does not establish safe reachability, that unobserved points are traversable, or applicability outside the interval.")
	return text.String()
}

func plainSealedWinterSightings(receipt sightings.SealedWinterSightings) string {
	var text strings.Builder
	fmt.Fprintf(&text, "Sealed public observations from %d explicitly selected source histories: %s\nFixed file: %s\n",
		len(receipt.Sources), receipt.Directory, receipt.File)
	fmt.Fprintf(&text, "Rule: %s\nApproval fingerprint supplied separately: %s\n", receipt.Rule, receipt.SHA256)
	for _, source := range receipt.Sources {
		fmt.Fprintf(&text, "First history %s · through step %d · %s\n", source.History, source.Through, source.Digest)
		for _, parent := range source.Ancestors {
			fmt.Fprintf(&text, "  Verified ancestor %s · through step %d · %s\n", parent.History, parent.Through, parent.Digest)
		}
	}
	fmt.Fprint(&text, "The collection contains neither source database paths nor questions; obtain the approval fingerprint separately from outside this file.")
	return text.String()
}
