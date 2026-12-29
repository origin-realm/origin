package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"

	"github.com/origin-realm/origin/cmd/origin-replay/internal/atlas"
	"github.com/origin-realm/origin/cmd/origin-replay/internal/atlasbridge"
	"github.com/origin-realm/origin/proto/spec"
)

var atlasRunID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

func runAtlasView(args []string, report, lament io.Writer) int {
	gate := flag.NewFlagSet("origin-replay atlas-view", flag.ContinueOnError)
	gate.SetOutput(lament)
	dir := gate.String("ledger", "", "directory holding chronos.jsonl and moments.jsonl")
	expect := gate.String("expect", "", "independently retained run@position@sha256 archive head")
	runID := gate.String("run", string(atlas.RunID), "recorded native run ID")
	legacy := gate.Bool("legacy", false, "verify a v1 ledger under its original law")
	at := gate.Uint64("at", 0, "native ledger position to display (omit for the head)")
	after := gate.String("after", "", "show changes after an exact prior cursor")
	if err := gate.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *dir == "" || *expect == "" || !atlasRunID.MatchString(*runID) || (*at != 0 && *after != "") || gate.NArg() != 0 {
		gate.Usage()
		return 2
	}
	config, err := atlasbridge.Config(*dir, spec.RunID(*runID))
	if err == nil && *legacy {
		config.Realm, err = atlas.SummonLegacy()
		if err == nil {
			config.Bindings = atlas.RuntimeBindings(config.Realm)
		}
	}
	if err == nil {
		frame, readErr := atlasbridge.ReplayView(config, *expect, *after, spec.LedgerPosition(*at))
		err = readErr
		if err == nil {
			err = json.NewEncoder(report).Encode(frame)
		}
	}
	if err != nil {
		fmt.Fprintf(lament, "origin-replay atlas-view: %v\n", err)
		return 1
	}
	return 0
}
