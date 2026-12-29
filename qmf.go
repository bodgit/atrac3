// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

const (
	qmfTaps    = 48
	qmfHistory = qmfTaps - 2
)

// qmfSplit is one split of the filter bank, with the input it keeps for next
// time.
type qmfSplit struct {
	hist [qmfHistory]float32
}

// split divides in into its low and high halves, at half the rate.
func (q *qmfSplit) split(in, lo, hi []float32) {
	var x [qmfHistory + FrameSamples]float32

	copy(x[:], q.hist[:])
	copy(x[qmfHistory:], in)

	for k := range len(in) / 2 {
		var even, odd float32

		taps := x[2*k:][:qmfTaps]

		for j := 0; j < qmfTaps; j += 2 {
			even += float32(qmfWindow[j] * taps[j])
			odd += float32(qmfWindow[j+1] * taps[j+1]) //nolint:gosec
		}

		lo[k], hi[k] = even+odd, odd-even
	}

	copy(q.hist[:], x[len(in):])
}

// qmfBank splits a frame into four bands, lowest first.
type qmfBank struct {
	first, low, high qmfSplit
}

func (q *qmfBank) analyse(in *[FrameSamples]float32, bands *[numBands][bandSize]float32) {
	var lo, hi [FrameSamples / 2]float32

	q.first.split(in[:], lo[:], hi[:])
	q.low.split(lo[:], bands[0][:], bands[1][:])
	q.high.split(hi[:], bands[3][:], bands[2][:])
}
