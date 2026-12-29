package dyn

import (
	"encoding/binary"
	"fmt"
	"io"
	"math"
)

func readInitialTheta(input io.Reader, spec caseSpec) ([]float64, error) {
	count := spec.cells() * spec.levels()
	byteCount := count * 8
	data, err := io.ReadAll(io.LimitReader(input, int64(byteCount)+1))
	if err != nil {
		return nil, fmt.Errorf("read HS94 T.init: %w", err)
	}
	if len(data) != byteCount {
		return nil, fmt.Errorf("HS94 T.init: expected %d bytes (big-endian float64, %d×%d×%d), read %d", byteCount, spec.nx, spec.ny, spec.levels(), len(data))
	}
	theta := make([]float64, count)
	for index := range theta {
		theta[index] = math.Float64frombits(binary.BigEndian.Uint64(data[8*index:]))
		if math.IsNaN(theta[index]) || math.IsInf(theta[index], 0) {
			return nil, fmt.Errorf("HS94 T.init: non-finite potential temperature at index %d", index)
		}
	}
	return theta, nil
}

// DiagnoseInitial writes the initial mesh monitors and, if requested, the
// geopotential anomaly used in the first momentum step as big-endian float64.
// It does not advance the atmosphere.
func DiagnoseInitial(input io.Reader, monitors, geopotential io.Writer) error {
	spec := shortSpec()
	theta, err := readInitialTheta(input, spec)
	if err != nil {
		return err
	}
	mon := monitor{out: monitors}
	newMesh(spec).monitorGrid(&mon)
	if mon.err != nil {
		return fmt.Errorf("write HS94 initial monitor: %w", mon.err)
	}
	if geopotential != nil {
		phi := make([]float64, fieldCount)
		newHydrostaticWeights(spec).hydrostatic(spec, theta, phi)
		if err := binary.Write(geopotential, binary.BigEndian, phi); err != nil {
			return fmt.Errorf("write HS94 geopotential: %w", err)
		}
	}
	return nil
}
