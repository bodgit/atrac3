// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

import "slices"

const (
	// quickScale is the gain of the filter bank for the lower bitrates.
	quickScale = float32(0.9998721)

	jointHeader = 12 // bits of the weight and the modes
	midBits     = 1477
	midBaseBits = 1133
)

type (
	bandSamples [numBands][bandSize]float32
	bandPeaks   [numBands]peaks
	bandGains   [numBands]gainPoints
)

// channel is the state of a channel. The transform needs the next block for
// the gain control, so a frame is a block behind the input.
type channel struct {
	qmf         qmfBank
	block       bandSamples // previous block
	gained      bandSamples // the one before, gain controlled
	raw         bandSamples // the one before, as it was
	peaks       bandPeaks   // of the previous block
	olderPeaks  bandPeaks   // of the one before
	gain        bandGains   // of the previous block, for this frame
	gainBefore  bandGains   // of the previous frame
	spec, plain bandSamples
}

func (c *channel) spectrum() *[FrameSamples]float32 {
	return flatten(&c.spec)
}

func flatten(b *bandSamples) *[FrameSamples]float32 {
	var x [FrameSamples]float32

	for i := range b {
		copy(x[bandSize*i:], b[i][:])
	}

	return &x
}

// encoder makes frames from blocks of 1024 samples.
type encoder struct {
	info     formatInfo
	fine     bool
	channels []*channel
	joint    *jointStereo
	mdct     *mdct
}

func newEncoder(info formatInfo) *encoder {
	e := &encoder{
		info: info,
		fine: info.frameSize*8/info.channels == fullBits && !info.joint,
		mdct: newMDCT(),
	}

	for range info.channels {
		e.channels = append(e.channels, new(channel))
	}

	if info.joint {
		e.joint = newJointStereo()
	}

	return e
}

// encode takes a block for each channel and returns the next frame. The first
// frame means nothing.
func (e *encoder) encode(in [][FrameSamples]float32) []byte {
	blocks := make([]bandSamples, len(e.channels))

	for i, c := range e.channels {
		c.qmf.analyse(&in[i], (*[numBands][bandSize]float32)(&blocks[i]))

		if !e.fine {
			for b := range blocks[i] {
				for t := range blocks[i][b] {
					blocks[i][b][t] *= quickScale
				}
			}
		}
	}

	if e.joint != nil {
		e.joint.process((*[numBands][bandSize]float32)(&blocks[0]), (*[numBands][bandSize]float32)(&blocks[1]))
	}

	for i, c := range e.channels {
		e.analyse(c, &blocks[i], e.joint != nil && i == 1)
	}

	frame := make([]byte, e.info.frameSize)

	if e.joint != nil {
		e.writeJoint(frame)

		return frame
	}

	size := len(frame) / len(e.channels)
	for i, c := range e.channels {
		u := e.allocate(c, 28, 8*size)
		u.write(&bitWriter{buf: frame[size*i:][:size]}, false)
	}

	return frame
}

func (e *encoder) allocate(c *channel, bandwidth, bits int) *unit {
	var u *unit

	if e.fine {
		u = allocateFine(c.spectrum(), fineInput{
			plain:  flatten(&c.plain),
			gain:   (*[numBands]gainPoints)(&c.gain),
			gained: (*[numBands]gainPoints)(&c.gainBefore),
		})
	} else {
		u = allocateQuick(c.spectrum(), quickInput{
			budget:    bits - unitHeader,
			bandwidth: bandwidth,
			trimBands: true,
			wasGained: c.gainBefore[0].n > 0,
			gain:      (*[numBands]gainPoints)(&c.gain),
		})
	}

	u.fit(false, bits)

	return u
}

// analyse does the gain control and transform of a channel. The side channel
// of joint stereo has its own rules.
func (e *encoder) analyse(c *channel, block *bandSamples, side bool) {
	var next bandPeaks

	for b := range block {
		next[b] = makePeaks(&block[b])
	}

	c.gainBefore = c.gain

	if e.fine {
		c.detectFine(&next)
	} else {
		e.detectQuick(c, &next, side)
	}

	for b := range block {
		var (
			curve [bandSize]float32
			x     [2 * bandSize]float32
		)

		first := c.gain[b].first()
		c.gain[b].curve(&curve)

		for t := range bandSize {
			x[t] = c.gained[b][t] * first
			c.gained[b][t] = c.block[b][t] * curve[t]
			x[bandSize+t] = c.gained[b][t]
		}

		e.transform(b, &x, &c.spec[b])

		if e.fine {
			copy(x[:], c.raw[b][:])
			copy(x[bandSize:], c.block[b][:])
			e.transform(b, &x, &c.plain[b])
		}
	}

	c.raw, c.block = c.block, *block
	c.olderPeaks, c.peaks = c.peaks, next
}

// transform does the MDCT of a band. The odd bands are stored backwards.
func (e *encoder) transform(b int, x *[2 * bandSize]float32, out *[bandSize]float32) {
	e.mdct.forward(x, out)

	if b%2 == 1 {
		slices.Reverse(out[:])
	}
}

func (c *channel) detectFine(next *bandPeaks) {
	for b := range numBands {
		c.gain[b] = detect(join(&c.peaks[b], &next[b]), &c.olderPeaks[b], &c.gainBefore[b])
	}

	low := &c.gain[1]
	if !c.canBorrow() || low.drop() < 2 {
		return
	}

	if largest(c.olderPeaks[0][:]) <= fullScale && largest(c.peaks[0][:low.loc[0]+1]) <= fullScale {
		c.gain[0] = borrowed(low)
	}
}

func (e *encoder) detectQuick(c *channel, next *bandPeaks, side bool) {
	for b := range numBands {
		d := quickDetector{
			p:      join(&c.peaks[b], &next[b]),
			prev:   &c.olderPeaks[b],
			end:    2*peaksPerBlock - 8*b,
			factor: 1.6,
		}

		if side {
			d.end, d.factor = e.joint.lookAhead(b)
		}

		c.gain[b] = d.detect()
	}

	if low := &c.gain[1]; !side && c.canBorrow() && low.span() >= 2 && largest(c.peaks[0][:]) <= fullScale {
		c.gain[0] = borrowed(low)
	}
}

// canBorrow returns whether band 0 may take a point from band 1.
func (c *channel) canBorrow() bool {
	return c.gain[0].n == 0 && c.gainBefore[0].n == 0 && c.gain[1].n > 0
}

// writeJoint writes a frame of joint stereo. The side unit runs backwards from
// the end of the frame.
func (e *encoder) writeJoint(frame []byte) {
	budget := e.midBudget()
	mid := e.allocate(e.channels[0], 27, budget+unitHeader)
	w := bitWriter{buf: frame}
	mid.write(&w, false)

	rest := frame[(w.pos+7)/8:]
	bits := 8*len(rest) - jointHeader
	c := e.channels[1]
	side := allocateQuick(c.spectrum(), quickInput{
		budget:    bits - 15,
		bandwidth: 12,
		side:      true,
		trimBands: e.joint.weightWritten&7 == flatWeight,
		wasGained: c.gainBefore[0].n > 0,
		gain:      (*[numBands]gainPoints)(&c.gain),
	})
	side.fit(true, bits)

	w = bitWriter{buf: rest}
	w.put(e.joint.weightWritten, 4)

	for _, code := range e.joint.code {
		w.put(code, 2)
	}

	side.write(&w, true)
	slices.Reverse(rest)
}

// volume returns the sum of the subbands' peaks, weighted by their width.
func volume(spec *[FrameSamples]float32, n int) float64 {
	var sum float64

	for s := range n {
		sum += float64(float32(subbandWidth(s)) * peak(spec[subbands[s]:subbands[s+1]]))
	}

	return sum
}

// extraBits returns how many more bits the mid channel gets if the side channel
// is much quieter.
func extraBits(mid, side float64) float64 {
	const extra = midBits - midBaseBits

	share := (mid - side) / (2 * mid)

	switch {
	case 12*side <= mid:
		return extra
	case 10*side < mid:
		return share * (extra * 3 / 2)
	case 5*side < mid:
		return share * (extra * 5 / 4)
	default:
		return share * extra
	}
}

// midBudget returns the bits for the mid channel, going by how loud the two
// are.
func (e *encoder) midBudget() int {
	joint := e.joint.code[0] == jointMode
	mid := volume(e.channels[0].spectrum(), 19)
	side := volume(e.channels[1].spectrum(), 12)
	factor := 3.0

	if joint {
		side *= 2
	} else {
		side *= 4
		factor = 6
	}

	switch {
	case side < 1 || (!joint && side < 4):
		return midBits
	case e.channels[1].gain[0].n == 0 && factor*side < mid:
		return midBaseBits + int(extraBits(mid, side))/8*8
	case side < mid && joint:
		return midBaseBits + int((mid-side)/(10*mid)*(midBits-midBaseBits))/8*8
	default:
		return midBaseBits
	}
}
