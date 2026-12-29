package drymass

import (
	"encoding/binary"
	"fmt"
	"math"
	"math/big"
)

// TransportCheckpointBodyBounds reports the size range of a checkpoint body
// for a validated public grid and a positive session carry limit.
func TransportCheckpointBodyBounds(cells, rows int, wet bool, carryBits int) (minimum, maximum int) {
	minimum = 8*rows + 8 + 16 + 8*cells
	maximum = minimum
	if wet {
		minimum += 16 + (8+4)*cells
		maximum = minimum + 2*((carryBits+7)/8)*cells
	}
	return minimum, maximum
}

// AppendTransportCheckpointBody appends the closed ledger state. It writes
// fractional carry as reduced, unsigned numerator and denominator magnitudes,
// without changing the ledger's internal representation.
func (l *Ledger) AppendTransportCheckpointBody(dst []byte) []byte {
	for _, area := range l.area {
		dst = binary.BigEndian.AppendUint64(dst, math.Float64bits(area))
	}
	dst = binary.BigEndian.AppendUint64(dst, l.checks)
	dst = appendCheckpointStocks(dst, l.stocks, l.total)
	if l.vapor == nil {
		return dst
	}

	var vaporTotal amount
	for _, kg := range l.vapor.kg {
		vaporTotal = vaporTotal.add(units(kg))
	}
	dst = appendCheckpointStocks(dst, l.vapor.kg, vaporTotal)
	var divisor, numerator, denominator big.Int
	for i := range l.vapor.carry {
		carry := &l.vapor.carry[i]
		if carry.numerator.Sign() == 0 {
			dst = append(dst, 0, 0, 0, 0)
			continue
		}
		divisor.GCD(nil, nil, &carry.numerator, &carry.denominator)
		numerator.Quo(&carry.numerator, &divisor)
		denominator.Quo(&carry.denominator, &divisor)
		numBytes := (numerator.BitLen() + 7) / 8
		denBytes := (denominator.BitLen() + 7) / 8
		dst = binary.BigEndian.AppendUint16(dst, uint16(numBytes))
		dst = binary.BigEndian.AppendUint16(dst, uint16(denBytes))
		start := len(dst)
		dst = append(dst, make([]byte, numBytes+denBytes)...)
		numerator.FillBytes(dst[start : start+numBytes])
		denominator.FillBytes(dst[start+numBytes:])
	}
	return dst
}

func appendCheckpointStocks(dst []byte, stocks []int64, total amount) []byte {
	dst = binary.BigEndian.AppendUint64(dst, uint64(total.hi))
	dst = binary.BigEndian.AppendUint64(dst, total.lo)
	for _, kg := range stocks {
		dst = binary.BigEndian.AppendUint64(dst, uint64(kg))
	}
	return dst
}

// OpenTransportCheckpointBody builds an independent ledger from a checkpoint
// body. The public caller supplies a validated, bounded grid and carry limit;
// the body does not retain or reconstruct the original pressure input.
func OpenTransportCheckpointBody(body []byte, nx, ny, nz int, wet bool, carryBits int) (*Ledger, error) {
	columns := nx * ny
	cells := columns * nz
	minimum, maximum := TransportCheckpointBodyBounds(cells, ny, wet, carryBits)
	if len(body) < minimum || len(body) > maximum {
		return nil, fmt.Errorf("transport checkpoint: invalid ledger size")
	}

	area := make([]float64, ny)
	for row := range area {
		area[row] = math.Float64frombits(binary.BigEndian.Uint64(body))
		body = body[8:]
		if !(area[row] > 0) || math.IsInf(area[row], 0) {
			return nil, fmt.Errorf("transport checkpoint: invalid area at row %d", row)
		}
	}
	l := newLedgerLayout(nx, ny, nz, area)
	l.checks = binary.BigEndian.Uint64(body)
	var err error
	body, l.total, err = readCheckpointStocks(body[8:], l.stocks, wet || l.checks == 0)
	if err != nil {
		return nil, fmt.Errorf("transport checkpoint: dry inventory: %w", err)
	}
	// Dry-only cells may empty, but every cell starts with at least 1 kg.
	if l.total.sub(units(int64(cells))).hi < 0 {
		return nil, fmt.Errorf("transport checkpoint: dry total is below the opening minimum of %d kg", cells)
	}
	if wet {
		vapor := make([]int64, cells)
		body, _, err = readCheckpointStocks(body, vapor, false)
		if err != nil {
			return nil, fmt.Errorf("transport checkpoint: vapor inventory: %w", err)
		}
		if err := l.SetVapor(vapor); err != nil {
			return nil, err
		}
		body, err = l.readCheckpointCarry(body, carryBits)
		if err != nil {
			return nil, err
		}
	}
	if len(body) != 0 {
		return nil, fmt.Errorf("transport checkpoint: trailing ledger data")
	}

	yFace := cells
	for layer := range nz {
		for row := range ny {
			first := layer*columns + row*nx
			west := first + nx - 1
			for cell := first; cell < first+nx; cell++ {
				yFace = l.addCellFaces(cell, west, row, layer, yFace)
				west = cell
			}
		}
	}
	return l, nil
}

func readCheckpointStocks(src []byte, stocks []int64, positive bool) ([]byte, amount, error) {
	total := amount{
		hi: int64(binary.BigEndian.Uint64(src)),
		lo: binary.BigEndian.Uint64(src[8:]),
	}
	src = src[16:]
	var sum amount
	for cell := range stocks {
		kg := int64(binary.BigEndian.Uint64(src))
		if kg < 0 || (positive && kg == 0) {
			return nil, amount{}, fmt.Errorf("invalid stock %d kg at cell %d", kg, cell)
		}
		stocks[cell] = kg
		sum = sum.add(units(kg))
		src = src[8:]
	}
	if sum != total {
		return nil, amount{}, fmt.Errorf("stock sum %s kg differs from recorded %s kg", sum, total)
	}
	return src, total, nil
}

func (l *Ledger) readCheckpointCarry(src []byte, carryBits int) ([]byte, error) {
	maxBytes := (carryBits + 7) / 8
	var divisor big.Int
	one := big.NewInt(1)
	for cell := range l.vapor.carry {
		if len(src) < 4 {
			return nil, fmt.Errorf("transport checkpoint: truncated vapor carry at cell %d", cell)
		}
		numBytes := int(binary.BigEndian.Uint16(src))
		denBytes := int(binary.BigEndian.Uint16(src[2:]))
		src = src[4:]
		if numBytes == 0 && denBytes == 0 {
			continue
		}
		if numBytes == 0 || denBytes == 0 || numBytes > maxBytes || denBytes > maxBytes ||
			numBytes+denBytes > len(src) {
			return nil, fmt.Errorf("transport checkpoint: invalid vapor carry size at cell %d", cell)
		}
		if l.checks == 0 || src[0] == 0 || src[numBytes] == 0 {
			return nil, fmt.Errorf("transport checkpoint: noncanonical vapor carry at cell %d", cell)
		}
		carry := &l.vapor.carry[cell]
		carry.numerator.SetBytes(src[:numBytes])
		carry.denominator.SetBytes(src[numBytes : numBytes+denBytes])
		src = src[numBytes+denBytes:]
		if carry.denominator.BitLen() > carryBits || carry.numerator.Cmp(&carry.denominator) >= 0 {
			return nil, fmt.Errorf("transport checkpoint: out-of-range vapor carry at cell %d", cell)
		}
		divisor.GCD(nil, nil, &carry.numerator, &carry.denominator)
		if divisor.Cmp(one) != 0 {
			return nil, fmt.Errorf("transport checkpoint: unreduced vapor carry at cell %d", cell)
		}
	}
	return src, nil
}
