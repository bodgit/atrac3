// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

const (
	quickToneSelector = 3
	smallAllocation   = 1280
)

// tonePicker takes the tonal components out of a spectrum, for the lower
// bitrates. They all go in one group.
type tonePicker struct {
	*quickAllocator

	header int
	used   [numBands]bool
	cells  [numCells]int
}

// extract takes out the tonal components and returns their bits.
func (a *quickAllocator) extract() int {
	saved := *a.spec
	p := tonePicker{quickAllocator: a, header: 8}

	p.subbands()

	u := a.u
	// A lone component low down, or when short of bits, is put back. Its
	// subbands still count as tonal.
	if u.ntones == 1 && (u.tones[0].pos < 128 || a.beta < 1100) {
		u.ntones = 0
	}

	if u.ntones == 0 {
		*a.spec = saved

		return 0
	}

	u.ngroups = 1
	u.groups[0].sel = quickToneSelector

	p.shorten()

	bits := p.header + a.bands
	for i := range u.tones[:u.ntones] {
		bits += 12 + valueBits(quickToneSelector, u.constantTones, u.tones[i].m[:u.groups[0].values])
	}

	return bits
}

func (p *tonePicker) subbands() {
	first := 0
	if p.beta < 1100 {
		first = 8
	}

	for s := first; s < p.nsub; s++ {
		n := p.u.ntones
		if n == maxTones || n > maxTones-subbandWidth(s)/16 || 24*n+p.header > p.beta-600 {
			return
		}

		if p.sel[s] != 0 {
			p.subband(s)
		}
	}
}

// search returns the lines of subband s which start a possible component.
func (p *tonePicker) search(s int) []int {
	width := subbandWidth(s)
	lo, hi := subbands[s], subbands[s+1]

	// The previous component may reach in.
	if n := p.u.ntones; n > 0 && p.u.tones[n-1].pos+groupSize > lo {
		k := min(p.u.tones[n-1].pos+groupSize-lo, width)
		p.lines[s] += k
		p.tonal[s] = true
		lo += k
	}

	class := 0
	for w := width; w > 16; w /= 2 {
		class++
	}

	column := 0
	if p.alloc[s] >= smallAllocation {
		column = p.sel[s]
	}

	thr := scales[clamp(p.scale[s]-tonalMargin[class][column], 0, maxScale)]

	var found []int

	for i := lo; i < hi; i++ {
		if abs32(p.spec[i]) >= thr {
			found = append(found, i)
			i += groupSize - 1
		}
	}

	return found
}

func (p *tonePicker) subband(s int) {
	found := p.search(s)
	if len(found) > (subbandWidth(s)+8)/16 {
		return // like noise
	}

	if len(found) > 0 {
		p.tonal[s] = true
	}

	for _, pos := range found {
		if p.u.ntones == maxTones || !p.take(s, pos) {
			break
		}
	}
}

// take makes a component of the lines at pos, if it is worth one. It returns
// false if there is no point in going on with the subband.
func (p *tonePicker) take(s, pos int) bool {
	t := tone{pos: min(pos, FrameSamples-groupSize)}
	slide := p.slide(t.pos)
	t.pos -= slide

	if p.cells[t.pos/cellSize] >= maxCellTones {
		return true
	}

	t.quantise(p.spec[:], quickToneSelector)

	if t.zero() {
		return true
	}

	t.subtract(p.spec[:], quickToneSelector)

	if t.m[0] == 0 { // move up to the first value
		t.shift(t.lead())

		if outside := t.pos >= subbands[s+1]; outside || p.cells[t.pos/cellSize] >= maxCellTones {
			t.restore(p.spec[:], quickToneSelector)

			return !outside
		}
	}

	p.lines[s] += groupSize - slide

	if band := t.pos / bandSize; !p.used[band] {
		p.used[band] = true
		p.header += 12
	}

	p.cells[t.pos/cellSize]++
	p.u.tones[p.u.ntones] = t
	p.u.ntones++

	return true
}

// slide returns how far to move a component down, if it is right after another
// and that makes it louder.
func (p *tonePicker) slide(pos int) int {
	n, slide := p.u.ntones, 0

	if n > 0 && pos == p.u.tones[n-1].pos+groupSize {
		for slide < 3 && abs32(p.spec[pos-slide+3]) <= abs32(p.spec[pos-slide-1]) {
			slide++
		}
	}

	return slide
}

// quantise sets the values and scale of the tone. It takes the scale with the
// smallest worst error, the higher one on ties, then halves the values for as
// long as that is exact.
func (t *tone) quantise(spec []float32, sel int) {
	var worst float32

	x := t.lines(spec)
	first := scaleIndex(peak(x))
	best := -1

	for sf := min(first+2, maxScale); sf >= first; sf-- {
		var e float32

		for _, v := range x {
			e = max(e, abs32(v-dequantise(quantise(v, sel, sf), sel, sf)))
		}

		if best < 0 || e < worst {
			best, worst = sf, e
		}
	}

	t.sf = best
	for i, v := range x {
		t.m[i] = quantise(v, sel, best)
	}

	for !t.zero() && t.sf < 61 && (t.m[0]|t.m[1]|t.m[2]|t.m[3])&1 == 0 {
		t.sf += 3
		for i := range t.m {
			t.m[i] /= 2
		}
	}
}

// shorten splits the components into pairs where that is cheaper, then codes
// as few values in each as it can. It also chooses their code.
func (p *tonePicker) shorten() {
	const zeroConstant = 3

	zeroVariable := int(huffman[quickToneSelector][symbolZero].bits)

	u := p.u
	n, short := u.ntones, 0
	variable, constant := 0, 24*n

	for i := range u.tones[:n] {
		if u.tones[i].m[3] == 0 {
			short++
		}

		variable += 12 + valueBits(quickToneSelector, false, u.tones[i].m[:])
	}

	splitVariable := variable + zeroVariable*(2*n-3*short) + 12*(n-short)
	splitConstant := constant + zeroConstant*(2*n-3*short) + 12*(n-short)
	shorter := short == n

	if !shorter && min(variable, constant) > min(splitVariable, splitConstant) && p.split() {
		n = u.ntones
		variable = zeroVariable*n + splitVariable
		constant = zeroConstant*n + splitConstant
		shorter = true
	}

	values := groupSize

	if shorter {
		values = u.shortenTones()
		variable -= zeroVariable * (groupSize - values) * n
		constant -= zeroConstant * (groupSize - values) * n
	}

	u.groups[0].values = values
	u.constantTones = variable > constant
}

// lead returns the number of zeros before the first other value.
func (t *tone) lead() int {
	i := 0
	for i < groupSize && t.m[i] == 0 {
		i++
	}

	return i
}

// last returns the index of the last value that isn't 0, or -1.
func (t *tone) last() int {
	i := groupSize - 1
	for i >= 0 && t.m[i] == 0 {
		i--
	}

	return i
}

// split divides the components with four values into two with two each. It
// changes nothing and returns false if they don't all fit.
func (p *tonePicker) split() bool {
	tones := make([]tone, 0, maxTones)
	cells := p.cells

	for _, t := range p.u.tones[:p.u.ntones] {
		if t.m[3] == 0 {
			tones = append(tones, t)

			continue
		}

		low, high := t, t
		low.m[2], low.m[3] = 0, 0

		high.shift(2)

		if cells[high.pos/cellSize] >= maxCellTones || !p.used[high.pos/bandSize] || high.pos > 1021 {
			return false
		}

		cells[high.pos/cellSize]++

		tones = append(tones, low, high)
	}

	if len(tones) > maxTones {
		return false
	}

	p.u.ntones = copy(p.u.tones[:], tones)
	p.cells = cells

	return true
}

// shortenTones moves the components over zeros at their start where that lets
// all of them have fewer values, and returns how many they need.
func (u *unit) shortenTones() int {
	values := groupSize
	for values > 1 && u.tonesFit(values-1) {
		values--
	}

	for i := range u.tones[:u.ntones] {
		t := &u.tones[i]
		if k := t.last() - (values - 1); k > 0 {
			t.shift(k)
		}
	}

	return values
}

// tonesFit returns whether every component fits in the number of values given.
func (u *unit) tonesFit(values int) bool {
	for i := range u.tones[:u.ntones] {
		t := &u.tones[i]

		slide := t.last() - (values - 1)
		if slide > 0 && (slide > t.lead() || (t.pos+slide)/cellSize != t.pos/cellSize) {
			return false
		}
	}

	return true
}

// sweeper codes the spectrum as tonal components when there are plenty of
// bits. They go in two groups, for quiet and loud ones.
type sweeper struct {
	*quickAllocator

	bits  int
	used  [maxToneGroups][numBands]bool
	cells [maxToneGroups][numCells]int
}

// sweep takes out the tonal components and returns their bits.
func (a *quickAllocator) sweep() int {
	u := a.u
	w := sweeper{quickAllocator: a, bits: 22}

	// Both groups are written even when they are empty.
	u.ngroups = maxToneGroups
	u.groups = [maxToneGroups]toneGroup{{sel: 5, values: groupSize}, {sel: 7, values: groupSize}}
	u.constantTones = true

	for w.room() {
		before := u.ntones

		for i := 0; i < subbands[a.nsub] && w.room(); i++ {
			if abs32(a.spec[i]) >= 2 {
				w.take(i)
				i += groupSize - 1
			}
		}

		if u.ntones == before {
			break
		}
	}

	return w.bits
}

func (w *sweeper) room() bool {
	return w.u.ntones < maxTones && w.bits <= w.beta-200
}

func (w *sweeper) take(pos int) {
	t := tone{pos: min(pos, FrameSamples-groupSize)}
	cell, band := t.pos/cellSize, t.pos/bandSize
	scale := scaleIndex(peak(t.lines(w.spec[:])))
	t.group = btoi(scale > 30)

	if w.cells[t.group][cell] == maxCellTones && w.cells[1-t.group][cell] < maxCellTones {
		t.group = 1 - t.group
	}

	sel := w.u.groups[t.group].sel

	if w.cells[t.group][cell] == maxCellTones {
		if weak := w.weakest(t.group, cell, scale); weak != nil {
			weak.restore(w.spec[:], sel)
			t.quantise(w.spec[:], sel)
			t.subtract(w.spec[:], sel)
			*weak = t
		}

		return
	}

	t.quantise(w.spec[:], sel)

	if t.zero() {
		return
	}

	t.subtract(w.spec[:], sel)

	w.bits += 12 + groupSize*clcBits[sel]

	if !w.used[t.group][band] {
		w.used[t.group][band] = true
		w.bits += 12
	}

	w.cells[t.group][cell]++
	w.u.tones[w.u.ntones] = t
	w.u.ntones++
}

// weakest returns the component of a cell with the lowest scale under the one
// given, or nil.
func (w *sweeper) weakest(group, cell, scale int) *tone {
	var weak *tone

	for i := range w.u.tones[:w.u.ntones] {
		t := &w.u.tones[i]
		if t.group == group && t.pos/cellSize == cell && t.sf < scale && (weak == nil || t.sf < weak.sf) {
			weak = t
		}
	}

	return weak
}
