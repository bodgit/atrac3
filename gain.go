// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

import (
	"math"
	"slices"
)

const (
	peaksPerBlock = 32
	peakSize      = bandSize / peaksPerBlock
	maxLevel      = 15
	fullScale     = 16384
	quietest      = 4
	audible       = 10
	fallFactor    = float32(1.85)
)

type peaks [peaksPerBlock]float32

// makePeaks returns the peak of every 8 samples of a block.
func makePeaks(x *[bandSize]float32) peaks {
	var p peaks

	for i := range p {
		p[i] = peak(x[peakSize*i:][:peakSize])
	}

	return p
}

// join returns the peaks of two blocks in a row.
func join(a, b *peaks) *[2 * peaksPerBlock]float32 {
	var p [2 * peaksPerBlock]float32

	copy(p[:], a[:])
	copy(p[peaksPerBlock:], b[:])

	return &p
}

// curve returns the encoder's gain for each sample, the inverse of the
// decoder's.
func (g *gainPoints) curve(out *[bandSize]float32) {
	t := 0

	for p := range g.n {
		level, next := g.lev[p], unityLevel
		if p+1 < g.n {
			next = g.lev[p+1]
		}

		for ; t <= peakSize*g.loc[p]; t++ {
			out[t] = power(level - unityLevel)
		}

		for j := 1; j < peakSize; j, t = j+1, t+1 {
			out[t] = float32(math.Exp2(float64(level-unityLevel) + float64(float64(j*(next-level))/peakSize)))
		}
	}

	for ; t < bandSize; t++ {
		out[t] = 1
	}
}

// first returns the gain the block starts at.
func (g *gainPoints) first() float32 {
	if g.n == 0 {
		return 1
	}

	return power(g.lev[0] - unityLevel)
}

// power returns 2 to the power of e.
func power(e int) float32 {
	return float32(math.Ldexp(1, e))
}

// steps counts how often v doubles from ref, rounded to nearest.
func steps(v, ref float32) int {
	return int(math.Floor(math.Log2(math.Sqrt2 * float64(v) / float64(ref))))
}

// point is a step of the gain, up or down.
type point struct {
	loc, step int
}

// quickDetector finds the gain points of a band for the lower bitrates.
type quickDetector struct {
	p      *[2 * peaksPerBlock]float32 // peaks of this block and the next
	prev   *peaks                      // peaks of the previous block
	end    int                         // where the look-ahead stops
	factor float32                     // how much louder a rise has to be
}

func (d *quickDetector) detect() gainPoints {
	falls, budget := d.falls()
	points := d.rises(falls, budget)

	slices.Reverse(falls)
	points = append(points, falls...)

	g := gainPoints{n: len(points)}
	level := unityLevel

	for i, p := range slices.Backward(points) {
		level += p.step
		g.loc[i], g.lev[i] = p.loc, clamp(level, 0, maxLevel)
	}

	return g
}

// falls returns up to two falls, last first, and what is left of their budget.
func (d *quickDetector) falls() ([]point, int) {
	var c [9]float32

	c[0] = largest(d.prev[28:])
	for b := 1; b <= 8; b++ {
		c[b] = largest(d.p[4*b-4 : 4*b])
	}

	ref := max(c[8], quietest)
	for _, v := range d.p[peaksPerBlock:d.end] {
		ref = max(ref, v)
	}

	thr := fallFactor * ref
	budget := 4

	var falls []point

	for b := 8; b >= 0 && budget > 0 && len(falls) < 2; b-- {
		if c[b] < ref {
			continue
		}

		if c[b] > audible && c[b] > thr {
			step := min(steps(c[b], ref), budget)
			falls = append(falls, point{loc: d.fallAt(b, thr), step: -step})
			budget -= step
		}

		ref = c[b]
		thr = fallFactor * ref
	}

	return falls, budget
}

// fallAt returns where a fall after quarter b is.
func (d *quickDetector) fallAt(b int, thr float32) int {
	if b == 0 || d.p[4*b] >= thr || d.p[4*b-1] >= thr {
		return 4 * b
	}

	if d.p[4*b-2] < thr {
		return 4*b - 2
	}

	return 4*b - 1
}

// rises returns the rises before the first fall.
func (d *quickDetector) rises(falls []point, budget int) []point {
	end := peaksPerBlock
	if len(falls) > 0 {
		end = falls[len(falls)-1].loc
	}

	loudest := max(quietest, largest(d.prev[:]))
	allowed := 4 - int(math.Floor(math.Log2(float64(loudest)/(fullScale*math.Sqrt2))))
	allowed = min(allowed, maxLevel) - budget
	ref := max(loudest, d.p[0])
	limit := d.factor * ref

	var rises []point

	for i := 0; i < end && len(rises)+len(falls) < maxPoints && allowed > 0; i++ {
		v := d.p[i+1]
		if v < ref {
			continue
		}

		if v > audible && v > limit {
			rises, allowed = addRise(rises, point{loc: i, step: steps(v, ref)}, allowed)
		}

		ref = v
		limit = d.factor * v
	}

	return rises
}

// addRise adds a rise, joined to the last one if that is right before it and
// isn't larger. It returns the steps still allowed as well.
func addRise(rises []point, p point, allowed int) ([]point, int) {
	if n := len(rises) - 1; n >= 0 && rises[n].loc == p.loc-1 && rises[n].step <= p.step {
		p.step += rises[n].step
		allowed += rises[n].step
		rises = rises[:n]
	}

	p.step = min(p.step, allowed)

	return append(rises, p), allowed - p.step
}

// candidate is a possible gain step, and how large the change is.
type candidate struct {
	point

	ratio float32
	kept  bool
}

// share gives the candidates their steps, in order, as far as the budget goes.
// It returns how many steps it gave.
func share(list []candidate, budget int) int {
	left := budget

	for i := range list {
		c := &list[i]
		if !c.kept {
			continue
		}

		doublings := int(math.Floor(math.Log2(float64(c.ratio)) + 0.5))
		if step := min(doublings, left); step > 0 {
			c.step = step
			left -= step
		}
	}

	return budget - left
}

// detect finds the gain points of a band for the higher bitrates, from the
// peaks of this block and the next, and those of the previous block with its
// points.
func detect(p *[2 * peaksPerBlock]float32, prev *peaks, last *gainPoints) gainPoints {
	rises, falls := findRises(p, prev), findFalls(p, prev)
	keepLargest(rises, falls)

	total := 0
	if last.n > 0 {
		total = slices.Max(last.lev[:last.n]) - unityLevel
	}

	up := share(rises, 10-total)
	total += up

	if up > 0 || last.n > 0 {
		slices.Reverse(falls)
		share(falls, min(total, 4))

		for i := range falls {
			falls[i].step = -falls[i].step
		}
	}

	return placePoints(rises, falls)
}

func findRises(p *[2 * peaksPerBlock]float32, prev *peaks) []candidate {
	var rises []candidate

	ref := largest(prev[:])

	for i := range peaksPerBlock {
		ref = max(ref, p[i])

		if v := p[i+1]; v > audible && v > 1.5*ref {
			rises = append(rises, candidate{point: point{loc: i}, ratio: v / max(ref, quietest)})
		}
	}

	return rises
}

func findFalls(p *[2 * peaksPerBlock]float32, prev *peaks) []candidate {
	var falls []candidate

	for b := range 8 {
		v, loc := largest(prev[28:]), 1
		if b > 0 {
			v, loc = largest(p[4*b-4:4*b]), 4*b
		}

		if ref := largest(p[4*b:]); v > audible && v > fallFactor*ref {
			falls = append(falls, candidate{point: point{loc: loc}, ratio: v / max(ref, quietest)})
		}
	}

	return falls
}

// keepLargest marks as many candidates as there can be points, the first ones
// on ties.
func keepLargest(lists ...[]candidate) {
	for range maxPoints {
		var best *candidate

		for _, list := range lists {
			for i := range list {
				if c := &list[i]; !c.kept && (best == nil || c.ratio > best.ratio) {
					best = c
				}
			}
		}

		if best == nil {
			return
		}

		best.kept = true
	}
}

// placePoints puts a point wherever the gain changes.
func placePoints(rises, falls []candidate) gainPoints {
	var x [peaksPerBlock + 1]int

	for t := range x {
		for _, c := range rises {
			if c.loc >= t {
				x[t] += c.step
			}
		}

		for _, c := range falls {
			if c.loc > t {
				x[t] += c.step
			}
		}
	}

	var g gainPoints

	for t := range peaksPerBlock {
		if x[t] != x[t+1] {
			g.loc[g.n], g.lev[g.n] = t, unityLevel+x[t]
			g.n++
		}
	}

	for g.n > 0 && g.lev[g.n-1] == unityLevel {
		g.n--
	}

	return g
}

// borrowed is the point band 0 takes from band 1.
func borrowed(from *gainPoints) gainPoints {
	return gainPoints{n: 1, loc: [maxPoints]int{from.loc[0]}, lev: [maxPoints]int{unityLevel + 1}}
}

// drop returns how far a band's level falls to its lowest, from the highest
// before that. It counts the level the curve ends at.
func (g *gainPoints) drop() int {
	levels := append(append(make([]int, 0, maxPoints+1), g.lev[:g.n]...), unityLevel)
	lo := 0

	for i, l := range levels {
		if l < levels[lo] {
			lo = i
		}
	}

	hi := 0
	for _, l := range levels[:lo+1] {
		hi = max(hi, l)
	}

	return hi - levels[lo]
}
