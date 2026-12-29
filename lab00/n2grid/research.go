// Package n2grid scores bounded grids and counts exact peak-lowering transfers.
package n2grid

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math/big"
	"math/bits"
	"os"
	"slices"
	"strconv"

	"github.com/origin-realm/origin/lab00/evidencepath"
	"github.com/origin-realm/origin/lab00/radix2"
)

const MaxBins = 1 << 23
const modulusCount = 5

// Report describes only the raw grid. It is not a v3 certificate
// or a challenge receipt. All unbounded integers and scores are strings.
type Report struct {
	Schema         string `json:"schema"`
	InputSHA       string `json:"input_sha256"`
	N              int    `json:"n"`
	Mass           string `json:"mass"`
	MaxHeight      string `json:"max_height"`
	RowCount       int    `json:"row_count"`
	RowSum         string `json:"row_sum"`
	RowsSHA        string `json:"rows_sha256"`
	Rows128SHA     string `json:"rows_u128le_sha256,omitempty"`
	Peak           string `json:"peak"`
	FirstPeakIndex int    `json:"first_peak_index"`
	PeakTies       int    `json:"peak_ties"`
	QExact         string `json:"q_exact"`
	QUpper         string `json:"q_upper_52"`
}

// Read verifies a headerless array of nonnegative little-endian int64
// heights in a static evidence directory. A failure never returns a report.
func Read(root, relative string) (*Report, error) {
	raw, err := ReadWordFile(root, relative, MaxBins)
	if err != nil {
		return nil, err
	}
	return score(raw, nil)
}

// ReadWordFile reads a stable, nonempty sequence of 8-byte little-endian
// words below the selected evidence root. maxWords must be in [1, MaxBins].
// No interpretation of the words or any framing is performed.
func ReadWordFile(root, relative string, maxWords int) ([]byte, error) {
	if maxWords < 1 || maxWords > MaxBins {
		return nil, errors.New("invalid research array word limit")
	}
	maxBytes := int64(maxWords) * 8
	if !evidencepath.ValidRelative(relative) {
		return nil, errors.New("invalid research array path")
	}
	path, info, err := evidencepath.Resolve(root, relative)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 || info.Size()%8 != 0 || info.Size() > maxBytes {
		return nil, fmt.Errorf("expected a regular file of 1 to %d little-endian words", maxBytes/8)
	}
	return readExact(path, info.Size())
}

func readExact(path string, size int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	raw := make([]byte, size)
	if _, err := io.ReadFull(file, raw); err != nil {
		return nil, err
	}
	var extra [1]byte
	if n, err := file.Read(extra[:]); n != 0 || err != io.EOF {
		return nil, errors.New("could not confirm end of file")
	}
	return raw, nil
}

// ObserveI64LE scores a stable, headerless sequence of 1 to MaxBins
// nonnegative int64 heights in little-endian form. The optional observer
// receives exact coefficients in index order. Its argument is read-only
// and valid only during the call. Discard observations if scoring fails.
func ObserveI64LE(raw []byte, observe func(*big.Int)) (*Report, error) {
	if len(raw) == 0 || len(raw)%8 != 0 || len(raw)/8 > MaxBins {
		return nil, fmt.Errorf("expected 1 to %d little-endian heights", MaxBins)
	}
	return score(raw, observe)
}

func score(raw []byte, observe func(*big.Int)) (*Report, error) {
	var mass, term, squared, energy big.Int
	var maxHeight uint64
	for i := range len(raw) / 8 {
		height := binary.LittleEndian.Uint64(raw[8*i:])
		if int64(height) < 0 {
			return nil, fmt.Errorf("negative height at index %d", i)
		}
		mass.Add(&mass, term.SetUint64(height))
		energy.Add(&energy, squared.Mul(&term, &term))
		maxHeight = max(maxHeight, height)
	}
	if mass.Sign() == 0 {
		return nil, errors.New("research array has zero mass")
	}

	// Each row is a dot product with a reflected shift of the zero-extended
	// input. Cauchy-Schwarz bounds it by its energy, with equality possible.
	parts, err := square(raw, &energy)
	if err != nil {
		return nil, err
	}
	rawSHA := sha256.Sum256(raw)
	out := Report{
		Schema: "0x00.autoconv.research.i64le.v1", InputSHA: hex.EncodeToString(rawSHA[:]),
		N: len(raw) / 8, Mass: mass.String(), MaxHeight: strconv.FormatUint(maxHeight, 10),
	}
	if err := out.summarize(parts, &energy, &mass, observe); err != nil {
		return nil, err
	}
	return &out, nil
}

// Moduli returns distinct primes p below 2^32 with 2^24 | p-1 and 3^((p-1)/2) = -1 mod p.
// Their product exceeds 2^155; even with 2^23 bins of height 2^63-1
// each row is < 2^149. The total mass squared may need 172 bits.
func Moduli() [modulusCount]uint64 {
	return [...]uint64{3238002689, 3489660929, 3892314113, 3942645761, 4194304001}
}

type digit struct {
	prime    uint64
	inverse  [modulusCount]uint64
	place    big.Int // product of preceding primes
	residues []uint32
}

func square(raw []byte, bound *big.Int) ([]digit, error) {
	n := len(raw) / 8
	length := 1 << bits.Len(uint(2*n-2))
	parts := make([]digit, modulusCount)
	product := big.NewInt(1)
	primes := Moduli()
	for i, prime := range primes {
		part := &parts[i]
		part.prime = prime
		part.place.Set(product)
		for j, previous := range primes[:i] {
			part.inverse[j] = radix2.Power(previous, prime-2, prime)
		}
		part.residues = make([]uint32, length)
		for j := range n {
			part.residues[j] = uint32(binary.LittleEndian.Uint64(raw[8*j:]) % prime)
		}
		if err := SquareMod(part.residues, n, prime); err != nil {
			return nil, err
		}
		product.Mul(product, new(big.Int).SetUint64(prime))
		if product.Cmp(bound) > 0 {
			return parts[:i+1], nil
		}
	}
	return nil, errors.New("insufficient CRT range for research array")
}

// Recover one nonnegative coefficient in mixed radix. At step j remove
// digit j and divide by its radix, all modulo part.prime. Ascending primes
// imply digits[j] < part.prime; reduce before the 32-by-32 multiply.
func row(parts []digit, k int, value, term *big.Int) {
	var digits [modulusCount]uint64
	value.SetUint64(0)
	for i := range parts {
		part := &parts[i]
		p := part.prime
		d := uint64(part.residues[k])
		for j := range i {
			d = (d + p - digits[j]) % p * part.inverse[j] % p
		}
		digits[i] = d
		term.SetUint64(d)
		term.Mul(term, &part.place)
		value.Add(value, term)
	}
}

func (out *Report) summarize(parts []digit, bound, mass *big.Int, observe func(*big.Int)) error {
	out.RowCount = 2*out.N - 1
	text, fixed := sha256.New(), sha256.New()
	var line [48]byte // <2^149 takes at most 45 decimal digits plus LF.
	var buf [16]byte
	var value, term, peak, total big.Int
	for k := range out.RowCount {
		row(parts, k, &value, &term)
		if value.Cmp(bound) > 0 {
			return fmt.Errorf("coefficient %d exceeds its bound", k)
		}
		if observe != nil {
			observe(&value)
		}
		total.Add(&total, &value)
		switch value.Cmp(&peak) {
		case 1:
			peak.Set(&value)
			out.FirstPeakIndex, out.PeakTies = k, 1
		case 0:
			out.PeakTies++
		}
		text.Write(append(value.Append(line[:0], 10), '\n'))
		if value.BitLen() > 128 {
			fixed = nil
		}
		if fixed != nil {
			value.FillBytes(buf[:])
			slices.Reverse(buf[:])
			fixed.Write(buf[:])
		}
	}
	if total.Cmp(new(big.Int).Mul(mass, mass)) != 0 {
		return errors.New("research coefficient mass mismatch")
	}
	out.Peak, out.RowSum = peak.String(), total.String()
	out.RowsSHA = hex.EncodeToString(text.Sum(nil))
	if fixed != nil {
		out.Rows128SHA = hex.EncodeToString(fixed.Sum(nil))
	}
	numerator := new(big.Int).Mul(&peak, big.NewInt(int64(2*out.N)))
	q := new(big.Rat).SetFrac(numerator, &total)
	out.QExact = q.String()
	out.QUpper = upper(q)
	return nil
}

// The maximum is at least the average over 2*n-1 rows, so Q > 1.
func upper(q *big.Rat) string {
	const places = 52
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(places), nil)
	var rem big.Int
	scale.Mul(scale, q.Num()).QuoRem(scale, q.Denom(), &rem)
	if rem.Sign() != 0 {
		scale.Add(scale, big.NewInt(1))
	}
	digits := scale.String()
	return digits[:len(digits)-places] + "." + digits[len(digits)-places:]
}

// SquareMod takes n reduced residues in a power-of-two buffer of length
// L >= 2*n-1. Callers choose a prime < 2^32 where 3^((p-1)/L) has order L.
func SquareMod(work []uint32, n int, prime uint64) error {
	clear(work[n:])
	radix2.Transform(work, prime, 3, false)
	for j, value := range work {
		work[j] = uint32(uint64(value) * uint64(value) % prime)
	}
	radix2.Transform(work, prime, 3, true)
	for _, value := range work[2*n-1:] {
		if value != 0 {
			return fmt.Errorf("nonzero convolution padding modulo %d", prime)
		}
	}
	return nil
}
