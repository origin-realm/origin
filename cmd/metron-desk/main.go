package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/origin-realm/origin/installation"
	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/kosmos/aions/metron"
	"github.com/origin-realm/origin/nous/oracle"
	"github.com/origin-realm/origin/nous/resident/supervision"
	"github.com/origin-realm/origin/proto/spec"
)

const (
	worldProfile    = "metron/first-measure"
	residentProfile = "metron/static"
	deviceProfile   = "offline/operator"
	receiptFormat   = "metron-desk-run/1"
)

type runReceipt struct {
	Format   string                            `json:"format"`
	Requests int                               `json:"requests"`
	Cuts     map[string]supervision.OperatorCut `json:"cuts"`
	installation.PlannedResult
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "metron-desk:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, input io.Reader, output, prompts io.Writer) error {
	flags := flag.NewFlagSet("metron-desk", flag.ContinueOnError)
	flags.SetOutput(prompts)
	directory := flags.String("dir", "", "dedicated installation directory")
	target := flags.Int("to", 0, "absolute completed-phase target (1 through 7)")
	planPath := flags.String("plan", "", "optional native single-domain installation plan")
	expectPath := flags.String("expect", "", "prior run receipt or native cut map saved outside the installation")
	inspect := flags.Bool("inspect", false, "inspect committed outcome evidence without answering")
	operatorObservations := flags.Bool("operator-observations", false, "as the trusted local operator, include verified researcher observations in --inspect")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	set := make(map[string]bool)
	flags.Visit(func(option *flag.Flag) { set[option.Name] = true })
	if flags.NArg() != 0 || *directory == "" {
		return errors.New("use --dir DIR and either --to N or --inspect (see --help)")
	}
	if (*inspect && (set["to"] || set["expect"])) || (!*inspect && set["operator-observations"]) ||
		(!*inspect && (*target < 1 || *target > metron.PhaseLimit)) {
		return fmt.Errorf("use --to 1 through %d for advance, or --inspect [--operator-observations] without --to/--expect", metron.PhaseLimit)
	}
	document, err := planDocument(*planPath, set["plan"])
	if err != nil {
		return err
	}

	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if *inspect {
		catalog, err := deskCatalog(nil)
		if err != nil {
			return err
		}
		return inspectInstallation(ctx, catalog, *directory, document, *operatorObservations, encoder)
	}

	options := installation.PlannedOptions{CompletedCut: *target}
	if set["expect"] {
		options.ExpectedCuts, err = expectedCuts(*expectPath)
		if err != nil {
			return err
		}
	}
	answers := &answerDesk{input: bufio.NewReaderSize(input, metron.ReportMaxBytes+2), prompts: prompts}
	catalog, err := deskCatalog(answers)
	if err != nil {
		return err
	}
	result, err := catalog.RunPlanned(ctx, *directory, document, options)
	if err != nil {
		return fmt.Errorf("after %d local request(s): %w; no continuation receipt issued", answers.requests, err)
	}
	cuts := make(map[string]supervision.OperatorCut, len(result.Domains))
	for _, domain := range result.Domains {
		cuts[domain.Instance] = domain.Cut
	}
	return encoder.Encode(runReceipt{Format: receiptFormat, Requests: answers.requests, Cuts: cuts, PlannedResult: result})
}

func planDocument(path string, supplied bool) ([]byte, error) {
	if !supplied {
		return json.Marshal(installation.InstallationPlan{
			Format: installation.InstallationPlanFormat,
			Domains: []installation.PlannedDomain{{
				Instance: "first-measure", RunID: metron.RunIDDefault, World: worldProfile,
				ResidentProfile: residentProfile, DeviceProfile: deviceProfile, PhaseLimit: metron.PhaseLimit,
			}},
		})
	}
	document, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read plan: %w", err)
	}
	var plan installation.InstallationPlan
	if err := json.Unmarshal(document, &plan); err != nil {
		return nil, fmt.Errorf("read plan: %w", err)
	}
	if len(plan.Domains) != 1 {
		return nil, errors.New("the desk accepts exactly one METRON domain")
	}
	// Leave offer matching, original document shape and the manifest to installation.
	return document, nil
}

func expectedCuts(path string) (map[string]supervision.OperatorCut, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read retained cuts: %w", err)
	}
	cuts, err := readRetainedCuts(raw)
	if err != nil {
		return nil, fmt.Errorf("read retained cuts: %w", err)
	}
	return cuts, nil
}

func readRetainedCuts(raw []byte) (map[string]supervision.OperatorCut, error) {
	fields, err := retainedObject(raw)
	if err != nil {
		return nil, err
	}
	for _, field := range fields {
		// "format" is also a legal instance name in a native cut map.
		if strings.EqualFold(field.name, "format") && len(field.value) > 0 && field.value[0] == '"' {
			return cutsFromReceipt(fields)
		}
	}
	return cutsFromNativeMap(fields)
}

func cutsFromReceipt(fields []retainedField) (map[string]supervision.OperatorCut, error) {
	outer, err := trustedFields(fields, "format", "cuts", "domains")
	if err != nil {
		return nil, err
	}
	var format string
	if err := json.Unmarshal(outer["format"], &format); err != nil || format != receiptFormat {
		return nil, errors.New("unrecognized retained run receipt format")
	}
	cutFields, err := retainedObject(outer["cuts"])
	if err != nil {
		return nil, err
	}
	cuts, err := cutsFromNativeMap(cutFields)
	if err != nil {
		return nil, err
	}
	var domains []json.RawMessage
	if err := json.Unmarshal(outer["domains"], &domains); err != nil || len(domains) != 1 || len(cuts) != 1 {
		return nil, errors.New("retained run receipt must name exactly one domain and matching cut")
	}
	fields, err = retainedObject(domains[0])
	if err != nil {
		return nil, err
	}
	domain, err := trustedFields(fields, "instance", "cut")
	if err != nil {
		return nil, err
	}
	var instance string
	if err := json.Unmarshal(domain["instance"], &instance); err != nil || instance == "" {
		return nil, errors.New("retained run receipt has no domain instance")
	}
	cut, err := decodeRetainedCut(domain["cut"])
	if err != nil {
		return nil, err
	}
	if expected, found := cuts[instance]; !found || cut != expected {
		return nil, errors.New("retained run receipt has conflicting domain cuts")
	}
	return cuts, nil
}

func cutsFromNativeMap(fields []retainedField) (map[string]supervision.OperatorCut, error) {
	if len(fields) == 0 {
		return nil, errors.New("retained cuts must not be empty")
	}
	cuts := make(map[string]supervision.OperatorCut, len(fields))
	for _, field := range fields {
		if _, found := cuts[field.name]; found {
			return nil, fmt.Errorf("duplicate retained cut for domain %q", field.name)
		}
		cut, err := decodeRetainedCut(field.value)
		if err != nil {
			return nil, err
		}
		cuts[field.name] = cut
	}
	return cuts, nil
}

func decodeRetainedCut(raw json.RawMessage) (supervision.OperatorCut, error) {
	var cut supervision.OperatorCut
	fields, err := retainedObject(raw)
	if err != nil {
		return cut, err
	}
	checked, err := trustedFields(fields, "operational_revision", "service_revision", "history")
	if err != nil {
		return cut, err
	}
	if history := checked["history"]; history != nil {
		fields, err := retainedObject(history)
		if err != nil {
			return cut, err
		}
		if _, err := trustedFields(fields, "count", "digest", "last_event_id"); err != nil {
			return cut, err
		}
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	err = decoder.Decode(&cut)
	return cut, err
}

type retainedField struct {
	name  string
	value json.RawMessage
}

// Keep the original keys until the receipt's authoritative fields have been
// checked. Decoding into a map or struct first can hide a conflicting value.
func retainedObject(raw []byte) ([]retainedField, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	open, err := decoder.Token()
	if err != nil || open != json.Delim('{') {
		return nil, errors.New("expected a retained cut object")
	}
	var fields []retainedField
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		fields = append(fields, retainedField{name: key.(string), value: value})
	}
	if _, err := decoder.Token(); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); err != io.EOF {
		return nil, errors.New("unexpected content after retained cut object")
	}
	return fields, nil
}

func trustedFields(fields []retainedField, names ...string) (map[string]json.RawMessage, error) {
	selected := make(map[string]json.RawMessage, len(names))
	for _, field := range fields {
		for _, name := range names {
			// encoding/json also folds struct-key case. Reject ambiguous aliases
			// before passing the native cut object back to its typed decoder.
			if !strings.EqualFold(name, field.name) {
				continue
			}
			if _, found := selected[name]; found {
				return nil, fmt.Errorf("duplicate retained field %q", name)
			}
			selected[name] = field.value
			break
		}
	}
	return selected, nil
}

func deskCatalog(answers *answerDesk) (installation.InstallationCatalog, error) {
	return installation.NewInstallationCatalog(installation.InstallationOffer{
		World: worldProfile, ResidentProfile: residentProfile, DeviceProfile: deviceProfile,
		Version: "metron-desk/1", MinimumPhases: metron.PhaseLimit, MaximumPhases: metron.PhaseLimit,
		Assemble: func() (*kernel.HostedRealm, supervision.Config, error) {
			host, err := metron.Host()
			if err != nil {
				return nil, supervision.Config{}, err
			}
			hosted, err := host.Summon(metron.CanonicalScripture())
			if err != nil {
				return nil, supervision.Config{}, err
			}
			config, err := metron.BuildConfig(hosted.Realm().Realm(), metron.RunIDDefault, metron.TrialIDDefault)
			return hosted, config, err
		},
		Provider: func(self spec.SelfID) oracle.Oracle {
			if answers == nil {
				return nil
			}
			return &deskDevice{self: self, answers: answers}
		},
	})
}
