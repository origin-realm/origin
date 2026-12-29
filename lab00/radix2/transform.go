// Package radix2 provides the integer transform used by 0x00 and GENESIS.
// It has no file, contest, task or execution policy.
package radix2

import "math/bits"

// Transform operates in place on reduced residues. Callers supply a nonempty
// power-of-two length dividing prime-1, a prime below 2^32 and a generator
// whose (prime-1)/length power has exactly that order.
func Transform(values []uint32, prime, generator uint64, inverse bool) {
	// For x < 2^64 the estimated quotient can be low by at most one:
	// reciprocal / 2^64 differs from 1/prime by at most 2^-64.
	reciprocal := ^uint64(0) / prime
	reduce := func(x uint64) uint64 {
		quotient, _ := bits.Mul64(x, reciprocal)
		r := x - quotient*prime
		if r >= prime {
			r -= prime
		}
		return r
	}

	// Reorder by bit-reversed indices, then grow radix-two butterflies.
	for i, j := 1, 0; i < len(values); i++ {
		bit := len(values) >> 1
		for j&bit != 0 {
			j ^= bit
			bit >>= 1
		}
		j ^= bit
		if i < j {
			values[i], values[j] = values[j], values[i]
		}
	}
	// Every span at this stage uses the same powers. Generate each once,
	// in small contiguous strips rather than a table proportional to the input.
	var roots [256]uint32
	for span := 2; span <= len(values); span *= 2 {
		half := span / 2
		exponent := (prime - 1) / uint64(span)
		if inverse {
			exponent = prime - 1 - exponent
		}
		root := Power(generator, exponent, prime)
		weight := uint64(1)
		for block := 0; block < half; block += len(roots) {
			strip := roots[:min(half-block, len(roots))]
			for j := range strip {
				strip[j] = uint32(weight)
				weight = reduce(weight * root)
			}
			for offset := block; offset < len(values); offset += span {
				for k, w := range strip {
					j := offset + k
					a := uint64(values[j])
					b := reduce(uint64(values[j+half]) * uint64(w))
					left, right := a+b, a+prime-b
					if left >= prime {
						left -= prime
					}
					if right >= prime {
						right -= prime
					}
					values[j], values[j+half] = uint32(left), uint32(right)
				}
			}
		}
	}
	if inverse {
		scale := Power(uint64(len(values)), prime-2, prime)
		for i, value := range values {
			values[i] = uint32(reduce(uint64(value) * scale))
		}
	}
}

// Power computes base^exponent modulo a nonzero 32-bit modulus.
func Power(base, exponent, prime uint64) uint64 {
	// The base may be any representative, not just a reduced generator.
	// Both products below then fit in uint64 for every 32-bit modulus.
	base %= prime
	result := uint64(1) % prime
	for exponent != 0 {
		if exponent&1 != 0 {
			result = result * base % prime
		}
		base = base * base % prime
		exponent >>= 1
	}
	return result
}
