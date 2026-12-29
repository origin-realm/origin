// Copyright (c) 2018 MITgcm Developers and Contributors. See ../../LICENSE.MITgcm.
// Adapted from the double-precision FFTPACK routines in MITgcm 7a34ab66,
// pkg/zonal_filt/fftpack.F. Only the radix 2, 3 and 4 paths are needed.

package filter

import "github.com/origin-realm/origin/seshat/nearest"

type realFFT []fftStage

type fftStage struct {
	radix, groups, width int
	twiddles             []float64
}

func newRealFFT(n int) realFFT {
	if n < 2 || n%2 != 0 {
		panic("filter: zonal FFT requires an even longitude count")
	}
	// R8FFTI1 takes all radix 4 factors first but moves a radix 2 to
	// the front. Keep its stage ordering and literal for 2π.
	remaining := n
	var factors []int
	for remaining%4 == 0 {
		factors = append(factors, 4)
		remaining /= 4
	}
	if remaining%2 == 0 {
		factors = append([]int{2}, factors...)
		remaining /= 2
	}
	for remaining%3 == 0 {
		factors = append(factors, 3)
		remaining /= 3
	}
	if remaining != 1 {
		panic("filter: zonal FFT only supports longitude factors 2 and 3")
	}

	step := 6.28318530717959 / float64(n)
	stages := make(realFFT, 0, len(factors))
	groups := 1
	for _, radix := range factors {
		width := n / (groups * radix)
		twiddles := make([]float64, (radix-1)*width)
		for lane := 1; lane < radix; lane++ {
			laneStep := float64(lane*groups) * step
			for i := 2; i < width; i += 2 {
				sin, cos := nearest.Sincos(float64(i/2) * laneStep)
				base := (lane-1)*width + i - 2
				twiddles[base], twiddles[base+1] = cos, sin
			}
		}
		stages = append(stages, fftStage{radix, groups, width, twiddles})
		groups *= radix
	}
	return stages
}

func (fft realFFT) forward(row, scratch []float64) {
	in, out := row, scratch
	for j := len(fft) - 1; j >= 0; j-- {
		stage := fft[j]
		switch stage.radix {
		case 2:
			stage.forward2(in, out)
		case 3:
			stage.forward3(in, out)
		case 4:
			stage.forward4(in, out)
		}
		in, out = out, in
	}
	if len(fft)%2 != 0 {
		copy(row, in)
	}
}

func (fft realFFT) backward(row, scratch []float64) {
	in, out := row, scratch
	for _, stage := range fft {
		switch stage.radix {
		case 2:
			stage.backward2(in, out)
		case 3:
			stage.backward3(in, out)
		case 4:
			stage.backward4(in, out)
		}
		in, out = out, in
	}
	if len(fft)%2 != 0 {
		copy(row, in)
	}
}

// A forward stage transposes each group from [width,groups,radix] to
// [width,radix,groups] (first index contiguous). A backward stage reverses
// that transposition. i identifies the imaginary member of a real/imag pair.
func (s fftStage) forwardPair(lane, i int, re, im float64) (float64, float64) {
	start := (lane-1)*s.width + i - 2
	cos, sin := s.twiddles[start], s.twiddles[start+1]
	return float64(cos*re) + float64(sin*im), float64(cos*im) - float64(sin*re)
}

func (s fftStage) backwardPair(lane, i int, re, im float64) (float64, float64) {
	start := (lane-1)*s.width + i - 2
	cos, sin := s.twiddles[start], s.twiddles[start+1]
	return float64(cos*re) - float64(sin*im), float64(cos*im) + float64(sin*re)
}

func (s fftStage) forward2(in, out []float64) {
	w := s.width
	for g := range s.groups {
		x0, x1 := in[g*w:], in[(s.groups+g)*w:]
		y0, y1 := out[2*g*w:], out[(2*g+1)*w:]
		y0[0] = x0[0] + x1[0]
		y1[w-1] = x0[0] - x1[0]
		for i := 2; i < w; i += 2 {
			re, im := s.forwardPair(1, i, x1[i-1], x1[i])
			y0[i] = x0[i] + im
			y1[w-i] = im - x0[i]
			y0[i-1] = x0[i-1] + re
			y1[w-i-1] = x0[i-1] - re
		}
		if w%2 == 0 {
			y1[0] = -x1[w-1]
			y0[w-1] = x0[w-1]
		}
	}
}

func (s fftStage) backward2(in, out []float64) {
	w := s.width
	for g := range s.groups {
		x0, x1 := in[2*g*w:], in[(2*g+1)*w:]
		y0, y1 := out[g*w:], out[(s.groups+g)*w:]
		y0[0] = x0[0] + x1[w-1]
		y1[0] = x0[0] - x1[w-1]
		for i := 2; i < w; i += 2 {
			y0[i-1] = x0[i-1] + x1[w-i-1]
			re := x0[i-1] - x1[w-i-1]
			y0[i] = x0[i] - x1[w-i]
			im := x0[i] + x1[w-i]
			y1[i-1], y1[i] = s.backwardPair(1, i, re, im)
		}
		if w%2 == 0 {
			y0[w-1] = x0[w-1] + x0[w-1]
			y1[w-1] = -(x1[0] + x1[0])
		}
	}
}

const radix3Cos = -0.5
const radix3Sin = 0.866025403784439

func (s fftStage) forward3(in, out []float64) {
	w, groups := s.width, s.groups
	for g := range groups {
		x0, x1, x2 := in[g*w:], in[(groups+g)*w:], in[(2*groups+g)*w:]
		y0, y1, y2 := out[3*g*w:], out[(3*g+1)*w:], out[(3*g+2)*w:]
		sum := x1[0] + x2[0]
		y0[0] = x0[0] + sum
		y2[0] = radix3Sin * (x2[0] - x1[0])
		y1[w-1] = x0[0] + float64(radix3Cos*sum)
		for i := 2; i < w; i += 2 {
			r1, i1 := s.forwardPair(1, i, x1[i-1], x1[i])
			r2, i2 := s.forwardPair(2, i, x2[i-1], x2[i])
			sumR, sumI := r1+r2, i1+i2
			y0[i-1] = x0[i-1] + sumR
			y0[i] = x0[i] + sumI
			baseR := x0[i-1] + float64(radix3Cos*sumR)
			baseI := x0[i] + float64(radix3Cos*sumI)
			diffR := float64(radix3Sin * (i1 - i2))
			diffI := float64(radix3Sin * (r2 - r1))
			y2[i-1] = baseR + diffR
			y1[w-i-1] = baseR - diffR
			y2[i] = baseI + diffI
			y1[w-i] = diffI - baseI
		}
	}
}

func (s fftStage) backward3(in, out []float64) {
	w, groups := s.width, s.groups
	for g := range groups {
		x0, x1, x2 := in[3*g*w:], in[(3*g+1)*w:], in[(3*g+2)*w:]
		y0, y1, y2 := out[g*w:], out[(groups+g)*w:], out[(2*groups+g)*w:]
		sum := x1[w-1] + x1[w-1]
		base := x0[0] + float64(radix3Cos*sum)
		y0[0] = x0[0] + sum
		diff := float64(radix3Sin * (x2[0] + x2[0]))
		y1[0] = base - diff
		y2[0] = base + diff
		for i := 2; i < w; i += 2 {
			sumR := x2[i-1] + x1[w-i-1]
			baseR := x0[i-1] + float64(radix3Cos*sumR)
			y0[i-1] = x0[i-1] + sumR
			sumI := x2[i] - x1[w-i]
			baseI := x0[i] + float64(radix3Cos*sumI)
			y0[i] = x0[i] + sumI
			diffR := float64(radix3Sin * (x2[i] + x1[w-i]))
			diffI := float64(radix3Sin * (x2[i-1] - x1[w-i-1]))
			y1[i-1], y1[i] = s.backwardPair(1, i, baseR-diffR, baseI+diffI)
			y2[i-1], y2[i] = s.backwardPair(2, i, baseR+diffR, baseI-diffI)
		}
	}
}

func (s fftStage) forward4(in, out []float64) {
	w, groups := s.width, s.groups
	for g := range groups {
		x0, x1 := in[g*w:], in[(groups+g)*w:]
		x2, x3 := in[(2*groups+g)*w:], in[(3*groups+g)*w:]
		y0, y1 := out[4*g*w:], out[(4*g+1)*w:]
		y2, y3 := out[(4*g+2)*w:], out[(4*g+3)*w:]
		oddSum := x1[0] + x3[0]
		evenSum := x0[0] + x2[0]
		y0[0] = oddSum + evenSum
		y3[w-1] = evenSum - oddSum
		y1[w-1] = x0[0] - x2[0]
		y2[0] = x3[0] - x1[0]
		for i := 2; i < w; i += 2 {
			r1, i1 := s.forwardPair(1, i, x1[i-1], x1[i])
			r2, i2 := s.forwardPair(2, i, x2[i-1], x2[i])
			r3, i3 := s.forwardPair(3, i, x3[i-1], x3[i])
			oddSumR, oddDiffR := r1+r3, r3-r1
			oddSumI, oddDiffI := i1+i3, i1-i3
			evenSumI, evenDiffI := x0[i]+i2, x0[i]-i2
			evenSumR, evenDiffR := x0[i-1]+r2, x0[i-1]-r2
			y0[i-1] = oddSumR + evenSumR
			y3[w-i-1] = evenSumR - oddSumR
			y0[i] = oddSumI + evenSumI
			y3[w-i] = oddSumI - evenSumI
			y2[i-1] = oddDiffI + evenDiffR
			y1[w-i-1] = evenDiffR - oddDiffI
			y2[i] = oddDiffR + evenDiffI
			y1[w-i] = oddDiffR - evenDiffI
		}
		if w%2 == 0 {
			const halfSqrt2 = 0.7071067811865475
			im := float64(-halfSqrt2 * (x1[w-1] + x3[w-1]))
			re := float64(halfSqrt2 * (x1[w-1] - x3[w-1]))
			y0[w-1] = re + x0[w-1]
			y2[w-1] = x0[w-1] - re
			y1[0] = im - x2[w-1]
			y3[0] = im + x2[w-1]
		}
	}
}

func (s fftStage) backward4(in, out []float64) {
	w, groups := s.width, s.groups
	for g := range groups {
		x0, x1 := in[4*g*w:], in[(4*g+1)*w:]
		x2, x3 := in[(4*g+2)*w:], in[(4*g+3)*w:]
		y0, y1 := out[g*w:], out[(groups+g)*w:]
		y2, y3 := out[(2*groups+g)*w:], out[(3*groups+g)*w:]
		sum04, diff04 := x0[0]+x3[w-1], x0[0]-x3[w-1]
		sum1 := x1[w-1] + x1[w-1]
		sum2 := x2[0] + x2[0]
		y0[0] = sum04 + sum1
		y1[0] = diff04 - sum2
		y2[0] = sum04 - sum1
		y3[0] = diff04 + sum2
		for i := 2; i < w; i += 2 {
			diffI03, sumI03 := x0[i]-x3[w-i], x0[i]+x3[w-i]
			diffI21, sumI21 := x2[i]-x1[w-i], x2[i]+x1[w-i]
			diffR03, sumR03 := x0[i-1]-x3[w-i-1], x0[i-1]+x3[w-i-1]
			diffR21, sumR21 := x2[i-1]-x1[w-i-1], x2[i-1]+x1[w-i-1]
			y0[i-1] = sumR03 + sumR21
			y0[i] = diffI03 + diffI21
			y1[i-1], y1[i] = s.backwardPair(1, i, diffR03-sumI21, sumI03+diffR21)
			y2[i-1], y2[i] = s.backwardPair(2, i, sumR03-sumR21, diffI03-diffI21)
			y3[i-1], y3[i] = s.backwardPair(3, i, diffR03+sumI21, sumI03-diffR21)
		}
		if w%2 == 0 {
			const sqrt2 = 1.414213562373095
			sum13, diff13 := x1[0]+x3[0], x3[0]-x1[0]
			diff02, sum02 := x0[w-1]-x2[w-1], x0[w-1]+x2[w-1]
			y0[w-1] = sum02 + sum02
			y1[w-1] = sqrt2 * (diff02 - sum13)
			y2[w-1] = diff13 + diff13
			y3[w-1] = -sqrt2 * (diff02 + sum13)
		}
	}
}
