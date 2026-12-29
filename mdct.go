// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

import "math"

const (
	mdctSize = bandSize
	mdctHalf = mdctSize / 2
)

// mdct transforms 512 samples to 256 coefficients. The basis is
// cos(pi/n (j + 1/2 + n/2)(k + 1/2)).
type mdct struct {
	twRe, twIm   [mdctHalf]float64
	fftRe, fftIm [mdctHalf / 2]float64
	rev          [mdctHalf]uint8
	window       [2 * mdctSize]float32
}

func newMDCT() *mdct {
	m := new(mdct)

	for i := range m.twRe {
		angle := math.Pi * float64(8*i+1) / (8 * mdctSize)
		m.twRe[i], m.twIm[i] = math.Cos(angle), -math.Sin(angle)

		for b := 1; b < mdctHalf; b <<= 1 {
			m.rev[i] <<= 1
			if i&b != 0 {
				m.rev[i] |= 1
			}
		}
	}

	for i := range m.fftRe {
		angle := 4 * math.Pi * float64(i) / mdctSize
		m.fftRe[i], m.fftIm[i] = math.Cos(angle), -math.Sin(angle)
	}

	for i := range m.window {
		s := math.Sin(math.Pi * (float64(i) + 0.5) / (2 * mdctSize))
		m.window[i] = float32(s * s)
	}

	return m
}

// mul multiplies two complex numbers. The conversions stop the compiler fusing
// the operations, which would make the output depend on the processor.
func mul(aRe, aIm, bRe, bIm float64) (float64, float64) {
	return float64(aRe*bRe) - float64(aIm*bIm), float64(aRe*bIm) + float64(aIm*bRe)
}

// dct4 sets u[k] to the sum of u[i] cos(pi/n (i + 1/2)(k + 1/2)), using a
// complex FFT of n / 2 points between two rotations.
func (m *mdct) dct4(u *[mdctSize]float64) {
	var re, im [mdctHalf]float64

	for i := range mdctHalf {
		r := m.rev[i]
		re[r], im[r] = mul(u[2*i], u[mdctSize-1-2*i], m.twRe[i], m.twIm[i])
	}

	for size := 1; size < mdctHalf; size <<= 1 {
		for i := 0; i < mdctHalf; i += 2 * size {
			for j, w := 0, 0; j < size; j, w = j+1, w+mdctHalf/(2*size) {
				p, q := i+j, i+j+size
				tr, ti := mul(re[q], im[q], m.fftRe[w], m.fftIm[w])

				re[q], im[q] = re[p]-tr, im[p]-ti
				re[p] += tr
				im[p] += ti
			}
		}
	}

	for k := range mdctHalf {
		a, b := mul(re[k], im[k], m.twRe[k], m.twIm[k])
		u[2*k], u[mdctSize-1-2*k] = a, -b
	}
}

// forward windows and transforms in. The symmetries of the basis fold the 2n
// samples to the n that a DCT-IV takes.
func (m *mdct) forward(in *[2 * mdctSize]float32, out *[bandSize]float32) {
	var (
		x [2 * mdctSize]float64
		u [mdctSize]float64
	)

	for i := range x {
		x[i] = float64(in[i]) * float64(m.window[i])
	}

	for i := range mdctHalf {
		u[i] = -x[3*mdctHalf-1-i] - x[3*mdctHalf+i]
		u[mdctHalf+i] = x[i] - x[mdctSize-1-i]
	}

	m.dct4(&u)

	for k := range out {
		out[k] = float32(u[k] * (1.0 / 128))
	}
}
