package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/origin-realm/origin/cmd/origin-replay/internal/workroom"
)

func runWorkroom(args []string, report, lament io.Writer) int {
	gate := flag.NewFlagSet("origin-replay workroom", flag.ContinueOnError)
	gate.SetOutput(lament)
	gate.Usage = func() {
		fmt.Fprintln(lament, "usage: origin-replay workroom -ledger <origin.workroom/2 job directory or steps.jsonl>")
	}
	path := gate.String("ledger", "", "stopped origin.workroom/2 job to open and verify")
	if err := gate.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if *path == "" || gate.NArg() != 0 {
		gate.Usage()
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	history, err := workroom.OpenArchive(ctx, *path)
	if err == nil {
		err = json.NewEncoder(report).Encode(history)
	}
	if err != nil {
		fmt.Fprintf(lament, "origin-replay workroom: %v\n", err)
		return 1
	}
	return 0
}
