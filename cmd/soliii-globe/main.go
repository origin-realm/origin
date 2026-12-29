package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/origin-realm/origin/chronos"
	"github.com/origin-realm/origin/world/earth"
	"github.com/origin-realm/origin/world/earth/model"
	"github.com/origin-realm/origin/world/earth/readport"
)

const usage = `soliii-globe commands:
  new     -out PATH -input PATH [-joint-mask DIR] [-workers N]
  advance -out PATH -from DAY -until DAY [-workers N]
  recover -out PATH -day DAY [-workers N]
  verify  -out PATH [-workers N]
  read    -out PATH -day DAY [-workers N]
  serve   -out PATH [-port N] [-workers N]
  new-v2     -out PATH -input PATH -joint-mask DIR -coast DIR -ice-support DIR
  advance-v2 -out PATH -from DAY -until DAY
  recover-v2 -out PATH -day DAY
  verify-v2  -out PATH
  diagnose-v2 -out PATH [-sample-cells ID[,ID...] -sample-from DAY -sample-until DAY]
  new-v3-a     -out PATH -input PATH -joint-mask DIR -coast DIR -ice-support DIR -terrain DIR [-whole-m2-audit]
  advance-v3-a -out PATH -from DAY -until DAY [-sample-cells ID[,ID...]] [-read-out DIR]
  recover-v3-a -out PATH -day DAY
  verify-v3-a  -out PATH [-sample-cells ID[,ID...]]
  new-v3-b     -out PATH -input PATH -joint-mask DIR -coast DIR -ice-support DIR -terrain DIR -birth DIR
  advance-v3-b -out PATH -from DAY -until DAY [-sample-cells ID[,ID...]] [-read-out DIR]
  recover-v3-b -out PATH -day DAY
  verify-v3-b  -out PATH [-sample-cells ID[,ID...]]
  new-v3-c-held     -out PATH -input PATH -joint-mask DIR -coast DIR -ice-support DIR -terrain DIR -birth DIR -b-d0-sha256 HEX
  advance-v3-c-held -out PATH -from DAY -until DAY [-water-evidence DIR [-monthly-water-evidence]] [-film-out FILE]
  recover-v3-c-held -out PATH -day DAY
  verify-v3-c-held  -out PATH
  new-v3-c-fallout     -out PATH -input PATH -joint-mask DIR -coast DIR -ice-support DIR -terrain DIR -birth DIR -b-d0-sha256 HEX
  advance-v3-c-fallout -out PATH -from DAY -until DAY [-film-out FILE]
  recover-v3-c-fallout -out PATH -day DAY
  verify-v3-c-fallout  -out PATH
  new-v3-c-stable     -out PATH -input PATH -joint-mask DIR -coast DIR -ice-support DIR -terrain DIR -birth DIR -b-d0-sha256 HEX [-warm-ice FILE | -initial-state FILE] [-recipe stable-02|pond-v1|head-v1|snow-v1|berg-v1|numerics-v1|numerics-v2|drainage-v1|drainage-numerics-v1] [-drainage DIR -drainage-sha256 HEX]
  advance-v3-c-stable -out PATH -from DAY -until DAY -film-out FILE
  recover-v3-c-stable -out PATH -day DAY
  verify-v3-c-stable  -out PATH
  diagnose-v3-c-stable -out PATH
  advance-v3-c-stable-clock -out D0_ARCHIVE -until DAY [-capsule-out DIR [-capsule-every DAYS]] [-state-ledger FILE.ndjson.gz]
  resume-v3-c-stable-clock  -out NEW_ARCHIVE -static DIR -capsule FILE -capsule-sha256 HEX -until DAY [-capsule-out DIR [-capsule-every DAYS]] [-state-ledger FILE.ndjson.gz]
  replay-v3-c-stable-clock  -out ARCHIVE [-sea-ledger FILE.ndjson.gz]

Day 0 is the initial state. Advance starts at the last committed day and
ends at the requested committed day. Read requires an explicit day.
-warm-ice is only available at birth with -recipe berg-v1.
-initial-state loads LGM material at birth only. Omit it for the original opening.
-recipe drainage-v1 and drainage-numerics-v1 require -drainage and -drainage-sha256.`

type command struct {
	name          string
	out           string
	input         string
	jointMask     string
	coast         string
	iceSupport    string
	terrain       string
	birth         string
	bD0SHA        string
	recipe        string
	warmIce       string
	initialState  string
	drainage      string
	drainageSHA   string
	waterEvidence string
	monthlyWater  bool
	filmOut       string
	wholeM2Audit  bool
	readOut       string
	capsuleOut    string
	capsuleEvery  int
	seaLedger     string
	stateLedger   string
	capsule       string
	capsuleSHA    string
	static        string
	from          int
	until         int
	day           int
	workers       int
	sampleCells   []int
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) != 0 && args[0] == "serve" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		if err := readport.Run(ctx, args[1:], stdout, stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stderr, "soliii-globe:", err)
			return 1
		}
		return 0
	}
	c, err := parseCommand(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stdout, usage)
		return 0
	}
	if err != nil {
		fmt.Fprintln(stderr, "soliii-globe:", err)
		return 1
	}
	result, err := execute(c, stderr)
	if err == nil {
		err = json.NewEncoder(stdout).Encode(result)
	}
	if err != nil {
		fmt.Fprintln(stderr, "soliii-globe:", err)
		return 1
	}
	return 0
}

func parseCommand(args []string) (command, error) {
	var c command
	if len(args) == 0 {
		return c, errors.New("missing command; use -help")
	}
	if len(args) == 1 && (args[0] == "-h" || args[0] == "-help" || args[0] == "--help") {
		return c, flag.ErrHelp
	}
	c.name = args[0]
	switch c.name {
	case "new", "advance", "recover", "verify", "read", "new-v2", "advance-v2", "recover-v2", "verify-v2", "diagnose-v2", "new-v3-a", "advance-v3-a", "recover-v3-a", "verify-v3-a", "new-v3-b", "advance-v3-b", "recover-v3-b", "verify-v3-b", "new-v3-c-held", "advance-v3-c-held", "recover-v3-c-held", "verify-v3-c-held", "new-v3-c-fallout", "advance-v3-c-fallout", "recover-v3-c-fallout", "verify-v3-c-fallout", "new-v3-c-stable", "advance-v3-c-stable", "verify-v3-c-stable", "recover-v3-c-stable", "diagnose-v3-c-stable", "advance-v3-c-stable-clock", "resume-v3-c-stable-clock", "replay-v3-c-stable-clock":
	default:
		return c, fmt.Errorf("unknown command %q; use -help", c.name)
	}
	flags := flag.NewFlagSet(c.name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var sample string
	flags.StringVar(&c.out, "out", "", "world archive directory")
	flags.IntVar(&c.workers, "workers", 0, "worker count (0 uses the engine default)")
	switch c.name {
	case "new", "new-v2", "new-v3-a", "new-v3-b", "new-v3-c-held", "new-v3-c-fallout", "new-v3-c-stable":
		flags.StringVar(&c.input, "input", "", "local input directory")
		flags.StringVar(&c.jointMask, "joint-mask", "", "local land/ice overlap input directory")
	case "advance", "advance-v2", "advance-v3-a", "advance-v3-b", "advance-v3-c-held", "advance-v3-c-fallout", "advance-v3-c-stable":
		flags.IntVar(&c.from, "from", 0, "last committed day")
		flags.IntVar(&c.until, "until", 0, "requested committed day")
	case "advance-v3-c-stable-clock", "resume-v3-c-stable-clock":
		flags.IntVar(&c.until, "until", 0, "requested committed day")
		flags.StringVar(&c.capsuleOut, "capsule-out", "", "optional directory for Earth clock capsules after daily ACKs")
		flags.IntVar(&c.capsuleEvery, "capsule-every", 0, "seal only on multiples of this interval and on the final day")
		flags.StringVar(&c.stateLedger, "state-ledger", "", "write exact opened and acknowledged states outside the archive")
	case "replay-v3-c-stable-clock":
		flags.StringVar(&c.seaLedger, "sea-ledger", "", "write the verified wet-node source ledger outside the archive")
	case "diagnose-v2":
		flags.StringVar(&sample, "sample-cells", "", "comma-separated row-major cell IDs (zero-based)")
		flags.IntVar(&c.from, "sample-from", 0, "first sampled day (inclusive)")
		flags.IntVar(&c.until, "sample-until", 0, "last sampled day (inclusive)")
	case "recover", "recover-v2", "recover-v3-a", "recover-v3-b", "recover-v3-c-held", "recover-v3-c-fallout", "recover-v3-c-stable", "read":
		flags.IntVar(&c.day, "day", 0, "explicit world day")
	}
	if c.name == "resume-v3-c-stable-clock" {
		flags.StringVar(&c.static, "static", "", "archive-layout directory of locked static materials")
		flags.StringVar(&c.capsule, "capsule", "", "finalized Earth clock capsule")
		flags.StringVar(&c.capsuleSHA, "capsule-sha256", "", "independently retained SHA-256 of the finalized capsule")
	}
	if c.name == "advance-v3-a" || c.name == "advance-v3-b" {
		flags.StringVar(&c.readOut, "read-out", "", "separate directory for durable read frames on native ACKs")
	}
	if c.name == "advance-v3-a" || c.name == "verify-v3-a" || c.name == "advance-v3-b" || c.name == "verify-v3-b" {
		flags.StringVar(&sample, "sample-cells", "", "zero-based cells at the acknowledged head")
	}
	if c.name == "new-v2" || c.name == "new-v3-a" || c.name == "new-v3-b" || c.name == "new-v3-c-held" || c.name == "new-v3-c-fallout" || c.name == "new-v3-c-stable" {
		flags.StringVar(&c.coast, "coast", "", "verified coastal topology directory")
		flags.StringVar(&c.iceSupport, "ice-support", "", "verified ice support and wet outlet directory")
	}
	if c.name == "new-v3-a" || c.name == "new-v3-b" || c.name == "new-v3-c-held" || c.name == "new-v3-c-fallout" || c.name == "new-v3-c-stable" {
		flags.StringVar(&c.terrain, "terrain", "", "verified 10-minute terrain routing material")
	}
	if c.name == "new-v3-a" {
		flags.BoolVar(&c.wholeM2Audit, "whole-m2-audit", false, "birth an identity auditing actual whole square metres of ice contact")
	}
	if c.name == "new-v3-b" || c.name == "new-v3-c-held" || c.name == "new-v3-c-fallout" || c.name == "new-v3-c-stable" {
		flags.StringVar(&c.birth, "birth", "", "immutable INM January surface pressure and column water")
	}
	if c.name == "new-v3-c-held" || c.name == "new-v3-c-fallout" || c.name == "new-v3-c-stable" {
		flags.StringVar(&c.bD0SHA, "b-d0-sha256", "", "independently selected B physical birth state SHA-256")
	}
	if c.name == "new-v3-c-stable" {
		c.recipe = "stable-02"
		recipeSeen := false
		flags.Func("recipe", "immutable physical recipe; set once at birth", func(recipe string) error {
			if recipeSeen {
				return errors.New("-recipe may be specified only once")
			}
			recipeSeen, c.recipe = true, recipe
			return nil
		})
		flags.StringVar(&c.warmIce, "warm-ice", "", "alternate berg-v1 D0 only: January air with the pinned stable-02 D365 certified-open ice file")
		flags.StringVar(&c.initialState, "initial-state", "", "optional LGM D0 material file; copied into the new native archive")
		flags.StringVar(&c.drainage, "drainage", "", "static drainage pack for an explicit drainage recipe, copied at birth")
		flags.StringVar(&c.drainageSHA, "drainage-sha256", "", "independently pinned SHA-256 of the static drainage manifest")
	}
	if c.name == "advance-v3-c-held" {
		flags.StringVar(&c.waterEvidence, "water-evidence", "", "separate directory for optional per-ACK water evidence")
		flags.BoolVar(&c.monthlyWater, "monthly-water-evidence", false, "write global daily audited sums and full cell evidence only at month ends")
	}
	if c.name == "advance-v3-c-held" || c.name == "advance-v3-c-fallout" || c.name == "advance-v3-c-stable" {
		flags.StringVar(&c.filmOut, "film-out", "", "append native ACK frames to one file outside the archive")
	}
	if err := flags.Parse(args[1:]); err != nil {
		return c, err
	}
	if flags.NArg() != 0 {
		return c, fmt.Errorf("unexpected positional arguments: %s", strings.Join(flags.Args(), " "))
	}
	seen := make(map[string]bool)
	flags.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if seen["recipe"] && strings.TrimSpace(c.recipe) == "" {
		return c, errors.New("-recipe must name a stable recipe; omit it only to request the original stable-02")
	}
	if !seen["out"] || strings.TrimSpace(c.out) == "" {
		return c, errors.New("-out is required")
	}
	if seen["read-out"] && strings.TrimSpace(c.readOut) == "" {
		return c, errors.New("-read-out must name a directory when supplied")
	}
	if seen["water-evidence"] && strings.TrimSpace(c.waterEvidence) == "" {
		return c, errors.New("-water-evidence must name a directory when supplied")
	}
	if c.monthlyWater && c.waterEvidence == "" {
		return c, errors.New("-monthly-water-evidence requires -water-evidence")
	}
	if seen["film-out"] && strings.TrimSpace(c.filmOut) == "" {
		return c, errors.New("-film-out must name a file when supplied")
	}
	if c.name == "advance-v3-c-stable" && !seen["film-out"] {
		return c, errors.New("advance-v3-c-stable requires -film-out")
	}
	if seen["warm-ice"] {
		if strings.TrimSpace(c.warmIce) == "" {
			return c, errors.New("-warm-ice must name the D365 opening ice file, or omit it for the original cold start")
		}
		if c.recipe != "berg-v1" {
			return c, errors.New("-warm-ice requires -recipe berg-v1")
		}
	}
	if seen["initial-state"] && (strings.TrimSpace(c.initialState) == "" || seen["warm-ice"]) {
		return c, errors.New("-initial-state requires a file and cannot be combined with -warm-ice")
	}
	if c.recipe == "drainage-v1" || c.recipe == earth.V3StableDrainageNumericsRecipe {
		digest, err := hex.DecodeString(c.drainageSHA)
		if strings.TrimSpace(c.drainage) == "" || err != nil || len(digest) != 32 || strings.ToLower(c.drainageSHA) != c.drainageSHA {
			return c, fmt.Errorf("-recipe %s requires -drainage DIR and -drainage-sha256 with 64 lowercase hexadecimal digits", c.recipe)
		}
	} else if seen["drainage"] || seen["drainage-sha256"] {
		return c, fmt.Errorf("-drainage and -drainage-sha256 require explicit -recipe drainage-v1 or %s", earth.V3StableDrainageNumericsRecipe)
	}
	if c.workers < 0 {
		return c, errors.New("-workers must be nonnegative")
	}
	if c.name == "advance-v3-c-stable-clock" || c.name == "resume-v3-c-stable-clock" {
		if c.until < 1 {
			return c, errors.New("-until must be a positive committed day")
		}
		if seen["capsule-out"] && strings.TrimSpace(c.capsuleOut) == "" {
			return c, errors.New("-capsule-out must name a directory when supplied")
		}
		if seen["capsule-every"] && (c.capsuleEvery < 1 || c.capsuleOut == "") {
			return c, errors.New("-capsule-every requires a positive interval and -capsule-out")
		}
	}
	if c.name == "resume-v3-c-stable-clock" && (strings.TrimSpace(c.static) == "" || strings.TrimSpace(c.capsule) == "" || strings.TrimSpace(c.capsuleSHA) == "") {
		return c, errors.New("resume-v3-c-stable-clock requires -static, -capsule and -capsule-sha256")
	}
	if seen["sea-ledger"] && strings.TrimSpace(c.seaLedger) == "" {
		return c, errors.New("-sea-ledger must name a file outside the archive")
	}
	if seen["state-ledger"] && strings.TrimSpace(c.stateLedger) == "" {
		return c, errors.New("-state-ledger must name a file outside the archive")
	}
	switch c.name {
	case "new", "new-v2", "new-v3-a", "new-v3-b", "new-v3-c-held", "new-v3-c-fallout", "new-v3-c-stable":
		if !seen["input"] || strings.TrimSpace(c.input) == "" {
			return c, errors.New("-input is required")
		}
		if seen["joint-mask"] && strings.TrimSpace(c.jointMask) == "" {
			return c, errors.New("-joint-mask must name a directory when supplied")
		}
	case "advance", "advance-v2", "advance-v3-a", "advance-v3-b", "advance-v3-c-held", "advance-v3-c-fallout", "advance-v3-c-stable":
		if !seen["from"] || !seen["until"] {
			return c, errors.New("-from and -until are required")
		}
		if c.from < 0 || c.until <= c.from {
			return c, errors.New("advance requires 0 <= -from < -until")
		}
	case "recover", "recover-v2", "recover-v3-a", "recover-v3-b", "recover-v3-c-held", "recover-v3-c-fallout", "recover-v3-c-stable", "read":
		if !seen["day"] {
			return c, errors.New("-day is required")
		}
		if c.day < 0 || (c.name != "read" && c.day == 0) {
			return c, errors.New("read requires -day >= 0; recover requires -day >= 1")
		}
	}
	if c.name == "diagnose-v2" && (seen["sample-cells"] || seen["sample-from"] || seen["sample-until"]) {
		if !seen["sample-cells"] || !seen["sample-from"] || !seen["sample-until"] || c.from < 1 || c.until < c.from {
			return c, errors.New("diagnostic samples require -sample-cells and a positive -sample-from/-sample-until interval")
		}
	}
	if seen["sample-cells"] {
		for _, field := range strings.Split(sample, ",") {
			cell, err := strconv.Atoi(field)
			if err != nil || cell < 0 {
				return c, fmt.Errorf("invalid nonnegative sample cell %q", field)
			}
			c.sampleCells = append(c.sampleCells, cell)
		}
	}
	if c.name == "new-v2" || c.name == "new-v3-a" || c.name == "new-v3-b" || c.name == "new-v3-c-held" || c.name == "new-v3-c-fallout" || c.name == "new-v3-c-stable" {
		if strings.TrimSpace(c.jointMask) == "" || strings.TrimSpace(c.coast) == "" || strings.TrimSpace(c.iceSupport) == "" {
			return c, fmt.Errorf("%s requires -joint-mask, -coast and -ice-support", c.name)
		}
	}
	if (c.name == "new-v3-a" || c.name == "new-v3-b" || c.name == "new-v3-c-held" || c.name == "new-v3-c-fallout" || c.name == "new-v3-c-stable") && strings.TrimSpace(c.terrain) == "" {
		return c, fmt.Errorf("%s requires -terrain", c.name)
	}
	if (c.name == "new-v3-b" || c.name == "new-v3-c-held" || c.name == "new-v3-c-fallout" || c.name == "new-v3-c-stable") && strings.TrimSpace(c.birth) == "" {
		return c, fmt.Errorf("%s requires -birth", c.name)
	}
	if (c.name == "new-v3-c-held" || c.name == "new-v3-c-fallout" || c.name == "new-v3-c-stable") && strings.TrimSpace(c.bD0SHA) == "" {
		return c, fmt.Errorf("%s requires -b-d0-sha256", c.name)
	}
	return c, nil
}

func execute(c command, stderr io.Writer) (any, error) {
	r := earth.Runner{Out: c.out, Workers: c.workers, JointMask: c.jointMask}
	switch c.name {
	case "new":
		return r.New(c.input)
	case "advance":
		return r.Advance(c.from, c.until)
	case "recover":
		return r.Recover(c.day)
	case "verify":
		return r.Verify()
	case "read":
		return r.Read(c.day)
	case "new-v2":
		return r.NewV2(c.input, c.coast, c.iceSupport)
	case "advance-v2":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		return r.AdvanceV2(ctx, c.from, c.until)
	case "recover-v2":
		return r.RecoverV2(c.day)
	case "verify-v2":
		return r.VerifyV2()
	case "diagnose-v2":
		return r.DiagnoseV2(earth.V2DiagnosticSelection{Cells: c.sampleCells, From: c.from, Until: c.until})
	case "new-v3-a", "new-v3-b", "new-v3-c-held", "new-v3-c-fallout", "new-v3-c-stable":
		source := earth.V3MaterialDirs{Climate: c.input, Joint: c.jointMask, Coast: c.coast, IceSupport: c.iceSupport, Terrain: c.terrain}
		if c.name == "new-v3-c-stable" {
			if c.initialState != "" {
				return r.NewV3StableLGM(source, c.birth, c.bD0SHA, c.recipe, c.drainage, c.drainageSHA, c.initialState)
			}
			switch c.recipe {
			case earth.V3StableDrainageNumericsRecipe:
				return r.NewV3StableDrainageWithNumerics(source, c.birth, c.bD0SHA, c.drainage, c.drainageSHA)
			case "drainage-v1":
				return r.NewV3StableDrainage(source, c.birth, c.bD0SHA, c.drainage, c.drainageSHA)
			default:
				return r.NewV3StableOpening(source, c.birth, c.bD0SHA, c.recipe, c.warmIce)
			}
		}
		if c.name == "new-v3-c-fallout" {
			return r.NewV3Fallout(source, c.birth, c.bD0SHA)
		}
		if c.name == "new-v3-c-held" {
			return r.NewV3C(source, c.birth, c.bD0SHA)
		}
		if c.name == "new-v3-b" {
			return r.NewV3B(source, c.birth)
		}
		if c.wholeM2Audit {
			return r.NewV3AWithWholeM2(source)
		}
		return r.NewV3A(source)
	case "advance-v3-c-held", "advance-v3-c-fallout", "advance-v3-c-stable":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		if c.name == "advance-v3-c-held" && c.waterEvidence == "" && c.filmOut == "" {
			return r.AdvanceV3C(ctx, c.from, c.until)
		}
		publish := func(e earth.V3CWaterPublication) {
			label := "water evidence"
			if e.Summary {
				label = "water summary"
			}
			if e.Film {
				label = "day film"
			}
			if e.Err != nil {
				fmt.Fprintf(stderr, "[%s] D%d committed; export failed: %v\n", label, e.Day, e.Err)
				return
			}
			if e.Film {
				fmt.Fprintf(stderr, "[%s] ACK D%d file=%s\n", label, e.Day, e.Path)
			} else {
				fmt.Fprintf(stderr, "[%s] ACK D%d file=%s sha256=%s\n", label, e.Day, e.Path, e.SHA)
			}
		}
		if c.name == "advance-v3-c-fallout" || c.name == "advance-v3-c-stable" {
			advance := r.AdvanceV3Fallout
			if c.name == "advance-v3-c-stable" {
				advance = r.AdvanceV3Stable
			}
			return advance(ctx, c.from, c.until, c.filmOut, publish, func(day earth.V3FalloutLimitsDay, err error) {
				if err != nil {
					fmt.Fprintf(stderr, "[cloud limits] D%d position=%d committed; export failed: %v\n", day.Day, day.Anchor.Position, err)
					return
				}
				body, err := json.Marshal(day)
				if err != nil {
					fmt.Fprintf(stderr, "[cloud limits] D%d position=%d committed; encode failed: %v\n", day.Day, day.Anchor.Position, err)
					return
				}
				fmt.Fprintf(stderr, "[cloud limits] %s\n", body)
			})
		}
		if c.filmOut != "" {
			return r.AdvanceV3CWithFilm(ctx, c.from, c.until, c.waterEvidence, c.filmOut, publish)
		}
		if c.monthlyWater {
			return r.AdvanceV3CWithMonthlyWaterEvidence(ctx, c.from, c.until, c.waterEvidence, publish)
		}
		return r.AdvanceV3CWithWaterEvidence(ctx, c.from, c.until, c.waterEvidence, publish)
	case "advance-v3-a", "advance-v3-b":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		if c.readOut != "" {
			revision, err := earthReadRevision()
			if err != nil {
				return nil, err
			}
			options := earth.V3APublicationOptions{Directory: c.readOut, Revision: revision,
				Published: func(day earth.V3AReadPublication) {
					if day.Err != nil {
						fmt.Fprintf(stderr, "[read publication] ACK D%d: %v\n", day.Day, day.Err)
						return
					}
					fmt.Fprintf(stderr, "[read publication] ACK D%d index=%s sha256=%s\n", day.Day, day.IndexPath, day.IndexSHA256)
				},
				Committed: func(receipt model.DayReceipt, anchor chronos.PrefixAnchor) {
					if receipt.Day%16 == 0 || receipt.Day == c.until {
						fmt.Fprintf(stderr, "[native ACK] D%d position=%d state=%s\n", receipt.Day, anchor.Position, receipt.StateSHA256)
					}
				},
			}
			if c.name == "advance-v3-b" {
				return r.AdvanceV3BObserved(ctx, c.from, c.until, c.sampleCells, options)
			}
			return r.AdvanceV3APublished(ctx, c.from, c.until, c.sampleCells, options)
		}
		if c.name == "advance-v3-b" {
			if len(c.sampleCells) != 0 {
				return r.AdvanceV3BObserved(ctx, c.from, c.until, c.sampleCells, earth.V3APublicationOptions{})
			}
			return r.AdvanceV3B(ctx, c.from, c.until)
		}
		if len(c.sampleCells) != 0 {
			return r.AdvanceV3AWithSamples(ctx, c.from, c.until, c.sampleCells)
		}
		return r.AdvanceV3A(ctx, c.from, c.until)
	case "recover-v3-a":
		return r.RecoverV3A(c.day)
	case "recover-v3-b":
		return r.RecoverV3B(c.day)
	case "recover-v3-c-held":
		return r.RecoverV3C(c.day)
	case "recover-v3-c-fallout":
		return r.RecoverV3Fallout(c.day)
	case "verify-v3-a":
		if len(c.sampleCells) != 0 {
			return r.VerifyV3AWithSamples(c.sampleCells)
		}
		return r.VerifyV3A()
	case "verify-v3-b":
		if len(c.sampleCells) != 0 {
			return r.VerifyV3BWithSamples(c.sampleCells)
		}
		return r.VerifyV3B()
	case "verify-v3-c-held":
		return r.VerifyV3C()
	case "verify-v3-c-fallout":
		return r.VerifyV3Fallout()
	case "verify-v3-c-stable":
		return r.VerifyV3Stable()
	case "recover-v3-c-stable":
		return r.RecoverV3Stable(c.day)
	case "diagnose-v3-c-stable":
		return r.DiagnoseV3Stable()
	case "advance-v3-c-stable-clock", "resume-v3-c-stable-clock", "replay-v3-c-stable-clock":
		return executeV3Clock(r, c, stderr)
	default:
		return nil, errors.New("unrecognized parsed command")
	}
}

func earthReadRevision() (string, error) {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "", errors.New("-read-out requires a revision-bound Go executable")
	}
	var revision string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "vcs.revision":
			revision = setting.Value
		case "vcs.modified":
			if setting.Value == "true" {
				return "", errors.New("-read-out requires a clean source build so the index can identify its implementation")
			}
		}
	}
	if len(revision) != 40 {
		return "", errors.New("-read-out requires a revision-bound Go executable")
	}
	return revision, nil
}
