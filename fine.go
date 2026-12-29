// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

import (
	"cmp"
	"math"
	"slices"
)

const (
	fullBits     = 1536 // of a unit, always
	fineSelector = numSelectors - 1
	toneBits     = 36
	flagBits     = 12
	groupsInBand = numGroups / numBands
)

// fineInput is what the allocation for the higher bitrates needs to know of a
// channel.
type fineInput struct {
	plain        *[FrameSamples]float32 // spectrum without gain control
	gain, gained *[numBands]gainPoints  // of this frame and the previous one
}

// fineAllocator shares out the bits of a unit, for the higher bitrates.
type fineAllocator struct {
	fineInput

	u                  *unit
	spec               *[FrameSamples]float32
	nsub, bands        int
	budget             int            // bits for the subbands
	used               int            // bits they take now
	plainGroups        [numGroups]int // group scales
	groups             [numGroups]int
	mean               float32
	loudness, scale    [numSubbands]int
	masked, fixed      [numSubbands]bool
	level, tried       [numSubbands]float64
	sel, wanted        [numSubbands]int
	deadZone, sizes    [numSubbands]int
	peaked, extraTones bool
}

// allocateFine codes spec, taking the tonal components out of it.
func allocateFine(spec *[FrameSamples]float32, in fineInput) *unit {
	a := &fineAllocator{fineInput: in, u: new(unit), spec: spec, nsub: 29, bands: 3}

	for g := range numGroups {
		a.plainGroups[g] = a.groupScale(a.plain, g)
		a.groups[g] = a.groupScale(spec, g)
	}

	a.tones()
	a.levels()
	a.firstSelectors()
	ceiling := a.deadZoneCeiling()
	a.searchOffset()
	a.reduce(ceiling)

	for a.nsub > 1 && a.sel[a.nsub-1] == 0 {
		a.nsub--
		a.budget += 3
	}

	a.spend()
	a.finish()

	return a.u
}

func (a *fineAllocator) groupScale(spec *[FrameSamples]float32, g int) int {
	return scaleIndex(peak(spec[groupSize*g:][:groupSize]))
}

// setBudget works out the bits left for tonal components and subbands.
func (a *fineAllocator) setBudget() {
	a.budget = fullBits - 3*a.nsub - 8 - 13

	for _, g := range a.gain[:a.bands] {
		a.budget -= 3 + 9*g.n
	}
}

// tones takes out the tonal components.
func (a *fineAllocator) tones() {
	groups := a.isolatedPeak()
	a.peaked = groups > 0

	if a.peaked {
		a.peakTones(groups)
	} else {
		a.setBudget()
	}

	n := subbands[a.nsub] / groupSize
	for _, q := range a.plainGroups[:n] {
		a.mean += float32(q)
	}

	a.mean /= float32(n)

	if !a.peaked {
		before := a.budget
		a.loudTones()
		a.extraTones = a.budget != before
	}

	if a.u.ngroups == 0 {
		a.budget += 2 // no field for the kind of code
	}
}

// mirrorBand returns the band next to group g on the side it is nearer to,
// which may not exist.
func mirrorBand(g int) int {
	if g%groupsInBand < groupsInBand/2 {
		return g/groupsInBand - 1
	}

	return g/groupsInBand + 1
}

func loudestGroup(groups *[numGroups]int) int {
	loudest := 0

	for g, q := range groups {
		if q > groups[loudest] {
			loudest = g
		}
	}

	return loudest
}

// isolatedPeak returns how many groups of tonal components an isolated peak
// needs, or 0 if there isn't one.
func (a *fineAllocator) isolatedPeak() int {
	loudest := loudestGroup(&a.groups)
	band, pos, mirror := loudest/groupsInBand, loudest%groupsInBand, mirrorBand(loudest)
	scale, rest := a.groups[loudest], 0

	for g, q := range a.groups {
		b, p := g/groupsInBand, g%groupsInBand
		if (b != band || abs(p-pos) > 2) && (b != mirror || abs(p-(groupsInBand-1-pos)) > 2) {
			rest = max(rest, q)
		}
	}

	switch {
	case rest >= max(scale-17, 9):
		return 0
	case scale >= 36:
		return 2
	case scale >= 21:
		return 1
	default:
		return 0
	}
}

// taken is what a group of tonal components has so far.
type taken struct {
	flags [numBands]bool
	cells [numCells]int
}

func (a *fineAllocator) full(t *taken, g int) bool {
	return t.cells[g*groupSize/cellSize] >= maxCellTones || a.u.ntones >= maxTones
}

// take makes a tonal component of group g. It returns how far the scale of
// what is left moved.
func (a *fineAllocator) take(state *taken, g, group int) int {
	t := &a.u.tones[a.u.ntones]
	a.u.ntones++

	*t = tone{pos: groupSize * g, group: group, sf: a.groupScale(a.spec, g)}

	for i, x := range t.lines(a.spec[:]) {
		v := float32(31.5*x) / scales[t.sf]
		t.m[i] = clamp(int(math.Floor(float64(v+0.5))), -maxValue[fineSelector], maxValue[fineSelector])
	}

	t.subtract(a.spec[:], fineSelector)

	state.cells[t.pos/cellSize]++
	state.flags[g/groupsInBand] = true

	before := a.groups[g]
	a.groups[g] = a.groupScale(a.spec, g)

	return a.groups[g] - before
}

// around returns the groups close to g. They may run into the next band, so a
// peak at the edge of a band shares groups with its mirror image. Those are
// taken twice, the second time from what the first left.
func around(g int) []int {
	const radius = 2

	var near []int

	for i := max(g-radius, 0); i <= min(g+radius, numGroups-1); i++ {
		near = append(near, i)
	}

	return near
}

// peakTones takes components around the loudest group of the plain spectrum
// and its mirror image in the next band.
func (a *fineAllocator) peakTones(groups int) {
	loudest := loudestGroup(&a.plainGroups)

	switch {
	case loudest >= 160:
		a.nsub, a.bands = 32, 4
	case loudest >= 96:
		a.nsub, a.bands = 30, 3
	}

	a.setBudget()
	a.budget -= groups * (a.bands + 6)
	a.u.ngroups = groups

	near := around(loudest)

	if b := mirrorBand(loudest); b >= 0 && b < a.bands {
		near = append(near, around(groupsInBand*b+groupsInBand-1-loudest%groupsInBand)...)
	}

	for group := range groups {
		var state taken

		short := false

		for _, g := range near {
			if !a.full(&state, g) && !a.takePeak(&state, g, group) {
				short = true
			}
		}

		if short {
			return
		}
	}
}

// takePeak takes a component if there are bits for it.
func (a *fineAllocator) takePeak(state *taken, g, group int) bool {
	cost := toneBits
	if !state.flags[g/groupsInBand] {
		cost += flagBits
	}

	if cost > a.budget {
		return false
	}

	a.budget -= cost
	a.take(state, g, group)

	return true
}

// loudTones takes components, in up to two passes, from the groups far above
// the mean. A pass writes its group even if it then takes nothing.
func (a *fineAllocator) loudTones() {
	thr := a.mean + 32
	n := subbands[a.nsub] / groupSize

	for group := range maxToneGroups {
		header := a.bands + 6
		loudest := 0

		for _, q := range a.plainGroups[:n] {
			loudest = max(loudest, q)
		}

		if float32(loudest) <= thr || header > a.budget {
			return
		}

		a.budget -= header
		a.u.ngroups++

		var state taken

		short := false

		for g := range n {
			if float32(a.plainGroups[g]) > thr && !a.full(&state, g) && !a.takeLoud(&state, g, group) {
				short = true
			}
		}

		if short {
			return
		}
	}
}

// takeLoud takes a component if there are bits for it. The flag of its band is
// paid for first, and stays if the component doesn't fit.
func (a *fineAllocator) takeLoud(state *taken, g, group int) bool {
	if band := g / groupsInBand; !state.flags[band] {
		if flagBits > a.budget {
			return false
		}

		a.budget -= flagBits
		state.flags[band] = true
		a.u.groups[group].flags[band] = true
	}

	if toneBits > a.budget {
		return false
	}

	a.budget -= toneBits
	a.plainGroups[g] += a.take(state, g, group)

	return true
}

// levelWeight is the weight of a subband's scale over the mean.
func levelWeight(s int) float64 {
	switch {
	case s < 8:
		return 0.3333333333333333
	case s < 12:
		return 0.30303030303030304
	case s < 16:
		return 0.29411764705882354
	case s < 18:
		return 0.2857142857142857
	case s < 26:
		return 0.2777777777777778
	case s < 28:
		return 0.2631578947368421
	case s < 30:
		return 0.25
	default:
		return 0.23809523809523808
	}
}

// damping weakens a negative offset to the level of the low subbands.
func damping(s int) float64 {
	switch {
	case s == 0:
		return 0.2
	case s == 1:
		return 0.3
	case s < 8:
		return 0.4
	case s < 18:
		return 0.6
	default:
		return 1
	}
}

// swinging returns whether the gain changes much in this frame or the last.
func (a *fineAllocator) swinging() bool {
	for b := range a.bands {
		if a.gain[b].span() > 2 || a.gained[b].span() > 2 {
			return true
		}
	}

	return false
}

// levels sets how finely each subband should be coded.
func (a *fineAllocator) levels() {
	for s := range a.nsub {
		first, end := subbands[s]/groupSize, subbands[s+1]/groupSize
		a.loudness[s] = slices.Max(a.plainGroups[first:end])
		a.scale[s] = slices.Max(a.groups[first:end])
	}

	swinging := a.swinging()

	for s := range a.nsub {
		level := float64(float64(float32(a.loudness[s])-a.mean) * levelWeight(s))
		if swinging {
			level += swingBonus(s)
		}

		switch {
		case s == 0:
			level = max(level, 6)
		case s <= 3 && !swinging:
			level = max(level, 3)
		}

		a.level[s] = level
	}
}

// swingBonus is what the level of a subband goes up by when the gain changes
// much.
func swingBonus(s int) float64 {
	switch {
	case s < 8:
		return 0.7
	case s < 18:
		return 0.5
	default:
		return 0
	}
}

// floor is the scale under which a subband is silent.
func (a *fineAllocator) floor() int {
	loudest := 0
	for _, l := range a.loudness[1:a.nsub] {
		loudest = max(loudest, l)
	}

	if loudest >= 30 {
		return 6
	}

	return max(loudest/6, 1)
}

// firstSelectors sets the selectors from the levels.
func (a *fineAllocator) firstSelectors() {
	floor, distance := a.floor(), 30
	if a.peaked {
		distance = 60
	}

	for s := range a.nsub {
		a.masked[s] = a.loudness[s] < floor

		for _, l := range a.loudness[max(s-8, 0):s] {
			if l-a.loudness[s] > distance {
				a.masked[s] = true
			}
		}

		sel := a.selector(s, a.level[s])

		if a.scale[s] < floor {
			a.fixed[s] = true
			sel = 0
		} else if !a.extraTones && (sel == 0 || float32(a.scale[s]) < a.mean) {
			a.fixed[s] = true
		}

		a.wanted[s] = sel
		a.set(s, sel, 0)
	}
}

func (a *fineAllocator) selector(s int, level float64) int {
	if a.masked[s] {
		return 0
	}

	return clamp(int(math.Floor(level+0.5)), 1, numSelectors-1)
}

// quantise sets the values of subband s and returns their bits, with those of
// its scale.
func (a *fineAllocator) quantise(s int) int {
	var zero float32

	limit := maxValue[a.sel[s]]
	if a.deadZone[s] > 0 {
		zero = float32(math.Exp2(float64(float32(a.deadZone[s])/12))) / float32(2*limit+1)
	}

	sf := scales[a.scale[s]]
	m := a.u.subband(s)

	for i, x := range a.spec[subbands[s]:subbands[s+1]] {
		y := x / sf

		if abs32(y) < zero {
			m[i] = 0
		} else {
			v := float32((float32(limit)+0.5)*y) + 0.5
			m[i] = clamp(int(math.Floor(float64(v))), -limit, limit)
		}
	}

	return 6 + valueBits(a.sel[s], false, m)
}

// set changes the selector and dead zone of subband s.
func (a *fineAllocator) set(s, sel, deadZone int) {
	a.used -= a.sizes[s]
	a.sel[s], a.deadZone[s], a.sizes[s] = sel, deadZone, 0

	if sel != 0 {
		a.sizes[s] = a.quantise(s)
	}

	a.used += a.sizes[s]
}

func (a *fineAllocator) fits() bool {
	return a.used <= a.budget
}

func (a *fineAllocator) spare() int {
	return a.budget - a.used
}

// try changes the selector and dead zone of subband s if they still fit.
func (a *fineAllocator) try(s, sel, deadZone int) bool {
	oldSel, oldDeadZone := a.sel[s], a.deadZone[s]
	a.set(s, sel, deadZone)

	if a.fits() {
		return true
	}

	a.set(s, oldSel, oldDeadZone)

	return false
}

// raise tries the next selector for subband s.
func (a *fineAllocator) raise(s int) bool {
	return a.try(s, a.sel[s]+1, a.deadZone[s])
}

// deadZoneCeiling returns the widest dead zone to use, going by the bits there
// are for each line.
func (a *fineAllocator) deadZoneCeiling() int {
	ratio := float64(a.budget) / float64(subbands[a.nsub]+256)

	switch {
	case ratio > 1.15:
		return 0
	case ratio > 1.10:
		return 3
	case ratio > 1.05:
		return 5
	case ratio > 1.00:
		return 7
	case ratio > 0.95:
		return 9
	case ratio > 0.90:
		return 11
	default:
		return 12
	}
}

// searchOffset looks for the offset to all the levels that uses the bits best.
func (a *fineAllocator) searchOffset() {
	offset, step := 2.0, 4.0

	for k := 1; k <= 15; k++ {
		for s := range a.nsub {
			o := offset
			if o < 0 {
				o = float64(o * damping(s))
			}

			a.tried[s] = a.level[s] + o

			sel := 0
			if a.wanted[s] != 0 {
				sel = a.selector(s, a.tried[s])
			}

			if sel != a.sel[s] {
				a.set(s, sel, 0)
			}
		}

		if a.fits() && k >= 7 {
			return
		}

		if a.used >= a.budget {
			offset -= step
		} else {
			offset += step
		}

		if k <= 7 {
			step /= 2
		} else {
			step *= 1.5
		}
	}
}

// reduce makes the subbands fit, by widening the dead zones and then lowering
// the selectors of the least important.
func (a *fineAllocator) reduce(ceiling int) {
	if a.widenDeadZones(ceiling); a.fits() {
		return
	}

	order := a.order(func(s int) int {
		if a.peaked {
			return 32*(a.loudness[s]+1) - s
		}

		return a.loudness[s] - s/2
	})

	for _, s := range slices.Backward(order) {
		for a.sel[s] != 0 && !a.fits() {
			a.set(s, a.sel[s]-1, a.deadZone[s])
		}
	}
}

func (a *fineAllocator) widenDeadZones(ceiling int) {
	for range 4 {
		for s := a.nsub - 1; s >= 0 && !a.fits(); s-- {
			if a.sel[s] != 0 && a.deadZone[s] < ceiling {
				a.set(s, a.sel[s], a.deadZone[s]+1)
			}
		}
	}
}

// order returns the subbands with the largest key first.
func (a *fineAllocator) order(key func(s int) int) []int {
	order := make([]int, a.nsub)
	for s := range order {
		order[s] = s
	}

	slices.SortStableFunc(order, func(x, y int) int {
		return cmp.Compare(key(y), key(x))
	})

	return order
}

// spend uses up the spare bits.
func (a *fineAllocator) spend() {
	for _, s := range a.bySlack() {
		if a.nudge(s) && a.spare() < 8 {
			break
		}
	}

	for s := range a.nsub {
		if a.sel[s] != 0 && a.deadZone[s] != 0 {
			a.try(s, a.sel[s], 0)
		}
	}

	a.raiseSelectors()
}

func (a *fineAllocator) raiseSelectors() {
	lowest := a.order(func(int) int { return 0 })

	a.raiseAll(7, lowest, func(s, _ int) {
		if !a.fixed[s] && a.sel[s] < a.wanted[s] && !a.raise(s) {
			a.fixed[s] = true
		}
	})

	loudest := a.order(func(s int) int { return 32*(a.loudness[s]+1) - s })

	a.raiseAll(4, loudest, func(s, pass int) {
		if a.sel[s] < pass+3 {
			a.raise(s)
		}
	})

	a.raiseAll(7, lowest, func(s, _ int) {
		if a.sel[s] < numSelectors-1 {
			a.raise(s)
		}
	})
}

// raiseAll calls raise for the subbands that aren't empty, for as long as
// there are bits.
func (a *fineAllocator) raiseAll(passes int, order []int, raise func(s, pass int)) {
	for pass := range passes {
		for _, s := range order {
			if a.spare() < 2 {
				return
			}

			if a.sel[s] != 0 {
				raise(s, pass)
			}
		}
	}
}

// nudge moves a subband one step back towards the selector it should have. It
// returns false if that didn't fit.
func (a *fineAllocator) nudge(s int) bool {
	switch {
	case a.fixed[s] || a.sel[s] == 0 || a.sel[s] == numSelectors-1:
		return true
	case a.sel[s] < a.wanted[s]:
		return a.raise(s)
	case a.deadZone[s] > 0:
		return a.try(s, a.sel[s], a.deadZone[s]-1)
	default:
		return true
	}
}

// bySlack returns the subbands roughly in order of how far their selector is
// under their level.
func (a *fineAllocator) bySlack() []int {
	var (
		slack [numSubbands]float64
		added [numSubbands]bool
	)

	top, bottom := -1e30, 1e30

	for s := range a.nsub {
		slack[s] = -9.99
		if a.sel[s] != 0 {
			slack[s] = a.tried[s] - float64(a.sel[s])
		}

		top, bottom = max(top, slack[s]), min(bottom, slack[s])
	}

	order := make([]int, 0, a.nsub)

	for k := 1; k <= 10; k++ {
		for s := a.nsub - 1; s >= 0; s-- {
			if !added[s] && (k == 10 || slack[s] >= top-float64(k)*(top-bottom)/10) {
				added[s] = true
				order = append(order, s)
			}
		}
	}

	return order
}

// finish fills in the unit. The scale goes down by one where the values
// overshoot.
func (a *fineAllocator) finish() {
	u := a.u
	u.bands = a.bands
	copy(u.gain[:], a.gain[:a.bands])
	u.constantTones = true

	for g := range u.groups[:u.ngroups] {
		u.groups[g].sel, u.groups[g].values = fineSelector, groupSize
	}

	u.nsub = a.nsub

	for s, sel := range a.sel[:a.nsub] {
		if sel == 0 {
			continue
		}

		var coded, wanted float64

		x := a.spec[subbands[s]:subbands[s+1]]

		for i, m := range u.subband(s) {
			v, y := float64(m)/(float64(maxValue[sel])+0.5), float64(x[i]/scales[a.scale[s]])
			coded += float64(v * v)
			wanted += float64(y * y)
		}

		u.sel[s], u.sf[s] = sel, a.scale[s]

		if coded > 1.25*wanted && u.sf[s] > 0 {
			u.sf[s]--
		}
	}
}
