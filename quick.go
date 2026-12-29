// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

const unitHeader = 19 // bits of a unit that are always there

// quickInput is what the allocation for the lower bitrates needs to know of a
// channel.
type quickInput struct {
	budget    int  // bits after the header of the unit
	bandwidth int  // in subbands
	side      bool // this is the second unit of joint stereo
	trimBands bool // bands may be left out
	wasGained bool // band 0 had gain points in the previous frame
	gain      *[numBands]gainPoints
}

// quickAllocator shares out the bits of a unit, for the lower bitrates.
type quickAllocator struct {
	quickInput

	u           *unit
	spec        *[FrameSamples]float32
	nsub, bands int
	shift       int // of an allocation, to its selector
	beta        int // bits for the tonal components and the subbands
	loud        int // loud groups in the coded subbands
	total       int // sum of the scales
	groups      [numGroups]int
	scale, sum  [numSubbands]int
	alloc, sel  [numSubbands]int
	tonal       [numSubbands]bool
	lines       [numSubbands]int // lines in tonal components
	bits, prio  [numSubbands]int
}

// allocateQuick codes spec, taking the tonal components out of it.
func allocateQuick(spec *[FrameSamples]float32, in quickInput) *unit {
	u := new(unit)

	if in.budget < 40 {
		u.bands, u.nsub = 1, 1

		return u
	}

	a := &quickAllocator{quickInput: in, u: u, spec: spec}
	a.survey()

	if a.beta > 32*a.loud {
		a.plenty()
	} else {
		a.normal()
	}

	width, narrow, estimate := a.dropIsolated()
	a.trimSubbands()

	if in.trimBands {
		for a.bands > 1 && in.gain[a.bands-1].n == 0 && !u.tonalBand(a.bands-1) {
			a.bands--
			a.beta += 3 + u.ngroups
		}
	}

	if 10*a.beta > estimate {
		width = narrow
	}

	a.finalSelectors(a.balance(width, estimate))
	a.fill()
	a.finish()

	return u
}

// groupScales sets the group scales of subband s, and returns the largest and
// their sum.
func (a *quickAllocator) groupScales(s int) (int, int) {
	m, sum := 0, 0

	for g := subbands[s] / groupSize; g < subbands[s+1]/groupSize; g++ {
		a.groups[g] = scaleIndex(peak(a.spec[groupSize*g:][:groupSize]))
		sum += a.groups[g]
		m = max(m, a.groups[g])
	}

	return m, sum
}

// survey finds how loud each subband is, and how many to code.
func (a *quickAllocator) survey() {
	var louds [numSubbands]int

	loudest, loud := 0, 0
	a.nsub = a.bandwidth

	for s := range numSubbands {
		m, sum := a.groupScales(s)

		for _, q := range a.groups[subbands[s]/groupSize : subbands[s+1]/groupSize] {
			if q > 7 {
				loud++
			}
		}

		louds[s] = loud

		if m > loudest {
			loudest = m

			a.widen(s, loud)
		} else if sum < quietSum[s] || m < 3 {
			m, sum = 0, 0
		}

		a.scale[s], a.sum[s] = m, sum
		a.total += sum
	}

	a.loud = louds[a.nsub-1]

	a.shift = 10
	if a.budget < 6*a.loud {
		a.shift = 11
	}

	a.bands = (subbands[a.nsub] + bandSize - 1) / bandSize
	a.beta = a.budget - 3*a.nsub - 3*a.bands

	for _, g := range a.gain[:a.bands] {
		a.beta -= 9 * g.n
	}
}

// widen codes more subbands if s is the loudest so far and there are bits to
// spare.
func (a *quickAllocator) widen(s, loud int) {
	cost := 8
	if s >= 12 && s <= 17 {
		cost = 16
	}

	if a.side || loud*cost >= a.budget {
		return
	}

	to := 28
	if s > 26 {
		to = min(s+2, numSubbands)
	}

	a.nsub = max(a.nsub, to)
}

func (a *quickAllocator) selector(alloc int) int {
	return clamp(floorDiv(alloc, 1<<a.shift), 1, numSelectors-1)
}

// normal makes the first allocation.
func (a *quickAllocator) normal() {
	for s := range numSubbands {
		if a.scale[s] < 3 {
			a.alloc[s] = a.scale[s]

			continue
		}

		a.alloc[s] = 256*a.scale[s] - a.total
		a.sel[s] = a.selector(a.alloc[s])
	}

	if !a.side {
		a.beta -= a.extract()
	}

	for s := range a.nsub {
		loudness := subbandWidth(s) * a.scale[s]

		switch {
		case a.tonal[s]:
			a.normalTonal(s)
		case a.shift == 10:
			if loudness > 8*a.sum[s] {
				a.alloc[s] += 256
			}
		case a.scale[s] < 62:
			if loudness < 5*a.sum[s] {
				a.scale[s]++
			}

			a.scale[s] = min(a.scale[s]+1, 62)
		}
	}
}

// normalTonal allocates a subband some of which is in tonal components.
func (a *quickAllocator) normalTonal(s int) {
	scale, sum := a.groupScales(s)

	if a.lines[s] == 0 {
		a.alloc[s] += 256
	} else {
		a.cut(s, tonalCut[min((a.lines[s]-1)/2, 4)]*(a.scale[s]-scale))
	}

	a.scale[s] = scale
	a.sel[s] = 0

	if scale > 7 && sum > quietSum[s] && (a.alloc[s] >= 1024 || a.budget > 1800) {
		a.sel[s] = a.selector(a.alloc[s])
	}
}

// cut takes from the allocation of a subband what its tonal components have
// already coded, and some from its neighbours.
func (a *quickAllocator) cut(s, cut int) {
	if a.budget < 1100 {
		cut *= 2
	} else if subbandWidth(s) <= 16 && a.alloc[s] > 6144 {
		cut = min(2*cut, a.alloc[s]-1024)
	}

	if s >= 2 {
		a.alloc[s-1] -= floorDiv(cut, 8)
	}

	if s < numSubbands-1 {
		a.alloc[s+1] -= floorDiv(cut, 4)
	}

	a.alloc[s] -= cut
}

// plenty makes the first allocation when there are plenty of bits.
func (a *quickAllocator) plenty() {
	a.beta -= a.sweep()

	for s := range numSubbands {
		if s < a.nsub {
			a.scale[s], _ = a.groupScales(s)
		}

		a.sel[s] = btoi(a.scale[s] > 0)
		a.alloc[s] = 341 * a.scale[s]
	}
}

// estimate returns roughly the bits subband s takes, in tenths.
func (a *quickAllocator) estimate(s int) int {
	sel, quiet := a.sel[s], 0

	for _, q := range a.groups[subbands[s]/groupSize : subbands[s+1]/groupSize] {
		if q < a.scale[s]-quietMargin[sel] {
			quiet++
		}
	}

	return lineCost[sel]*subbandWidth(s) + 60 - quietRebate[sel]*quiet
}

// dropIsolated drops the subbands far quieter than a neighbour. It returns the
// lines left, those that can get a higher selector, and the bits they take.
func (a *quickAllocator) dropIsolated() (int, int, int) {
	width, narrow, estimate := 0, 0, 0

	for s := range a.nsub {
		if a.sel[s] == 0 {
			continue
		}

		if (s >= 2 && a.alloc[s] < a.alloc[s-1]-3840) || (s < a.nsub-1 && a.alloc[s] < a.alloc[s+1]-5120) {
			a.sel[s] = 0

			continue
		}

		width += subbandWidth(s)
		if a.sel[s] != numSelectors-1 {
			narrow += subbandWidth(s)
		}

		estimate += a.estimate(s)
	}

	return width, narrow, estimate
}

// trimSubbands leaves out the empty subbands at the top. One always stays.
func (a *quickAllocator) trimSubbands() {
	for a.nsub > 1 && a.sel[a.nsub-1] == 0 {
		a.nsub--
		a.beta += 3
	}
}

// balance returns what to add to every allocation to use all the bits.
func (a *quickAllocator) balance(width, estimate int) int {
	if width == 0 {
		return 0
	}

	room := 9*a.beta - estimate
	if a.beta < 600 {
		room = 10*a.beta - estimate
	}

	delta := 1024 * room / (10 * width)

	if room < 0 && a.shift == 10 {
		delta += floorDiv(delta, 8)
		a.protect(delta)
	}

	return delta
}

// protect spares the low subbands some of what delta takes, and raises the
// scale of those which end up with too little.
func (a *quickAllocator) protect(delta int) {
	a.alloc[0] -= delta
	a.alloc[1] -= floorDiv(188*delta, 256)

	for s := 2; s < 8; s++ {
		a.alloc[s] -= floorDiv(97*delta, 256)
	}

	for s := 8; s < 18; s++ {
		a.alloc[s] -= floorDiv(74*delta, 256)
	}

	for s := range a.nsub {
		alloc := a.alloc[s] + delta

		if s < 18 && alloc < 0 {
			a.scale[s] = min(a.scale[s]+1, maxScale)
		} else if s >= 18 && alloc < 1024 {
			a.scale[s] = min(a.scale[s]+(1024-alloc+1023)/1024, maxScale)
		}
	}
}

// quantise sets the values of subband s and returns their bits, with those of
// its scale.
func (a *quickAllocator) quantise(s, sel, sf int) int {
	m := a.u.subband(s)
	for i, x := range a.spec[subbands[s]:subbands[s+1]] {
		m[i] = quantise(x, sel, sf)
	}

	return 6 + valueBits(sel, false, m)
}

// silence returns the bits of subband s if all its values are 0.
func (a *quickAllocator) silence(s, sel int) int {
	return 6 + subbandWidth(s)/valueStep(sel)*int(huffman[sel][symbolZero].bits)
}

// finalSelectors sets the selectors from the allocations, then corrects them
// going by the bits they really take.
func (a *quickAllocator) finalSelectors(delta int) {
	var left [numSubbands]int

	rest := 10 * a.beta

	for s := a.nsub - 1; s >= 0; s-- {
		if a.sel[s] != 0 {
			a.sel[s] = a.selector(a.alloc[s] + delta)
			rest -= a.estimate(s)
			left[s] = rest
		}
	}

	a.correctSelectors(&left)
	a.trimSubbands()

	if !a.side && (a.gain[0].n > 0 || a.wasGained) {
		for s := range min(5, a.nsub) {
			if a.sel[s] != 0 {
				a.prio[s] = maxScale + 1
			}
		}
	}
}

// correctSelectors compares the bits left after each subband with the estimate.
func (a *quickAllocator) correctSelectors(left *[numSubbands]int) {
	used := 0

	for s := range a.nsub {
		if a.sel[s] == 0 {
			continue
		}

		if subbandWidth(s) > 2*(a.beta-used)-16 {
			a.sel[s] = 0

			continue
		}

		a.correct(s, left[s]-10*used)
		a.bits[s] = a.quantise(s, a.sel[s], a.scale[s])

		if peakValue(a.u.subband(s)) == 0 {
			a.sel[s] = 0

			continue
		}

		used += a.bits[s]
		a.prio[s] = a.scale[s]
	}
}

func (a *quickAllocator) correct(s, slack int) {
	switch {
	case a.sel[s] < numSelectors-1 && slack > 4000:
		a.sel[s]++
	case s == 0 || slack >= 300:
	case a.sel[s] > 1:
		a.sel[s]--
	default:
		a.scale[s] = min(a.scale[s]+1, maxScale)
	}
}

func peakValue(m []int) int {
	p := 0
	for _, v := range m {
		p = max(p, abs(v))
	}

	return p
}

// fill gives the subbands their bits, the most important first.
func (a *quickAllocator) fill() {
	var done [numSubbands]bool

	used, spare := 0, a.beta
	for s := range a.nsub {
		if a.sel[s] != 0 {
			spare -= a.bits[s]
		}
	}

	for s := a.next(&done); s >= 0; s = a.next(&done) {
		done[s] = true
		bits := a.bits[s]

		if used+bits > a.beta {
			for a.nsub-1 > s && !done[a.nsub-1] {
				a.nsub--
				a.sel[a.nsub] = 0
				a.beta += 3
			}

			bits = a.squeeze(s, a.beta-used)
		} else {
			bits += a.improve(s, a.beta-used, &spare)
		}

		if used+bits > a.beta {
			a.sel[s] = 0
			spare += bits
		} else {
			used += bits
		}
	}
}

// next returns the most important subband that isn't done, or -1.
func (a *quickAllocator) next(done *[numSubbands]bool) int {
	s := -1

	for k := range a.nsub {
		if a.sel[k] != 0 && !done[k] && (s < 0 || a.prio[k] > a.prio[s]) {
			s = k
		}
	}

	return s
}

// squeeze raises the scale of subband s until it fits, or there is nothing
// left of it. It returns its bits.
func (a *quickAllocator) squeeze(s, left int) int {
	bits := a.bits[s]

	for bits > left && a.scale[s] < maxScale && bits > a.silence(s, a.sel[s]) {
		a.scale[s]++
		bits = a.quantise(s, a.sel[s], a.scale[s])
	}

	return bits
}

// improve raises the selector of subband s if the spare bits allow, and
// returns the bits that takes.
func (a *quickAllocator) improve(s, left int, spare *int) int {
	sel := a.sel[s] + 1
	if sel >= numSelectors || a.silence(s, sel) >= left-7 {
		return 0
	}

	if *spare > 4*subbandWidth(s) && sel+1 < numSelectors {
		sel++
	}

	more := a.quantise(s, sel, a.scale[s]) - a.bits[s]
	if more > max(*spare, 0) {
		return 0
	}

	a.sel[s] = sel
	*spare -= more

	return more
}

// finish fills in the unit.
func (a *quickAllocator) finish() {
	u := a.u
	u.bands = a.bands
	copy(u.gain[:], a.gain[:a.bands])
	u.nsub = 1

	for s := range a.nsub {
		if a.sel[s] != 0 {
			u.nsub = s + 1
			u.sel[s], u.sf[s] = a.sel[s], a.scale[s]
			a.quantise(s, a.sel[s], a.scale[s])
		}
	}
}
