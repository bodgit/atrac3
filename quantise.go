// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

import "math"

// scaleIndex returns the smallest scale over v, or the largest there is.
func scaleIndex(v float32) int {
	if !(v >= scales[0]) {
		return 0
	}

	i := clamp(int(math.Floor(3*math.Log2(float64(v))))+16, 1, maxScale)

	for i > 0 && scales[i-1] > v {
		i--
	}

	for i < maxScale && scales[i] <= v {
		i++
	}

	return i
}

func clamp(v, lo, hi int) int {
	return max(lo, min(v, hi))
}

// floorDiv divides, rounding down.
func floorDiv(a, b int) int {
	if a >= 0 {
		return a / b
	}

	return -((-a + b - 1) / b)
}

func abs(v int) int {
	return max(v, -v)
}

func abs32(v float32) float32 {
	return math.Float32frombits(math.Float32bits(v) &^ (1 << 31))
}

// peak returns the largest magnitude in x.
func peak(x []float32) float32 {
	var m float32

	for _, v := range x {
		m = max(m, abs32(v))
	}

	return m
}

// largest returns the largest value in x.
func largest(x []float32) float32 {
	m := x[0]

	for _, v := range x[1:] {
		m = max(m, v)
	}

	return m
}

// quantise rounds x to the nearest value of a selector, ties to even.
func quantise(x float32, sel, sf int) int {
	limit := maxValue[sel]
	v := float32(x*(float32(limit)+0.5)) / scales[sf]

	return clamp(int(math.RoundToEven(float64(v))), -limit, limit)
}

func dequantise(m, sel, sf int) float32 {
	return float32(float32(m) * float32(scales[sf]*invMaxQuant[sel]))
}

// valueCode returns the variable length code of a value, or for selector 1 of a
// pair of values.
func valueCode(sel int, m []int) huffmanCode {
	if sel == 1 {
		return huffman[1][symbolZero+pairSymbols[m[0]+1][m[1]+1]]
	}

	return huffman[sel][symbolZero+m[0]]
}

// valueStep is the number of values in a code.
func valueStep(sel int) int {
	if sel == 1 {
		return 2
	}

	return 1
}

// valueBits returns the size of the values m in bits.
func valueBits(sel int, constant bool, m []int) int {
	step := valueStep(sel)

	if constant {
		return len(m) / step * clcBits[sel]
	}

	bits := 0

	for i := 0; i < len(m); i += step {
		bits += int(valueCode(sel, m[i:]).bits)
	}

	return bits
}

func (w *bitWriter) putValues(sel int, constant bool, m []int) {
	for i := 0; i < len(m); i += valueStep(sel) {
		switch {
		case !constant:
			c := valueCode(sel, m[i:])
			w.put(int(c.code), int(c.bits))
		case sel == 1:
			w.put(m[i]&3<<2|m[i+1]&3, clcBits[sel])
		default:
			w.put(m[i], clcBits[sel])
		}
	}
}
