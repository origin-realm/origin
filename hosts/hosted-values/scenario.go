package hostedvalues

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/proto/spec"
)

func jsonNumber(moment spec.WorldMoment) string { return strconv.FormatUint(uint64(moment), 10) }

type Row struct {
	Moment  spec.WorldMoment
	Atoms   uint64
	RGB     [3]uint8
	Mode    string
	Counter int64
}

// Rows is a literal acceptance oracle: eight distinct accepted transitions and
// two successive denied operations between valid ones.
func Rows() []Row {
	return []Row{
		{0, 3, [3]uint8{1, 2, 3}, "set", 1},
		{1, 5, [3]uint8{4, 5, 6}, "set", 2},
		{2, 7, [3]uint8{7, 8, 9}, "set", 3},
		{3, 11, [3]uint8{10, 11, 12}, "set", 4},
		{4, 11, [3]uint8{10, 11, 12}, "unbalanced", 4},
		{5, 11, [3]uint8{10, 11, 12}, "unbalanced", 4},
		{6, 13, [3]uint8{13, 14, 15}, "set", 5},
		{7, 17, [3]uint8{16, 17, 18}, "set", 6},
		{8, 19, [3]uint8{19, 20, 21}, "set", 7},
		{9, 23, [3]uint8{22, 23, 24}, "set", 8},
	}
}

func AtomJSON(count uint64) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"left":{"h":%d},"right":{"h":%d}}`, count, count))
}

func RowPrayer(row Row) spec.Prayer {
	// The row's fixed numeric carriers always encode as JSON. A construction
	// error is a broken authored fixture, never an empty replacement payload.
	color, err := json.Marshal(row.RGB)
	if err != nil {
		panic(err)
	}
	prayer, err := Prayer(row.Moment, AtomJSON(row.Atoms), color, row.Mode)
	if err != nil {
		panic(err)
	}
	return prayer
}

func CheckRow(runtime *kernel.Runtime, row Row) error {
	expected := map[string]any{AtomsPath: AtomJSON(row.Atoms), ColorPath: row.RGB[:], CounterPath: row.Counter}
	for path, want := range expected {
		got, err := runtime.Behold(path)
		if err != nil {
			return err
		}
		left, err := spec.CanonicalBytes(got.Value)
		if err != nil {
			return err
		}
		right, err := spec.CanonicalBytes(want)
		if err != nil {
			return err
		}
		if string(left) != string(right) {
			return fmt.Errorf("moment %d %s got %s want %s", row.Moment, path, left, right)
		}
	}
	return nil
}
