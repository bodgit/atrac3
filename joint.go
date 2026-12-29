// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

import "math"

const (
	separateLeft  = 0 // only the right channel matters
	separateRight = 1 // only the left channel matters
	jointMode     = 3
	quietJoint    = -3 // jointMode, but too quiet to matter
	flatWeight    = 7
	fadeSamples   = 8
)

// jointStereo turns left and right into a mid and a side channel, by band.
type jointStereo struct {
	mode          [numBands]int // of the next block
	code          [numBands]int // written in this frame
	weight        int           // of the next block
	weightWritten int           // written in this frame
	scale         float32       // of band 0's side channel
}

func newJointStereo() *jointStereo {
	j := &jointStereo{weight: flatWeight, weightWritten: flatWeight, scale: 1}

	for b := range j.mode {
		j.mode[b], j.code[b] = jointMode, jointMode
	}

	return j
}

// matrix returns the weights of the mid and side channels for a mode.
func matrix(mode int) (float32, float32) {
	switch mode {
	case separateLeft:
		return 0, 2
	case separateRight:
		return 2, 2
	case jointMode:
		return 1, 1
	default:
		return 0, 0
	}
}

// divisor returns what the decoder makes of the mid channel in a band without
// a side channel.
func divisor(code, mode int) float32 {
	left, right := float32(1), float32(1)

	if i := code & 7; i != flatWeight {
		left = float32(i) / 7
		right = float32(math.Sqrt(float64(2 - float32(left*left))))

		if code&8 != 0 {
			left, right = right, left
		}
	}

	switch mode {
	case jointMode:
		return left + right
	case separateRight:
		return 2 * left
	default:
		return 2 * right
	}
}

// loudness returns the sum of the magnitudes in x.
func loudness(x *[bandSize]float32) float32 {
	var sum float32

	for _, v := range x {
		sum += abs32(v)
	}

	return sum
}

func (j *jointStereo) chooseMode(b int, l, r float32) int {
	limitL, limitR := float32(19.6977), float32(19.6977)

	if b == 0 {
		limitL, limitR = 2304, 2304

		if j.code[b] == separateLeft {
			limitL = 96
		}

		if j.code[b] == separateRight {
			limitR = 96
		}
	}

	switch {
	case float32(limitL*l) < r:
		return separateLeft
	case float32(limitR*r) < l:
		return separateRight
	case l+r >= 1024:
		return jointMode
	default:
		return quietJoint
	}
}

// lookAhead returns where the gain detection of the side channel stops in band
// b, and how much louder a rise has to be.
func (j *jointStereo) lookAhead(b int) (int, float32) {
	switch mode := j.mode[b]; {
	case mode == quietJoint || abs(mode) != j.code[b]:
		return peaksPerBlock, 1.6
	case mode == jointMode:
		return 2 * peaksPerBlock, 2
	default:
		return 2 * peaksPerBlock, 1.6
	}
}

// process chooses the modes and weight of a block and mixes it. Only band 0
// has a side channel. The other bands of r keep the right channel, which isn't
// coded but counts in how loud the side channel is.
func (j *jointStereo) process(l, r *[numBands][bandSize]float32) {
	var sumL, sumR [numBands]float32

	totalL := 0.1 / 4.67968e9
	totalR := totalL

	for b := range numBands {
		sumL[b], sumR[b] = loudness(&l[b]), loudness(&r[b])

		j.code[b] = abs(j.mode[b])
		j.mode[b] = j.chooseMode(b, sumL[b], sumR[b])

		if b > 0 && abs(j.mode[b]) == jointMode {
			totalL = float64(16*totalL) + float64(sumL[b])
			totalR = float64(16*totalR) + float64(sumR[b])
		}
	}

	j.weightWritten = j.weight
	j.weight = max(int(math.RoundToEven(14*min(totalL, totalR)/(totalL+totalR))), 1)

	if totalL > totalR {
		j.weight += 8
	}

	j.mixLow(&l[0], &r[0], sumL[0], sumR[0])

	for b := 1; b < numBands; b++ {
		mode := abs(j.mode[b])
		now, before := divisor(j.weight, mode), divisor(j.weightWritten, mode)

		for i := range bandSize {
			d := now
			if i < fadeSamples {
				d += float32(fade(i) * (before - now))
			}

			l[b][i] = (l[b][i] + r[b][i]) / d
		}
	}
}

// fade returns how much of the previous block's setting is left at sample i.
func fade(i int) float32 {
	return float32(fadeSamples-i) / fadeSamples
}

// sideScale returns the scale of the side channel for a balance.
func sideScale(l, r float32) float32 {
	const strength = 1.6802721

	switch {
	case r > 3.94*l && 256*l > r:
		return float32(strength*(r-l)) / (r + l)
	case l > 3.94*r && 256*r > l:
		return float32(strength*(l-r)) / (l + r)
	case l > 0 && r > 0 && (l >= 256*r || r >= 256*l):
		return 5.0 / 3
	default:
		return 1
	}
}

func (j *jointStereo) mixLow(l, r *[bandSize]float32, sumL, sumR float32) {
	mode, last := abs(j.mode[0]), j.scale
	scale := float32(1)

	if mode == jointMode {
		scale = sideScale(sumL, sumR)
	}

	scale = min(max(scale, last-0.05), last+0.05)
	j.scale = scale

	mid, side := matrix(mode)
	oldMid, oldSide := matrix(j.code[0])

	for i := range bandSize {
		mu, nu := mid, float32(side*scale)

		if i < fadeSamples {
			mu += float32(fade(i) * (oldMid - mu))
			nu += float32(fade(i) * (float32(oldSide*last) - nu))
		}

		m := (l[i] + r[i]) / 2
		r[i] = (l[i] - float32(mu*m)) / nu
		l[i] = m
	}
}
