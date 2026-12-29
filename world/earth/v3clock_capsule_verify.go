package earth

import (
	"errors"

	"github.com/origin-realm/origin/world/earth/checkpoint"
)

// V3ClockCapsuleBookInfo describes an embedded book without exposing its bytes.
type V3ClockCapsuleBookInfo struct {
	SHA256    string
	SizeBytes int // Length of the decoded book, not its JSON representation.
}

// V3ClockCapsuleInfo is the verified, metadata-only summary of a V3 clock capsule.
type V3ClockCapsuleInfo struct {
	Schema              string
	PhysicalDay         int
	ElapsedMicroseconds int64  // Physical time since the capsule's checked epoch.
	SHA256              string // Digest of the exact capsule bytes.
	SizeBytes           int
	Aion                V3ClockCapsuleBookInfo
	World               V3ClockCapsuleBookInfo
	Moments             V3ClockCapsuleBookInfo
	StateSHA256         string // Closing state digest checked against the final compact receipt.
}

// VerifyV3ClockCapsule checks a capsule in memory, without opening an archive.
// expectedSHA256 is required: obtain the exact capsule's pin from an independent,
// trusted source as 64 lowercase hexadecimal characters, not from body itself.
// The whole capsule must match that pin before its contents are decoded.
//
// The checks cover canonical form, the daily clock position, the three embedded
// books' byte digests, and the closing state against its compact receipt. This
// does not authenticate origin, validate the books as journals, check external
// static inputs or their binding, or establish that the run can be replayed or
// resumed. On failure the result is the zero value.
//
// Given capsuleBytes and an independently obtained pin, a caller can use:
//
//	info, err := earth.VerifyV3ClockCapsule(capsuleBytes, pin)
//	if err != nil {
//		return err
//	}
//	fmt.Printf("Day %d: %d microseconds\n", info.PhysicalDay, info.ElapsedMicroseconds)
func VerifyV3ClockCapsule(body []byte, expectedSHA256 string) (V3ClockCapsuleInfo, error) {
	if len(expectedSHA256) != 64 || !v3CValidBD0(expectedSHA256) {
		return V3ClockCapsuleInfo{}, errors.New("earth clock: expected capsule SHA-256 must be 64 lowercase hexadecimal characters")
	}
	if len(body) == 0 || len(body) > checkpoint.MaxClockBytes {
		return V3ClockCapsuleInfo{}, errors.New("earth clock: capsule size out of bounds")
	}
	if v2Digest(body) != expectedSHA256 {
		return V3ClockCapsuleInfo{}, errors.New("earth clock: capsule differs from the expected SHA-256")
	}

	capsule, _, err := decodeV3ClockCapsule(body)
	if err != nil {
		// Decoder errors may quote capsule content; do not expose it here.
		return V3ClockCapsuleInfo{}, errors.New("earth clock: capsule failed content validation")
	}

	bookInfo := func(book v3ClockBook) V3ClockCapsuleBookInfo {
		return V3ClockCapsuleBookInfo{SHA256: book.SHA256, SizeBytes: len(book.Bytes)}
	}
	day := capsule.PhysicalDay
	return V3ClockCapsuleInfo{
		Schema: capsule.Schema, PhysicalDay: day, ElapsedMicroseconds: int64(day) * v3ClockDayUS,
		SHA256: expectedSHA256, SizeBytes: len(body),
		Aion: bookInfo(capsule.Books.Aion), World: bookInfo(capsule.Books.World),
		Moments: bookInfo(capsule.Books.Moments), StateSHA256: capsule.Native.Days[day-1].StateSHA256,
	}, nil
}
