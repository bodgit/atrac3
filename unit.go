// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

const (
	maxPoints     = 7
	maxTones      = 64
	cellSize      = 64
	numCells      = FrameSamples / cellSize
	maxCellTones  = 7
	maxToneGroups = 2
	unityLevel    = 4
)

// gainPoints are the points of a band's gain curve in one block.
type gainPoints struct {
	n        int
	lev, loc [maxPoints]int
}

// span returns the highest level less the lowest, counting the level the curve
// ends at.
func (g *gainPoints) span() int {
	lo, hi := unityLevel, unityLevel

	for _, l := range g.lev[:g.n] {
		lo, hi = min(lo, l), max(hi, l)
	}

	return hi - lo
}

// tone is a tonal component: four lines coded at their own scale, which the
// decoder adds to the rest.
type tone struct {
	pos   int // first line
	group int
	sf    int
	m     [groupSize]int
}

func (t *tone) zero() bool {
	return t.m == [groupSize]int{}
}

// lines returns the part of spec the tone covers.
func (t *tone) lines(spec []float32) []float32 {
	return spec[t.pos:min(t.pos+groupSize, FrameSamples)]
}

func (t *tone) subtract(spec []float32, sel int) {
	x := t.lines(spec)
	for i := range x {
		x[i] -= dequantise(t.m[i], sel, t.sf)
	}
}

func (t *tone) restore(spec []float32, sel int) {
	x := t.lines(spec)
	for i := range x {
		x[i] += dequantise(t.m[i], sel, t.sf)
	}
}

// shift drops the first k values, moving the tone up by as many lines.
func (t *tone) shift(k int) {
	var m [groupSize]int

	copy(m[:], t.m[k:])
	t.m = m
	t.pos += k
}

// toneGroup is a group of tonal components with the same selector.
type toneGroup struct {
	sel    int
	values int            // values in each component
	flags  [numBands]bool // bands flagged besides those of its components
}

// unit is a sound unit: one channel of a frame, as the bitstream has it.
type unit struct {
	bands         int
	gain          [numBands]gainPoints
	ngroups       int
	groups        [maxToneGroups]toneGroup
	constantTones bool // the tonal components have constant length codes
	ntones        int
	tones         [maxTones]tone
	nsub          int // coded subbands
	sel, sf       [numSubbands]int
	mant          [FrameSamples]int
}

func (u *unit) subband(s int) []int {
	return u.mant[subbands[s]:subbands[s+1]]
}

func (u *unit) tonalBand(b int) bool {
	for i := range u.tones[:u.ntones] {
		if u.tones[i].pos/bandSize == b {
			return true
		}
	}

	return false
}

// write writes the unit. The second unit of joint stereo has its own marker.
func (u *unit) write(w *bitWriter, side bool) {
	if side {
		w.put(3, 2)
	} else {
		w.put(0x28, 6)
	}

	w.put(u.bands-1, 2)

	for b := range u.gain[:u.bands] {
		g := &u.gain[b]
		w.put(g.n, 3)

		for i := range g.n {
			w.put(g.lev[i], 4)
			w.put(g.loc[i], 5)
		}
	}

	u.writeTones(w)
	u.writeSpectrum(w)
}

func (u *unit) writeTones(w *bitWriter) {
	w.put(u.ngroups, 5)

	if u.ngroups == 0 {
		return
	}

	w.put(btoi(u.constantTones), 2)

	for g := range u.groups[:u.ngroups] {
		group := &u.groups[g]
		flags := group.flags

		var count [numCells]int

		for i := range u.tones[:u.ntones] {
			if t := &u.tones[i]; t.group == g {
				flags[t.pos/bandSize] = true
				count[t.pos/cellSize]++
			}
		}

		for _, f := range flags[:u.bands] {
			w.put(btoi(f), 1)
		}

		w.put(group.values-1, 3)
		w.put(group.sel, 3)

		for cell := range numCells / numBands * u.bands {
			if flags[cell/(numCells/numBands)] {
				w.put(count[cell], 3)
				u.writeCell(w, g, cell)
			}
		}
	}
}

func (u *unit) writeCell(w *bitWriter, g, cell int) {
	for i := range u.tones[:u.ntones] {
		t := &u.tones[i]
		if t.group != g || t.pos/cellSize != cell {
			continue
		}

		w.put(t.sf, 6)
		w.put(t.pos%cellSize, 6)
		w.putValues(u.groups[g].sel, u.constantTones, t.m[:min(FrameSamples-t.pos, u.groups[g].values)])
	}
}

func (u *unit) writeSpectrum(w *bitWriter) {
	w.put(u.nsub-1, 5)
	w.put(0, 1) // variable length codes

	for _, sel := range u.sel[:u.nsub] {
		w.put(sel, 3)
	}

	for s, sel := range u.sel[:u.nsub] {
		if sel != 0 {
			w.put(u.sf[s], 6)
		}
	}

	for s, sel := range u.sel[:u.nsub] {
		if sel != 0 {
			w.putValues(sel, false, u.subband(s))
		}
	}
}

// bits returns the size of the unit.
func (u *unit) bits(side bool) int {
	var w bitWriter

	u.write(&w, side)

	return w.pos
}

// fit is a safety net. The allocation keeps to its budget, but if it didn't the
// unit would lose its top subbands, then its tonal components.
func (u *unit) fit(side bool, bits int) {
	for u.bits(side) > bits {
		if u.nsub == 1 {
			u.ngroups, u.ntones = 0, 0

			return
		}

		u.nsub--
		u.sel[u.nsub] = 0

		for u.nsub > 1 && u.sel[u.nsub-1] == 0 {
			u.nsub--
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}

	return 0
}
