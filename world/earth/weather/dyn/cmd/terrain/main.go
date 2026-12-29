package main

import (
	"bufio"
	"compress/gzip"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/origin-realm/origin/world/earth/weather/dyn"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	var options dyn.TerrainShortOptions
	flag.StringVar(&options.Case, "case", "", "old, zero, mountain, or real")
	flag.Float64Var(&options.GridDegrees, "grid", 5, "grid spacing in degrees (5 or 2.5)")
	flag.IntVar(&options.StepSeconds, "dt", 900, "step in seconds (900 or 450)")
	flag.IntVar(&options.DurationSeconds, "seconds", 3600, "duration, no more than 3600 seconds")
	heights := flag.String("heights", "", "little-endian float64 height file in meters, real case only")
	flag.Parse()
	if flag.NArg() != 0 {
		return fmt.Errorf("unexpected positional argument: %s", flag.Arg(0))
	}
	var input io.Reader
	if *heights != "" {
		f, err := os.Open(*heights)
		if err != nil {
			return err
		}
		defer f.Close()
		input = f
	}
	stdout := bufio.NewWriter(os.Stdout)
	compressed := gzip.NewWriter(stdout)
	if err := dyn.RunTerrainShort(options, input, compressed); err != nil {
		return err
	}
	if err := compressed.Close(); err != nil {
		return err
	}
	return stdout.Flush()
}
