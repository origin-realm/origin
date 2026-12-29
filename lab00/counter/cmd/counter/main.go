package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math/big"
	"os"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"time"

	"github.com/origin-realm/origin/lab00/counter"
)

// A verdict must not depend on how fast the machine is, so running out of
// either allowance is neither an acceptance nor a refusal: nothing on stdout,
// one line on stderr, exit code 3.
var (
	wallClock   = time.Now
	wallLimit   = 5 * time.Second
	memoryLimit = uint64(1 << 30)
)

type unfinished string

func (u unfinished) Error() string { return "Check unfinished: " + string(u) }

func main() {
	if err := run(os.Args[1:]); err != nil {
		var cut unfinished
		if errors.As(err, &cut) {
			fmt.Fprintln(os.Stderr, cut)
			os.Exit(3)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("Usage: counter look|search|run [options] machine; counter check FILE|-; counter relay -")
	}
	encode := json.NewEncoder(os.Stdout)
	switch args[0] {
	case "check", "relay":
		judge := counter.Check
		if args[0] == "relay" {
			if len(args) != 2 || args[1] != "-" {
				return errors.New("Usage: counter relay - reads from stdin")
			}
			judge = counter.CheckRelay
		}
		if len(args) != 2 {
			return errors.New("check: give a JSON file, or use - to read from stdin")
		}
		var reader io.Reader = os.Stdin
		if args[1] != "-" {
			file, err := os.Open(args[1])
			if err != nil {
				return err
			}
			defer file.Close()
			reader = file
		}
		input, err := io.ReadAll(io.LimitReader(reader, (1<<20)+1))
		if err != nil {
			return err
		}
		output, err := checkWithin(input, judge)
		if err != nil && !errors.Is(err, counter.ErrRejected) {
			return err
		}
		return encode.Encode(json.RawMessage(output))
	case "look":
		flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
		count := flags.Int("n", 40, "maximum number of arrivals to display")
		modulus := flags.Int("mod", 6, "show residues for moduli 2 through this value")
		m, err := machineArgs(flags, args[1:])
		if err != nil {
			return err
		}
		if *count < 1 || *count > 10000 || *modulus < 2 || *modulus > 256 {
			return errors.New("n must be 1 to 10000 and mod must be 2 to 256")
		}
		mods := make([]int, 0, *modulus-1)
		for i := 2; i <= *modulus; i++ {
			mods = append(mods, i)
		}
		return encode.Encode(counter.Look(m, *count, mods, time.Now().Add(time.Second)))
	case "run":
		flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
		limit := flags.String("steps", "", "optional exact step limit")
		wall := flags.Duration("time", time.Second, "run time limit (at most 1 second)")
		m, err := machineArgs(flags, args[1:])
		if err != nil {
			return err
		}
		if *wall <= 0 || *wall > time.Second {
			return errors.New("time must be greater than zero and at most 1s")
		}
		var steps *big.Int
		if *limit != "" {
			var ok bool
			steps, ok = new(big.Int).SetString(*limit, 10)
			if !ok || steps.Sign() < 0 || len(*limit) > 4096 {
				return errors.New("steps must be a nonnegative integer of at most 4096 digits")
			}
		}
		return encode.Encode(counter.Run(m, time.Now().Add(*wall), steps))
	case "search":
		flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
		params := flags.Int("params", 3, "maximum number of parameters in a shape")
		stride := flags.Int("stride", 4, "sample every nth arrival at the same instruction")
		modulus := flags.Int("mod", 6, "largest modulus allowed for a split")
		focus := flags.String("pc", "", "only try shapes inferred at this instruction")
		wall := flags.Duration("time", 10*time.Second, "search time limit (at most 10 seconds)")
		var prefixSteps uint64
		flags.Func("prefix-steps", "original-instruction step limit for the concrete prefix", func(value string) error {
			steps, err := strconv.ParseUint(value, 10, 64)
			if err != nil || steps == 0 {
				return errors.New("prefix-steps must be a positive decimal integer that fits in uint64")
			}
			prefixSteps = steps
			return nil
		})
		m, err := machineArgs(flags, args[1:])
		if err != nil {
			return err
		}
		if *params < 1 || *params > 24 || *stride < 1 || *stride > 24 ||
			*modulus < 2 || *modulus > 256 || *wall <= 0 || *wall > 10*time.Second {
			return errors.New("params and stride must be 1 to 24, mod must be 2 to 256, and time must be greater than zero and at most 10s")
		}
		if *focus != "" && (len(*focus) != 1 || (*focus)[0] < 'A' || int((*focus)[0]-'A') >= m.Instructions()) {
			return errors.New("pc must be an instruction address in the machine")
		}
		proof, stop := counter.SearchWithStatus(m, counter.SearchOptions{
			Parameters: *params, Stride: *stride, Modulus: *modulus, Focus: *focus, Deadline: time.Now().Add(*wall),
			PrefixSteps: prefixSteps,
		})
		if proof == nil {
			unknown := map[string]string{"verdict": "unknown"}
			if stop != "" {
				unknown["prefix_stop"] = stop
			}
			return encode.Encode(unknown)
		}
		return encode.Encode(json.RawMessage(proof))
	default:
		return errors.New("unknown command; use look, search, check, run, or relay")
	}
}

func checkWithin(input []byte, judge counter.Judge) ([]byte, error) {
	debug.SetMemoryLimit(int64(memoryLimit / 8 * 7))
	start := wallClock()
	type answer struct {
		output []byte
		err    error
	}
	done := make(chan answer, 1)
	go func() {
		output, err := judge(input)
		done <- answer{output, err}
	}()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var got *answer
		select {
		case a := <-done:
			got = &a
		case <-tick.C:
		}
		if wallClock().Sub(start) > wallLimit {
			return nil, unfinished("time limit")
		}
		if held() > memoryLimit {
			return nil, unfinished("memory limit")
		}
		if got != nil {
			return got.output, got.err
		}
	}
}

// held is what the Go runtime currently keeps from the operating system.
func held() uint64 {
	use := []metrics.Sample{{Name: "/memory/classes/total:bytes"}, {Name: "/memory/classes/heap/released:bytes"}}
	metrics.Read(use)
	return use[0].Value.Uint64() - use[1].Value.Uint64()
}

func machineArgs(flags *flag.FlagSet, args []string) (counter.Machine, error) {
	if err := flags.Parse(args); err != nil {
		return counter.Machine{}, err
	}
	if flags.NArg() != 1 {
		return counter.Machine{}, errors.New("give one machine and put options before it")
	}
	return counter.Parse(flags.Arg(0))
}
