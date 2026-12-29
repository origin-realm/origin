// The audit reads one original ledger state from stdin and streams its own
// daily ephemeris. It imports the force/step implementation, not cmd/sky.
package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/origin-realm/origin/hosts/solar/orbit"
)

const (
	anchor   = 210
	zeroJD   = -5236809.5
	backDays = int(orbit.InitialJulianDateTDB - anchor*36525 - zeroJD)
	lastDay  = 730
)

func run() error {
	steps := flag.Int("steps-per-day", 0, "fixed integration steps per day")
	legacy := flag.Bool("legacy-probe", false, "diagnose the old daily method at finer steps")
	flag.Parse()
	perDay := *steps
	if flag.NArg() != 0 || (perDay != 1 && perDay != 2 && !(*legacy && (perDay == 4 || perDay == 8))) {
		return errors.New("audit needs 1 or 2 steps per day (legacy diagnosis also allows 4 or 8)")
	}
	var s orbit.State
	if err := json.NewDecoder(os.Stdin).Decode(&s); err != nil {
		return err
	}
	if s.Step != anchor {
		return errors.New("audit requires the original step 210")
	}
	advance := orbit.IntegrateEphemerisStep
	if *legacy {
		advance = func(s orbit.State, h float64) (orbit.State, error) {
			return orbit.IntegrateDay(s, h, 1)
		}
	}
	h := 1 / float64(perDay)
	for step := 0; step < backDays*perDay; step++ {
		next, err := advance(s, -h)
		if err != nil {
			return fmt.Errorf("backward step %d: %w", step, err)
		}
		s = next
	}
	output := bufio.NewWriter(os.Stdout)
	intervals := lastDay * perDay
	for step := 0; step <= intervals; step++ {
		if step%perDay == 0 {
			// Full Cartesian state (including Moon), then the Earth's spin.
			var row [len(s.Positions)*6 + 3]float64
			for i := range s.Positions {
				copy(row[6*i:6*i+3], s.Positions[i][:])
				copy(row[6*i+3:6*i+6], s.Velocities[i][:])
			}
			copy(row[len(row)-3:], s.Spin[:])
			if err := binary.Write(output, binary.LittleEndian, row); err != nil {
				return err
			}
		}
		if step < intervals {
			next, err := advance(s, h)
			if err != nil {
				return fmt.Errorf("forward step %d: %w", step, err)
			}
			s = next
		}
	}
	return output.Flush()
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
