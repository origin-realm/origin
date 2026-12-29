// Copyright (c) 2018 MITgcm Developers and Contributors. See ../../LICENSE.MITgcm.

// Package filter implements the all-atmosphere Shapiro and zonal filters of
// MITgcm 7a34ab66's hs94.128x64x5 configuration.
package filter

import (
	"math"

	"github.com/origin-realm/origin/seshat/nearest"
)

const (
	shapiroPasses = 4
	shapiroTau    = 5400
	zonalLatitude = 45
)

// Filters owns reusable workspace for one grid. It is not safe for concurrent use.
type Filters struct {
	nx, ny, nz            int
	dt                    float64
	centerAmp, southAmp   [][]float64
	fft                   realFFT
	fftWork               []float64
	tmpA, tmpB, div, curl []float64
}

// New prepares the fixed HS94 filters. Latitudes are in degrees; only the
// first ny entries of each latitude slice are needed. dt is the shared
// momentum and tracer timestep in seconds.
func New(nx, ny, nz int, dt float64, centerLat, southLat []float64) *Filters {
	if ny < 2 || nz < 1 || len(centerLat) < ny || len(southLat) < ny {
		panic("filter: inconsistent HS94 grid")
	}
	plane := nx * ny
	return &Filters{
		nx: nx, ny: ny, nz: nz, dt: dt,
		fft:       newRealFFT(nx),
		fftWork:   make([]float64, nx),
		centerAmp: zonalAmplitudes(nx, centerLat[:ny]),
		southAmp:  zonalAmplitudes(nx, southLat[:ny]),
		tmpA:      make([]float64, plane),
		tmpB:      make([]float64, plane+nx),
		div:       make([]float64, plane),
		curl:      make([]float64, plane+nx),
	}
}

// Momentum applies Shapiro then zonal filtering to pressure-adjusted velocity.
// U and V store longitude fastest, then latitude, then vertical level, at
// western and southern faces respectively. A V level always stores its south
// polar row. The north polar row may be omitted or stored explicitly.
func (f *Filters) Momentum(u, v []float64) {
	plane := f.nx * f.ny
	vPlane := plane
	if len(v) == (plane+f.nx)*f.nz {
		vPlane += f.nx
	}
	if len(u) != plane*f.nz || len(v) != vPlane*f.nz {
		panic("filter: inconsistent velocity lengths")
	}
	for k := range f.nz {
		uLevel := u[k*plane : (k+1)*plane]
		vLevel := v[k*vPlane : (k+1)*vPlane]
		f.shapiroMomentum(uLevel, vLevel[:plane])
		f.zonal(uLevel, f.centerAmp)
		f.zonal(vLevel[f.nx:plane], f.southAmp[1:])
		clear(vLevel[plane:])
	}
}

// Tracer applies Shapiro then zonal filtering to updated cell-center potential
// temperature (longitude fastest, then latitude, then vertical level).
func (f *Filters) Tracer(theta []float64) {
	plane := f.nx * f.ny
	if len(theta) != plane*f.nz {
		panic("filter: inconsistent tracer length")
	}
	for k := range f.nz {
		level := theta[k*plane : (k+1)*plane]
		f.shapiroTracer(level)
		f.zonal(level, f.centerAmp)
	}
}

// Shap_funct=2 and nShapUVPhys=0: apply the computational divergence
// and vorticity operators before taking their differences. A componentwise
// Laplacian would change both the arithmetic order and the polar mask.
func (f *Filters) shapiroMomentum(u, v []float64) {
	nx := f.nx
	copy(f.tmpA, u)
	copy(f.tmpB, v)
	clear(f.tmpB[:nx])
	for range shapiroPasses {
		for row := 0; row < len(u); row += nx {
			for i := range nx {
				p := row + i
				east := row + (i+1)%nx
				f.div[p] = (f.tmpA[east] - f.tmpA[p]) + (f.tmpB[p+nx] - f.tmpB[p])
			}
		}
		// Vorticity is masked at both poles, as in shap_filt_computvort.F.
		for row := nx; row < len(u); row += nx {
			for i := range nx {
				p := row + i
				west := row + (i+nx-1)%nx
				f.curl[p] = (f.tmpB[p] - f.tmpB[west]) - (f.tmpA[p] - f.tmpA[p-nx])
			}
		}
		for row := 0; row < len(u); row += nx {
			for i := range nx {
				p := row + i
				west := row + (i+nx-1)%nx
				f.tmpA[p] = -0.125 * ((f.div[p] - f.div[west]) - (f.curl[p+nx] - f.curl[p]))
			}
		}
		for row := nx; row < len(u); row += nx {
			for i := range nx {
				p := row + i
				east := row + (i+1)%nx
				f.tmpB[p] = -0.125 * ((f.div[p] - f.div[p-nx]) + (f.curl[east] - f.curl[p]))
			}
		}
	}
	f.applyShapiro(u, f.tmpA)
	clear(v[:nx])
	f.applyShapiro(v[nx:], f.tmpB[nx:])
}

// Shap_funct=2 and nShapTrPhys=0: take differences of the two masked
// face gradients. The southern and northern gradients are zero.
func (f *Filters) shapiroTracer(theta []float64) {
	nx := f.nx
	copy(f.tmpA, theta)
	for range shapiroPasses {
		for row := 0; row < len(theta); row += nx {
			for i := range nx {
				p := row + i
				west := row + (i+nx-1)%nx
				f.div[p] = f.tmpA[p] - f.tmpA[west]
			}
		}
		for p := nx; p < len(theta); p++ {
			f.curl[p] = f.tmpA[p] - f.tmpA[p-nx]
		}
		for row := 0; row < len(theta); row += nx {
			for i := range nx {
				p := row + i
				east := row + (i+1)%nx
				laplacian := (f.div[east] - f.div[p]) + (f.curl[p+nx] - f.curl[p])
				f.tmpA[p] = -0.125 * laplacian
			}
		}
	}
	f.applyShapiro(theta, f.tmpA)
}

func (f *Filters) applyShapiro(field, filtered []float64) {
	for p := range field {
		field[p] -= (filtered[p] * f.dt) / shapiroTau
	}
}

// Each latitude's coefficients use FFTPACK's packed real layout: mean,
// (real, imaginary) mode pairs, and the real Nyquist (2*dx) mode.
func zonalAmplitudes(nx int, latitudes []float64) [][]float64 {
	const degToRad = float64(math.Pi) / 180
	refCos := nearest.Cos(zonalLatitude * degToRad)
	modeSinSquared := make([]float64, nx/2+1)
	for mode := 1; mode <= nx/2; mode++ {
		modeSin := nearest.Sin((float64(math.Pi) * float64(mode)) / float64(nx))
		modeSinSquared[mode] = modeSin * modeSin
	}
	amp := make([][]float64, len(latitudes))
	for j, lat := range latitudes {
		lat = math.Abs(lat)
		if lat < zonalLatitude {
			continue
		}
		ratio := nearest.Cos(lat*degToRad) / refCos
		latFactor := ratio * ratio
		row := make([]float64, nx)
		row[0] = 1
		for mode := 1; mode < nx/2; mode++ {
			factor := min(1, latFactor/modeSinSquared[mode])
			row[2*mode-1], row[2*mode] = factor, factor
		}
		// mode2dx=0: damp, rather than delete, the Nyquist mode.
		row[nx-1] = min(1, latFactor/modeSinSquared[nx/2])
		amp[j] = row
	}
	return amp
}

func (f *Filters) zonal(field []float64, amps [][]float64) {
	for j, amp := range amps {
		if amp == nil {
			continue
		}
		row := field[j*f.nx : (j+1)*f.nx]
		// The active rows are fully wet (or the closed V row, skipped by
		// Momentum). Preserve the original presmooth/postsmooth mean.
		mean := 0.0
		for _, value := range row {
			mean += value
		}
		mean /= float64(f.nx)
		for i := range row {
			row[i] -= mean
		}
		f.fft.forward(row, f.fftWork)
		for i := range row {
			row[i] = (row[i] * amp[i]) / float64(f.nx)
		}
		f.fft.backward(row, f.fftWork)
		for i := range row {
			row[i] += mean
		}
	}
}
