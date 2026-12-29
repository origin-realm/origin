// Package frameappend writes a local projection of the native Earth's durable ACKs.
// The resulting film never grants authority to resume a world or verify an ACK.
package frameappend

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
)

const (
	fileMagic     = "ORGFILM\x00"
	dayMagic      = "ORGDAY\x00\x01"
	completeMark  = "ORGFEND\xa5"
	headerLead    = 24
	recordLead    = 120
	recordTail    = sha256.Size + len(completeMark)
	supportBytes  = 6 * 8
	cellBytes     = 2*4 + 5*8
	maxHeaderJSON = 64 << 10
)

const (
	Air uint8 = 1 << iota
	LandSnow
	FixedIceSnow
	SeaIce
	LivePlant
	LandWater
	SeaSurface
	allFields = Air | LandSnow | FixedIceSnow | SeaIce | LivePlant | LandWater | SeaSurface
)

// NotObserved is the source declaration for a column unavailable in this world.
const NotObserved = "not-observed"

// Header identifies one native world and its immutable physical support. Field
// sources describe exactly what was recorded, including the observation time.
// Grid g0 is 36x72 (5 degrees); g1 is 360x720 (0.5 degrees).
type Header struct {
	AionID           string    `json:"aion_id"`
	WorldHash        string    `json:"world_hash"`
	RunID            string    `json:"run_id"`
	InputSHA256      string    `json:"input_sha256"`
	PhysicsSHA256    string    `json:"physics_sha256"`
	OperatorRevision string    `json:"operator_revision"`
	Profile          string    `json:"profile"`
	Grid             string    `json:"grid"`
	FieldSources     [7]string `json:"field_sources"`
	Geometry         []Support `json:"-"`
}

// Support partitions the whole cell into geographic areas, not moving wet
// ownership. OceanM2 is not a claim that all that area was certified open water.
type Support struct {
	AreaM2, BareLandM2, GroundedIceM2, FixedNonLandIceM2, OceanM2 int64
	// CertifiedOpenWaterM2 is the wet ownership subset when the model has
	// certified nodes. nil means the model did not declare the subset.
	CertifiedOpenWaterM2 *int64
}

// Cell carries exact native units; a missing field must have its Present bit
// clear. A present zero is a real observation and is not treated as missing.
type Cell struct {
	AirMK, SeaSurfaceMK                                             int32
	LandSnowKg, FixedIceSnowKg, SeaIceKg, LivePlantKgC, LandWaterKg int64
	Present                                                         uint8
}

// Ack is copied from native genesis verification or the durable native ACK
// callback. Hash words are full bare lowercase SHA-256 hex, not abbreviations.
type Ack struct {
	Day                     int
	Position                uint64
	StateSHA256, PrefixRoot string
	PayloadDigest           string
}

func digestWord(s string) bool {
	if len(s) != 2*sha256.Size {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func validDay(day int) bool {
	return day >= 0 && uint64(day) <= math.MaxUint32
}

func validAck(ack Ack) bool {
	return validDay(ack.Day) && ack.Position > 0 && digestWord(ack.StateSHA256) &&
		digestWord(ack.PrefixRoot) && digestWord(ack.PayloadDigest)
}

func encodeHeader(header Header) ([]byte, uint8, error) {
	if header.AionID != "soliii.earth" || !strings.HasPrefix(header.WorldHash, "sha256:") ||
		!digestWord(strings.TrimPrefix(header.WorldHash, "sha256:")) || header.RunID != "run.earth."+header.WorldHash ||
		!digestWord(header.InputSHA256) || (header.PhysicsSHA256 != "" && !digestWord(header.PhysicsSHA256)) ||
		strings.TrimSpace(header.OperatorRevision) == "" || strings.TrimSpace(header.Profile) == "" {
		return nil, 0, errors.New("film: incomplete native world, input, or operator identity")
	}
	var count int
	switch header.Grid {
	case "g0":
		count = 36 * 72
	case "g1":
		count = 360 * 720
	default:
		return nil, 0, errors.New("film: unsupported grid")
	}
	if len(header.Geometry) != count {
		return nil, 0, fmt.Errorf("film: geometry must contain %d cells", count)
	}
	var declared uint8
	for i, source := range header.FieldSources {
		if strings.TrimSpace(source) == "" {
			return nil, 0, fmt.Errorf("film: missing source declaration for column %d", i)
		}
		if source != NotObserved {
			declared |= 1 << i
		}
	}
	metadata, err := json.Marshal(header)
	if err != nil {
		return nil, 0, err
	}
	if len(metadata) > maxHeaderJSON {
		return nil, 0, errors.New("film: header metadata exceeds limit")
	}
	data := make([]byte, headerLead+len(metadata)+count*supportBytes+sha256.Size)
	copy(data, fileMagic)
	binary.LittleEndian.PutUint32(data[8:], 1)
	binary.LittleEndian.PutUint32(data[12:], uint32(len(metadata)))
	binary.LittleEndian.PutUint32(data[16:], uint32(count*supportBytes))
	copy(data[headerLead:], metadata)
	offset := headerLead + len(metadata)
	for i, support := range header.Geometry {
		if support.AreaM2 <= 0 {
			return nil, 0, fmt.Errorf("film: nonpositive area at cell %d", i)
		}
		parts := [...]int64{support.BareLandM2, support.GroundedIceM2, support.FixedNonLandIceM2, support.OceanM2}
		binary.LittleEndian.PutUint64(data[offset:], uint64(support.AreaM2))
		offset += 8
		remaining := support.AreaM2
		for _, part := range parts {
			if part < 0 || part > remaining {
				return nil, 0, fmt.Errorf("film: invalid support partition at cell %d", i)
			}
			remaining -= part
			binary.LittleEndian.PutUint64(data[offset:], uint64(part))
			offset += 8
		}
		if remaining != 0 {
			return nil, 0, fmt.Errorf("film: incomplete support partition at cell %d", i)
		}
		certified := int64(math.MinInt64)
		if support.CertifiedOpenWaterM2 != nil {
			certified = *support.CertifiedOpenWaterM2
			if certified < 0 || certified > support.OceanM2 {
				return nil, 0, fmt.Errorf("film: invalid certified wet subset at cell %d", i)
			}
		}
		binary.LittleEndian.PutUint64(data[offset:], uint64(certified))
		offset += 8
	}
	sum := sha256.Sum256(data[:offset])
	copy(data[offset:], sum[:])
	return data, declared, nil
}

func recordLength(cells int) int { return recordLead + cells*cellBytes + recordTail }

func encodeRecord(ack Ack, cells []Cell, declared uint8) ([]byte, error) {
	data := make([]byte, recordLength(len(cells)))
	copy(data, dayMagic)
	binary.LittleEndian.PutUint32(data[8:], uint32(ack.Day))
	binary.LittleEndian.PutUint64(data[16:], ack.Position)
	for i, word := range [...]string{ack.StateSHA256, ack.PrefixRoot, ack.PayloadDigest} {
		// Append has already validated these words.
		_, _ = hex.Decode(data[24+i*sha256.Size:], []byte(word))
	}
	n := len(cells)
	for i, cell := range cells {
		if cell.Present&^declared != 0 {
			return nil, fmt.Errorf("film: undeclared field present at cell %d", i)
		}
		air := cell.AirMK
		sea := cell.SeaSurfaceMK
		if cell.Present&Air == 0 {
			air = math.MinInt32
		} else if air <= 0 {
			return nil, fmt.Errorf("film: nonpositive air temperature at cell %d", i)
		}
		if cell.Present&SeaSurface == 0 {
			sea = math.MinInt32
		} else if sea <= 0 {
			return nil, fmt.Errorf("film: nonpositive sea temperature at cell %d", i)
		}
		binary.LittleEndian.PutUint32(data[recordLead+i*4:], uint32(air))
		stocks := [...]int64{cell.LandSnowKg, cell.FixedIceSnowKg, cell.SeaIceKg, cell.LivePlantKgC, cell.LandWaterKg}
		for column, value := range stocks {
			if cell.Present&(LandSnow<<column) == 0 {
				value = math.MinInt64
			} else if value < 0 {
				return nil, fmt.Errorf("film: negative inventory in column %d at cell %d", column+1, i)
			}
			binary.LittleEndian.PutUint64(data[recordLead+n*4+(column*n+i)*8:], uint64(value))
		}
		binary.LittleEndian.PutUint32(data[recordLead+n*44+i*4:], uint32(sea))
	}
	end := len(data) - recordTail
	sum := sha256.Sum256(data[:end])
	copy(data[end:], sum[:])
	copy(data[end+sha256.Size:], completeMark)
	return data, nil
}

func decodeAck(data []byte) (Ack, error) {
	end := len(data) - recordTail
	if string(data[:len(dayMagic)]) != dayMagic || binary.LittleEndian.Uint32(data[12:]) != 0 ||
		string(data[len(data)-len(completeMark):]) != completeMark {
		return Ack{}, errors.New("film: invalid frame marker or reserved word")
	}
	sum := sha256.Sum256(data[:end])
	if !bytes.Equal(sum[:], data[end:end+sha256.Size]) {
		return Ack{}, errors.New("film: frame digest mismatch")
	}
	return Ack{
		Day:           int(binary.LittleEndian.Uint32(data[8:])),
		Position:      binary.LittleEndian.Uint64(data[16:]),
		StateSHA256:   hex.EncodeToString(data[24:56]),
		PrefixRoot:    hex.EncodeToString(data[56:88]),
		PayloadDigest: hex.EncodeToString(data[88:120]),
	}, nil
}
