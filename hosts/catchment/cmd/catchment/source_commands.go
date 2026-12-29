package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"

	catchment "github.com/origin-realm/origin/hosts/catchment"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/proto/spec"
)

func runSourceCommand(mode string, args []string, input io.Reader, output, diagnostic io.Writer) int {
	flags := flag.NewFlagSet(mode, flag.ContinueOnError)
	flags.SetOutput(diagnostic)
	root := flags.String("out", "", "closed local history directory")
	at := flags.String("at", "", "completed moments for cut; untouched next moment for ask")
	var id, version string
	if mode == "ask" {
		flags.StringVar(&id, "source", "", "caller-declared source ID")
		flags.StringVar(&version, "version", "", "caller-declared source version")
	}
	if err := flags.Parse(args); err != nil {
		return 2
	}
	moment, err := parseSourceMoment(*at)
	if err != nil || flags.NArg() != 0 || *root == "" {
		fmt.Fprintln(diagnostic, "catchment: supply -out DIR and -at MOMENT with no positional arguments")
		return 2
	}
	ctx := context.Background()
	if mode == "cut" {
		_, err = catchment.ContinueUntil(ctx, *root, moment, output)
	} else {
		encode := json.NewEncoder(output)
		provider := &inputOracle{id: id, reply: bufio.NewScanner(input), output: encode}
		var result catchment.RunResult
		result, err = catchment.AdvanceWithSource(ctx, *root, moment, catchment.DecisionSource{ID: id, Version: version, Oracle: provider})
		if err == nil {
			err = encode.Encode(result.Receipts[0]) // AdvanceWithSource completed exactly one moment.
		}
	}
	if err != nil {
		fmt.Fprintf(diagnostic, "catchment %s: %v\n", mode, err)
		return 1
	}
	return 0
}

func parseSourceMoment(raw string) (spec.WorldMoment, error) {
	moment, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || moment > catchment.MomentBudget {
		return 0, fmt.Errorf("catchment: -at must be in 0..%d", catchment.MomentBudget)
	}
	return spec.WorldMoment(moment), nil
}

func verifySourceCut(root, at string, output io.Writer) error {
	moment, err := parseSourceMoment(at)
	if err != nil {
		return err
	}
	result, err := catchment.VerifyCut(root, moment)
	if err != nil {
		return err
	}
	history, err := spec.CanonicalDigest(result.History)
	if err != nil {
		return err
	}
	memory, err := spec.CanonicalDigest(result.Memory)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(cutReport{
		Type: "verified_cut", Completed: moment, Deeds: len(result.History),
		HistoryDigest: history, MemoryDigest: memory, State: result.State,
		SourceBindings: result.SourceBindings, SourceAttribution: "not independently authenticated",
	})
}

type cutReport struct {
	Type              string           `json:"type"`
	Completed         spec.WorldMoment `json:"completed_moments"`
	Deeds             int              `json:"deeds"`
	HistoryDigest     spec.Hash        `json:"history_digest"`
	MemoryDigest      spec.Hash        `json:"memory_digest"`
	State             catchment.State  `json:"state"`
	SourceBindings    int              `json:"source_bindings_verified"`
	SourceAttribution string           `json:"source_attribution"`
}

// inputOracle gives the trusted local caller exactly the native provider
// request. It owns no transport and can neither build nor submit a prayer.
type inputOracle struct {
	id     string
	reply  *bufio.Scanner
	output *json.Encoder
}

func (source *inputOracle) Name() string           { return source.id }
func (*inputOracle) Awaken(context.Context) error  { return nil }
func (*inputOracle) Silence(context.Context) error { return nil }
func (*inputOracle) CommuneStream(context.Context, *oracle.Petition) (<-chan oracle.Fragment, error) {
	return nil, errors.New("the local handoff accepts one complete reply")
}

func (source *inputOracle) Commune(ctx context.Context, petition *oracle.Petition) (*oracle.Revelation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	request := struct {
		Type     string           `json:"type"`
		Petition *oracle.Petition `json:"petition"`
	}{Type: "provider_request", Petition: petition}
	if err := source.output.Encode(request); err != nil {
		return nil, err
	}
	if !source.reply.Scan() {
		return nil, errors.Join(io.ErrUnexpectedEOF, source.reply.Err())
	}
	return &oracle.Revelation{Content: source.reply.Text()}, nil
}
