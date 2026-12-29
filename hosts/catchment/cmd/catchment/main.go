package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	catchment "github.com/origin-realm/origin/hosts/catchment"
	"github.com/origin-realm/origin/proto/spec"
)

func main() { os.Exit(run(os.Args[1:])) }

func run(arguments []string) int {
	if len(arguments) == 0 {
		usage()
		return 2
	}
	mode := arguments[0]
	if strings.HasPrefix(mode, "experiment-") {
		return runExperiment(mode, arguments[1:])
	}
	if mode == "cut" || mode == "ask" {
		return runSourceCommand(mode, arguments[1:], os.Stdin, os.Stdout, os.Stderr)
	}
	flags := flag.NewFlagSet(mode, flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	output := flags.String("out", "", "new or existing output directory")
	pause := flags.String("pause", "", "save this moment's proposal and exit before submission")
	var verifyAt string
	if mode == "verify" {
		flags.StringVar(&verifyAt, "at", "", "verify a closed cut with this many completed moments")
	}
	if err := flags.Parse(arguments[1:]); err != nil {
		return 2
	}
	var err error
	switch mode {
	case "new":
		err = catchment.CreateOutput(*output)
		if err == nil {
			_, err = fmt.Printf("created %s\n", *output)
		}
	case "run", "resume":
		var pauseAt *spec.WorldMoment
		if *pause != "" {
			number, parseErr := strconv.ParseUint(*pause, 10, 64)
			if parseErr != nil || number >= catchment.MomentBudget {
				fmt.Fprintln(os.Stderr, "catchment: pause must be within 0..15")
				return 2
			}
			value := spec.WorldMoment(number)
			pauseAt = &value
		}
		result, continueErr := catchment.Continue(context.Background(), *output, mode == "resume", pauseAt, os.Stdout)
		err = continueErr
		if err == nil && pauseAt == nil {
			_, err = fmt.Printf("complete deeds=%d state=%+v provider_calls=%d restored_without_provider=%t\n", len(result.History), result.State, result.ProviderCalls, result.RestoredWithoutProvider)
		}
	case "verify":
		if verifyAt != "" {
			err = verifySourceCut(*output, verifyAt, os.Stdout)
		} else {
			result, verifyErr := catchment.VerifyCut(*output, catchment.MomentBudget)
			err = verifyErr
			if err == nil {
				_, err = fmt.Printf("verified deeds=%d state=%+v provider_route=disabled source_bindings_verified=%d\n", len(result.History), result.State, result.SourceBindings)
			}
		}
	default:
		usage()
		return 2
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "catchment %s: %v\n", mode, err)
		return 1
	}
	return 0
}

func runExperiment(mode string, arguments []string) int {
	flags := flag.NewFlagSet(mode, flag.ContinueOnError)
	flags.SetOutput(os.Stderr)
	output := flags.String("out", "", "new or existing output directory")
	var profile, policy, pause *string
	var donor string
	switch mode {
	case "experiment-new":
		profile = flags.String("profile", "", "fixed forcing profile")
		policy = flags.String("policy", "", "resident policy")
		flags.Func("learn-from", "verified completed donor experiment (same profile)", func(path string) error {
			if strings.TrimSpace(path) == "" {
				return fmt.Errorf("donor directory is empty")
			}
			donor = path
			return nil
		})
	case "experiment-run", "experiment-resume":
		pause = flags.String("pause", "", "save this moment's proposal and exit before submission")
	case "experiment-verify":
	default:
		usage()
		return 2
	}
	if err := flags.Parse(arguments); err != nil {
		return 2
	}
	if rejectUnexpectedArguments(mode, flags.Args()) {
		return 2
	}

	var err error
	switch mode {
	case "experiment-new":
		if *profile == "" || *policy == "" {
			fmt.Fprintln(os.Stderr, "catchment experiment-new: -profile and -policy are required")
			return 2
		}
		config, configErr := catchment.NewExperimentConfig(*profile, catchment.ExperimentPolicy(*policy))
		if configErr != nil {
			fmt.Fprintf(os.Stderr, "catchment experiment-new: %v\n", configErr)
			return 2
		}
		if donor != "" {
			config, err = catchment.NewExperimentConfigFromRun(*profile, catchment.ExperimentPolicy(*policy), donor)
			if err != nil {
				break
			}
		}
		err = catchment.CreateExperimentOutput(*output, config)
		if err == nil {
			_, err = fmt.Printf("created %s\n", *output)
		}
	case "experiment-run", "experiment-resume":
		var pauseAt *spec.WorldMoment
		if *pause != "" {
			number, parseErr := strconv.ParseUint(*pause, 10, 64)
			if parseErr != nil || number >= catchment.MomentBudget {
				fmt.Fprintln(os.Stderr, "catchment: pause must be within 0..15")
				return 2
			}
			value := spec.WorldMoment(number)
			pauseAt = &value
		}
		result, continueErr := catchment.ContinueExperiment(context.Background(), *output, mode == "experiment-resume", pauseAt, os.Stdout)
		err = continueErr
		if err == nil && pauseAt == nil {
			_, err = fmt.Printf("complete deeds=%d state=%+v provider_calls=%d restored_without_provider=%t\n", len(result.History), result.State, result.ProviderCalls, result.RestoredWithoutProvider)
		}
	case "experiment-verify":
		result, verifyErr := catchment.VerifyExperiment(*output)
		err = verifyErr
		if err == nil {
			_, err = fmt.Printf("verified deeds=%d state=%+v provider_route=disabled\n", len(result.History), result.State)
		}
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "catchment %s: %v\n", mode, err)
		return 1
	}
	return 0
}

func rejectUnexpectedArguments(mode string, arguments []string) bool {
	if len(arguments) == 0 {
		return false
	}
	fmt.Fprintf(os.Stderr, "catchment %s: unexpected arguments: %s\n", mode, strings.Join(arguments, " "))
	return true
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: catchment <new|run|resume|verify> -out DIR [-pause MOMENT]")
	fmt.Fprintln(os.Stderr, "       catchment <cut|verify> -out DIR -at COMPLETED_MOMENTS")
	fmt.Fprintln(os.Stderr, "       catchment ask -out DIR -at NEXT_MOMENT -source ID -version VERSION")
	fmt.Fprintln(os.Stderr, "       catchment experiment-new -out DIR -profile <current|shifted|clustered|sparse> -policy <baseline|adaptive> [-learn-from DONOR_DIR (adaptive only)]")
	fmt.Fprintln(os.Stderr, "       catchment <experiment-run|experiment-resume|experiment-verify> -out DIR [-pause MOMENT]")
}
