// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

import "math"

const (
	numBands     = 4
	bandSize     = FrameSamples / numBands
	numSubbands  = 32
	numGroups    = FrameSamples / groupSize
	groupSize    = 4
	numSelectors = 8
	maxScale     = 63
)

// The tables of the format come from FFmpeg (LGPL-2.1-or-later):
// libavcodec/atrac3data.h, copyright (c) 2006-2007 Maxim Poliakovski and
// Benjamin Larsson, and libavcodec/atrac.c, copyright (c) 2006-2013 Maxim
// Poliakovski and 2006-2008 Benjamin Larsson.
//
//nolint:gochecknoglobals
var (
	// huffmanLengths has the symbols and code lengths of selectors 1 to 7, in
	// the order of their codes.
	huffmanLengths = [numSelectors][][2]uint8{
		1: {
			{31, 1},
			{32, 3},
			{33, 3},
			{34, 4},
			{35, 4},
			{36, 5},
			{37, 5},
			{38, 5},
			{39, 5},
		},
		2: {
			{31, 1}, {32, 3}, {30, 3}, {33, 3}, {29, 3},
		},
		3: {
			{31, 1}, {32, 3}, {30, 3}, {33, 4}, {29, 4}, {34, 4}, {28, 4},
		},
		4: {
			{31, 1},
			{32, 3},
			{30, 3},
			{33, 4},
			{29, 4},
			{34, 5},
			{28, 5},
			{35, 5},
			{27, 5},
		},
		5: {
			{31, 2},
			{32, 3},
			{30, 3},
			{33, 4},
			{29, 4},
			{34, 4},
			{28, 4},
			{38, 4},
			{24, 4},
			{35, 5},
			{27, 5},
			{36, 6},
			{26, 6},
			{37, 6},
			{25, 6},
		},
		6: {
			{31, 3},
			{32, 4},
			{30, 4},
			{33, 4},
			{29, 4},
			{34, 4},
			{28, 4},
			{46, 4},
			{16, 4},
			{35, 5},
			{27, 5},
			{36, 5},
			{26, 5},
			{37, 5},
			{25, 5},
			{38, 6},
			{24, 6},
			{39, 6},
			{23, 6},
			{40, 6},
			{22, 6},
			{41, 6},
			{21, 6},
			{42, 7},
			{20, 7},
			{43, 7},
			{19, 7},
			{44, 7},
			{18, 7},
			{45, 7},
			{17, 7},
		},
		7: {
			{31, 3},
			{62, 4},
			{0, 4},
			{32, 5},
			{30, 5},
			{33, 5},
			{29, 5},
			{34, 5},
			{28, 5},
			{35, 5},
			{27, 5},
			{36, 5},
			{26, 5},
			{37, 6},
			{25, 6},
			{38, 6},
			{24, 6},
			{39, 6},
			{23, 6},
			{40, 6},
			{22, 6},
			{41, 6},
			{21, 6},
			{42, 6},
			{20, 6},
			{43, 6},
			{19, 6},
			{44, 6},
			{18, 6},
			{45, 7},
			{17, 7},
			{46, 7},
			{16, 7},
			{47, 7},
			{15, 7},
			{48, 7},
			{14, 7},
			{49, 7},
			{13, 7},
			{50, 7},
			{12, 7},
			{51, 7},
			{11, 7},
			{52, 8},
			{10, 8},
			{53, 8},
			{9, 8},
			{54, 8},
			{8, 8},
			{55, 8},
			{7, 8},
			{56, 8},
			{6, 8},
			{57, 8},
			{5, 8},
			{58, 8},
			{4, 8},
			{59, 8},
			{3, 8},
			{60, 8},
			{2, 8},
			{61, 8},
			{1, 8},
		},
	}

	// clcBits is the size of a constant length code by selector. For selector
	// 1 it holds two values.
	clcBits = [numSelectors]int{0, 4, 3, 3, 4, 4, 5, 6}

	// pairs has the pairs of values selector 1 codes together.
	pairs = [9][2]int{{0, 0}, {0, 1}, {0, -1}, {1, 0}, {-1, 0}, {1, 1}, {1, -1}, {-1, 1}, {-1, -1}}

	// invMaxQuant is the decoder's step by selector.
	invMaxQuant = [numSelectors]float32{0, 1 / 1.5, 1 / 2.5, 1 / 3.5, 1 / 4.5, 1 / 7.5, 1 / 15.5, 1 / 31.5}

	// maxValue is the largest value by selector.
	maxValue = [numSelectors]int{0, 1, 2, 3, 4, 7, 15, 31}

	// subbands has the first line of each subband.
	subbands = [numSubbands + 1]int{
		0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192,
		224, 256, 288, 320, 352, 384, 416, 448, 480, 512, 576, 640, 704, 768, 896, 1024,
	}

	qmfHalf = [qmfTaps / 2]float32{
		-0.00001461907, -0.00009205479, -0.000056157569, 0.00030117269,
		0.0002422519, -0.00085293897, -0.0005205574, 0.0020340169,
		0.00078333891, -0.0042153862, -0.00075614988, 0.0078402944,
		-0.000061169922, -0.01344162, 0.0024626821, 0.021736089,
		-0.007801671, -0.034090221, 0.01880949, 0.054326009,
		-0.043596379, -0.099384367, 0.13207909, 0.46424159,
	}
)

// Tables made from the ones above.
//
//nolint:gochecknoglobals
var (
	qmfWindow   = makeQMFWindow()
	scales      = makeScales()
	huffman     = makeHuffman()
	pairSymbols = makePairSymbols()
)

// The tuning of the encoder: the values its decisions use.
//
//nolint:gochecknoglobals
var (
	// quietSum has, by subband, the sum of group scales under which a subband
	// counts as silent.
	quietSum = [numSubbands]int{
		7, 5, 5, 4, 4, 4, 4, 3, 3, 3, 3, 4, 5, 5, 5, 6,
		6, 7, 7, 8, 10, 13, 17, 22, 28, 35, 49, 74, 109, 155, 250, 441,
	}

	// lineCost is the estimated cost of a line by selector, in tenths of a bit.
	lineCost = [numSelectors]int{100, 15, 20, 25, 29, 35, 45, 55}

	// quietRebate is the rebate for a quiet group by selector, in tenths of a
	// bit.
	quietRebate = [numSelectors]int{6, 40, 40, 60, 76, 60, 60, 100}

	// quietMargin is how far under the scale of its subband a group counts as
	// quiet, by selector.
	quietMargin = [numSelectors]int{55, 3, 5, 7, 9, 12, 15, 18}

	// tonalMargin is by width of the subband (up to 16, 32, 64 and 128 lines)
	// and selector, or column 0 for a small allocation.
	tonalMargin = [4][numSelectors]int{
		{11, 9, 9, 9, 9, 9, 10, 13},
		{9, 8, 8, 8, 8, 9, 10, 13},
		{8, 7, 7, 7, 8, 9, 10, 13},
		{7, 7, 7, 7, 8, 9, 9, 9},
	}

	// tonalCut is how much a subband's allocation is cut for each scale step
	// its tonal components took.
	tonalCut = [5]int{225, 266, 307, 317, 1024}
)

func makeQMFWindow() [qmfTaps]float32 {
	var window [qmfTaps]float32

	for i, v := range qmfHalf {
		window[i], window[qmfTaps-1-i] = v, v
	}

	return window
}

func makeScales() [maxScale + 1]float32 {
	var scales [maxScale + 1]float32

	for i := range scales {
		scales[i] = float32(math.Pow(2, float64(i-15)/3))
	}

	return scales
}

// huffmanCode is a code and its length in bits, 0 if there is no such code.
type huffmanCode struct {
	code uint16
	bits uint8
}

// symbolZero is the symbol of the value 0.
const symbolZero = 31

func makeHuffman() [numSelectors][64]huffmanCode {
	var codes [numSelectors][64]huffmanCode

	for sel, lengths := range huffmanLengths {
		next := 0 // left-aligned in 16 bits

		for _, l := range lengths {
			codes[sel][l[0]] = huffmanCode{code: uint16(next >> (16 - l[1])), bits: l[1]} //nolint:gosec
			next += 1 << (16 - l[1])
		}
	}

	return codes
}

func makePairSymbols() [3][3]int {
	var symbols [3][3]int

	for i, p := range pairs {
		symbols[p[0]+1][p[1]+1] = i
	}

	return symbols
}

func subbandWidth(s int) int {
	return subbands[s+1] - subbands[s]
}
