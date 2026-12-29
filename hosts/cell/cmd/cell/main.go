package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	sensory "github.com/origin-realm/origin/hosts/cell"
	"github.com/origin-realm/origin/proto/spec"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(arguments []string) int {
	if len(arguments) == 0 {
		usage()
		return 2
	}
	mode := arguments[0]
	flags := flag.NewFlagSet(mode, flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	output := flags.String("out", "", "new or existing output directory")
	var body, scenario, policy, sensor, pause *string
	var motor, adaptation *bool
	var trace *bool
	var seed *uint64
	switch mode {
	case "new":
		body = flags.String("body", "", "authored body: omitted (original)|resource-dependent-v1|dimensioned-exchange-v1|producer-coupled-v1")
		scenario = flags.String("scenario", "", "authored habitat: aligned|mirrored|constant|decoupled|shifting|uptake-required|dimensioned-source-v1|producer-source-v1")
		policy = flags.String("policy", "", "controller: baseline|adaptive|blind")
		sensor = flags.String("sensor", string(sensory.SensorIntact), "receptor projection: intact|absent|shuffled")
		motor = flags.Bool("motor", true, "enable translation and reorientation")
		adaptation = flags.Bool("adaptation", true, "enable the adaptive controller's memory")
		seed = flags.Uint64("seed", sensory.DefaultEntropySeed, "declared counter-based entropy seed")
	case "run", "resume":
		pause = flags.String("pause", "", "save this moment's proposal and exit before submission")
	case "verify":
	case "suite":
		trace = flags.Bool("trace", false, "print every moment of every trial instead of the table")
	default:
		usage()
		return 2
	}
	if err := flags.Parse(arguments[1:]); err != nil {
		return 2
	}
	if rest := flags.Args(); len(rest) != 0 {
		fmt.Fprintf(os.Stderr, "cell %s: unexpected arguments: %s\n", mode, strings.Join(rest, " "))
		return 2
	}

	var err error
	switch mode {
	case "new":
		if *scenario == "" || *policy == "" {
			fmt.Fprintln(os.Stderr, "cell new: -scenario and -policy are required")
			return 2
		}
		config, configErr := sensory.NewConfigWithBody(sensory.BodyKind(*body), sensory.Scenario(*scenario), sensory.Policy(*policy),
			sensory.SensorMode(*sensor), *motor, *adaptation, *seed)
		if configErr != nil {
			fmt.Fprintf(os.Stderr, "cell new: %v\n", configErr)
			return 2
		}
		if err = sensory.CreateOutput(*output, config); err == nil {
			_, err = fmt.Printf("created %s scenario=%s policy=%s sensor=%s motor=%t adaptation=%t seal=%s\n",
				*output, config.Scenario, config.Policy, config.Sensor, config.Motor, config.Adaptation, config.Seal)
		}
	case "run", "resume":
		var pauseAt *spec.WorldMoment
		if *pause != "" {
			number, parseErr := strconv.ParseUint(*pause, 10, 64)
			if parseErr != nil || number >= sensory.MomentBudget {
				fmt.Fprintf(os.Stderr, "cell: pause must be within 0..%d\n", sensory.MomentBudget-1)
				return 2
			}
			value := spec.WorldMoment(number)
			pauseAt = &value
		}
		result, continueErr := sensory.Continue(context.Background(), *output, mode == "resume", pauseAt, os.Stdout)
		err = continueErr
		if err == nil && pauseAt == nil {
			_, err = fmt.Printf("complete deeds=%d state=%+v provider_calls=%d restored_without_provider=%t\n",
				len(result.History), result.State, result.ProviderCalls, result.RestoredWithoutProvider)
		}
	case "verify":
		result, verifyErr := sensory.Verify(*output)
		err = verifyErr
		if err == nil {
			_, err = fmt.Printf("verified deeds=%d state=%+v provider_route=disabled\n", len(result.History), result.State)
		}
	case "suite":
		if *output != "" {
			fmt.Fprintln(os.Stderr, "cell suite: -out is not supported")
			return 2
		}
		err = suite(*trace)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "cell %s: %v\n", mode, err)
		return 1
	}
	return 0
}

// suite runs the matched comparison matrix and the ablation controls on
// matched initial states, budgets and declared entropy, then prints every row.
func suite(trace bool) error {
	matched, err := sensory.SuiteConfigs()
	if err != nil {
		return err
	}
	ablations, err := sensory.AblationConfigs()
	if err != nil {
		return err
	}
	for _, section := range []struct {
		name    string
		configs []sensory.Config
	}{{"matched", matched}, {"ablation", ablations}} {
		trials, err := sensory.RunTrials(context.Background(), section.configs)
		if err != nil {
			return err
		}
		fmt.Printf("# %s\n", section.name)
		fmt.Println(sensory.SummaryHeader())
		for _, trial := range trials {
			fmt.Println(sensory.SummaryRow(trial.Summary))
			if !trace {
				continue
			}
			for _, receipt := range trial.Receipts {
				line, marshalErr := json.Marshal(receipt)
				if marshalErr != nil {
					return marshalErr
				}
				fmt.Printf("  %s/%s/%s %s\n", trial.Summary.Scenario, trial.Summary.Policy, trial.Summary.Sensor, line)
			}
		}
		fmt.Println()
	}
	return nil
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: cell new -out DIR -scenario NAME -policy NAME [-body NAME] [-sensor MODE] [-motor=BOOL] [-adaptation=BOOL]")
	fmt.Fprintln(os.Stderr, "       producer-coupled-v1 body requires producer-source-v1 scenario (and vice versa)")
	fmt.Fprintln(os.Stderr, "       cell <run|resume> -out DIR [-pause MOMENT]")
	fmt.Fprintln(os.Stderr, "       cell verify -out DIR")
	fmt.Fprintln(os.Stderr, "       cell suite [-trace]")
}
