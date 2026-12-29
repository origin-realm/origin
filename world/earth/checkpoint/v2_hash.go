package checkpoint

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"math"

	"github.com/origin-realm/origin/world/earth/model"
)

const (
	v2FormatVersion = uint32(1)
	v2IceWords      = 22
	v2CellBytes     = cellBytes + v2IceWords*8
	v2HashDomain    = "ORIGIN-EARTH-STATE-V2\x00"
	v2Magic         = "ORGE2CT\x00"
)

// HashV2 hashes the complete persistent V2 state, never the daily trace.
// Its separate domain, format version and count prevent a different state
// family or grid length from being mistaken for the same canonical stream.
// Physical's existing V1 encoding and Hash function remain unchanged.
func HashV2(cells []model.V2CellState) (string, error) {
	if _, err := v2FileSize(len(cells)); err != nil {
		return "", err
	}
	digest := v2StateHasher(len(cells))
	if err := writeV2Cells(digest, cells); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func v2FileSize(count int) (int64, error) {
	if _, err := fileSize(0); err != nil {
		return 0, err
	}
	if binary.Size(model.V2IceState{}) != v2IceWords*8 || binary.Size(model.V2CellState{}) != v2CellBytes {
		return 0, errors.New("V2 checkpoint state schema changed without a format version change")
	}
	if count < 0 || uint64(count) > uint64((math.MaxInt64-headerBytes)/v2CellBytes) {
		return 0, errors.New("V2 checkpoint cell count exceeds file size range")
	}
	return headerBytes + int64(count)*v2CellBytes, nil
}

func v2StateHasher(count int) hash.Hash {
	digest := sha256.New()
	_, _ = digest.Write([]byte(v2HashDomain))
	var prefix [12]byte
	binary.LittleEndian.PutUint32(prefix[:4], v2FormatVersion)
	binary.LittleEndian.PutUint64(prefix[4:], uint64(count))
	_, _ = digest.Write(prefix[:])
	return digest
}

func writeV2Cells(writer io.Writer, cells []model.V2CellState) error {
	var encoded [v2CellBytes]byte
	for _, cell := range cells {
		encodeV2Cell(encoded[:], cell)
		if err := writeFull(writer, encoded[:]); err != nil {
			return err
		}
	}
	return nil
}

// Wire version 1 is exactly Physical's 19 V1 words followed by these 22
// cryosphere words. Every quantity is signed int64 little-endian, including
// cold energy, 3650-day release carries and annual snow-classification stocks.
func encodeV2Cell(encoded []byte, cell model.V2CellState) {
	encodeCell(encoded[:cellBytes], cell.Physical)
	ice := cell.Ice
	words := [...]int64{
		ice.LandIceSnowKg,
		ice.BareSnowSensible.Jm2, ice.BareSnowSensible.RemJ,
		ice.LandIceSnowSensible.Jm2, ice.LandIceSnowSensible.RemJ,
		ice.NonLandSnowSensible.Jm2, ice.NonLandSnowSensible.RemJ,
		ice.LandSMB.MassKg, ice.LandSMB.Sensible.Jm2, ice.LandSMB.Sensible.RemJ,
		ice.ShelfSMB.MassKg, ice.ShelfSMB.Sensible.Jm2, ice.ShelfSMB.Sensible.RemJ,
		ice.Iceberg.MassKg, ice.Iceberg.Sensible.Jm2, ice.Iceberg.Sensible.RemJ,
		ice.LandSMBRem, ice.ShelfSMBRem,
		ice.LandOpeningSnowKg, ice.LandPersistentSnowKg,
		ice.ShelfOpeningSnowKg, ice.ShelfPersistentSnowKg,
	}
	for index, word := range words {
		start := cellBytes + index*8
		binary.LittleEndian.PutUint64(encoded[start:start+8], uint64(word))
	}
}

func decodeV2Cell(encoded []byte) model.V2CellState {
	var words [v2IceWords]int64
	for index := range words {
		start := cellBytes + index*8
		words[index] = int64(binary.LittleEndian.Uint64(encoded[start : start+8]))
	}
	return model.V2CellState{
		Physical: decodeCell(encoded[:cellBytes]),
		Ice: model.V2IceState{
			LandIceSnowKg:       words[0],
			BareSnowSensible:    model.Energy{Jm2: words[1], RemJ: words[2]},
			LandIceSnowSensible: model.Energy{Jm2: words[3], RemJ: words[4]},
			NonLandSnowSensible: model.Energy{Jm2: words[5], RemJ: words[6]},
			LandSMB:             model.V2IceReservoir{MassKg: words[7], Sensible: model.Energy{Jm2: words[8], RemJ: words[9]}},
			ShelfSMB:            model.V2IceReservoir{MassKg: words[10], Sensible: model.Energy{Jm2: words[11], RemJ: words[12]}},
			Iceberg:             model.V2IceReservoir{MassKg: words[13], Sensible: model.Energy{Jm2: words[14], RemJ: words[15]}},
			LandSMBRem:          words[16], ShelfSMBRem: words[17],
			LandOpeningSnowKg: words[18], LandPersistentSnowKg: words[19],
			ShelfOpeningSnowKg: words[20], ShelfPersistentSnowKg: words[21],
		},
	}
}
