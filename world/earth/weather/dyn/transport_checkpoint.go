package dyn

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"

	"github.com/origin-realm/origin/world/earth/weather/dyn/internal/drymass"
)

// This version covers both the byte layout and settlement semantics. A change
// that makes an old checkpoint continue differently requires a new version.
const transportCheckpointVersion = "origin-transport-checkpoint\x01"

const (
	transportCheckpointHeaderBytes = len(transportCheckpointVersion) + sha256.Size + 7
	transportCheckpointTrackLimit  = 1024
)

// Checkpoint returns a self-contained copy of the last committed boundary.
// The byte slice includes the effective grid, exact stocks and vapor carry,
// and step count. It does not contain past steps or select future payment
// subdivisions. The caller owns persistence and can discard the session.
//
// Use the same fixed trackID when resuming. It must contain 1 to 1024 bytes;
// distinguish independent trajectories and configurations with different IDs.
// An embedded checksum detects accidental damage, not authenticity. Use
// checkpoints only from your own trusted storage. Do not call concurrently
// with Step or other session methods.
func (s *TransportSession) Checkpoint(trackID string) ([]byte, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	track, err := transportCheckpointTrack(trackID)
	if err != nil {
		return nil, err
	}

	data := append([]byte(transportCheckpointVersion), track[:]...)
	data = binary.BigEndian.AppendUint16(data, uint16(s.nx))
	data = binary.BigEndian.AppendUint16(data, uint16(s.ny))
	data = binary.BigEndian.AppendUint16(data, uint16(s.cells/(s.nx*s.ny)))
	var wet byte
	if s.wet {
		wet = 1
	}
	data = s.ledger.AppendTransportCheckpointBody(append(data, wet))
	checksum := sha256.Sum256(data)
	return append(data, checksum[:]...), nil
}

// ResumeTransportCheckpoint opens an independent session at a committed
// boundary without opening inputs or replay. Supply the same trackID used to
// make the checkpoint. It rejects unsupported versions, wrong tracks, damaged
// bytes and inconsistent stored state. The checksum is not authentication;
// only load checkpoints you trust. The input bytes are not retained.
//
// Use Step or StepWithPaymentSubdivisions as appropriate for each new segment.
// Older checkpoints of the same track can still be valid. Recovering one
// does not find pending inputs or choose the latest boundary for an external
// stream; the caller must keep that position and the future inputs.
func ResumeTransportCheckpoint(trackID string, data []byte) (*TransportSession, error) {
	track, err := transportCheckpointTrack(trackID)
	if err != nil {
		return nil, err
	}
	if len(data) < transportCheckpointHeaderBytes+sha256.Size {
		return nil, errors.New("transport checkpoint: truncated checkpoint")
	}
	versionEnd := len(transportCheckpointVersion)
	if string(data[:versionEnd]) != transportCheckpointVersion {
		return nil, errors.New("transport checkpoint: unsupported format or settlement version")
	}
	trackEnd := versionEnd + sha256.Size
	if [sha256.Size]byte(data[versionEnd:trackEnd]) != track {
		return nil, errors.New("transport checkpoint: wrong track ID")
	}

	grid := data[trackEnd:transportCheckpointHeaderBytes]
	nx := int(binary.BigEndian.Uint16(grid))
	ny := int(binary.BigEndian.Uint16(grid[2:]))
	nz := int(binary.BigEndian.Uint16(grid[4:]))
	if nx < 1 || ny < 1 || nz < 1 || nx > TransportMaxCells/ny/nz || grid[6] > 1 {
		return nil, errors.New("transport checkpoint: invalid grid or vapor mode")
	}
	cells, wet := nx*ny*nz, grid[6] == 1
	checksumStart := len(data) - sha256.Size
	body := data[transportCheckpointHeaderBytes:checksumStart]
	minimum, maximum := drymass.TransportCheckpointBodyBounds(cells, ny, wet, transportSessionCarryBits)
	if len(body) < minimum || len(body) > maximum {
		return nil, errors.New("transport checkpoint: invalid checkpoint size")
	}
	if sha256.Sum256(data[:checksumStart]) != [sha256.Size]byte(data[checksumStart:]) {
		return nil, errors.New("transport checkpoint: checksum mismatch")
	}
	ledger, err := drymass.OpenTransportCheckpointBody(body, nx, ny, nz, wet, transportSessionCarryBits)
	if err != nil {
		return nil, err
	}
	return &TransportSession{ledger: ledger, nx: nx, ny: ny, cells: cells, wet: wet}, nil
}

func transportCheckpointTrack(trackID string) ([sha256.Size]byte, error) {
	if len(trackID) == 0 || len(trackID) > transportCheckpointTrackLimit {
		return [sha256.Size]byte{}, errors.New("transport checkpoint: track ID must contain 1 to 1024 bytes")
	}
	return sha256.Sum256([]byte(trackID)), nil
}
