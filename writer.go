// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

import (
	"encoding/binary"
	"fmt"
	"io"
)

const (
	bytesPerSample = 2

	// The encoder is given silence first, which with its own delay lines the
	// audio up as decoders expect. The first blocks give no frame.
	leadIn      = FrameSamples - (Delay - FrameSamples)
	emptyBlocks = 2

	// A last block at least this full needs one more frame after it.
	lateSample = 886
)

// Writer encodes PCM as bare ATRAC3 frames, without a header.
type Writer struct {
	w       io.Writer
	enc     *encoder
	info    formatInfo
	in      [][FrameSamples]float32
	fill    int   // samples in the block
	blocks  int64 // blocks encoded
	samples int64
	partial []byte // an incomplete sample
	closed  bool
	err     error
}

// NewWriter returns a [Writer] that writes frames of the format f to w. The
// caller must call Close to get the last frames.
func NewWriter(w io.Writer, f Format) (*Writer, error) {
	info, ok := f.info()
	if !ok {
		return nil, ErrFormat
	}

	return &Writer{
		w:       w,
		enc:     newEncoder(info),
		info:    info,
		in:      make([][FrameSamples]float32, info.channels),
		fill:    leadIn,
		partial: make([]byte, 0, bytesPerSample*info.channels),
	}, nil
}

// Write encodes PCM: signed 16-bit little-endian samples, left before right in
// stereo. It can be given any number of bytes.
func (w *Writer) Write(p []byte) (int, error) {
	if w.closed {
		return 0, ErrClosed
	}

	size, n := cap(w.partial), 0

	if len(w.partial) > 0 {
		n = min(size-len(w.partial), len(p))
		w.partial = append(w.partial, p[:n]...)

		if len(w.partial) < size {
			return n, w.err
		}

		w.add(w.partial)
		w.partial = w.partial[:0]
	}

	for w.err == nil && len(p)-n >= size {
		w.add(p[n:][:size])
		n += size
	}

	if w.err != nil {
		return n, w.err
	}

	w.partial = append(w.partial, p[n:]...)

	return len(p), nil
}

// Close encodes what is left and writes the last frames. It doesn't close the
// underlying writer. It returns [ErrShort] if there wasn't enough audio, and
// [io.ErrUnexpectedEOF] if it ended in the middle of a sample.
func (w *Writer) Close() error {
	if w.closed {
		return w.err
	}

	w.closed = true

	switch {
	case w.err != nil:
		return w.err
	case len(w.partial) > 0:
		w.err = io.ErrUnexpectedEOF
	case w.samples < MinSamples:
		w.err = ErrShort
	}

	if w.err != nil {
		return w.err
	}

	// Finish the last block, then flush the delay with silence.
	last, more := w.fill, 2
	if last == 0 {
		last = FrameSamples
	} else {
		more++
	}

	if last >= lateSample {
		more++
	}

	for range more {
		w.flush()
	}

	return w.err
}

// add takes one sample of every channel.
func (w *Writer) add(p []byte) {
	for c := range w.in {
		w.in[c][w.fill] = float32(int16(binary.LittleEndian.Uint16(p[bytesPerSample*c:]))) //nolint:gosec
	}

	w.samples++

	if w.fill++; w.fill == FrameSamples {
		w.flush()
	}
}

// flush encodes the block, which may be only partly filled.
func (w *Writer) flush() {
	frame := w.enc.encode(w.in)
	w.blocks++
	w.fill = 0

	for c := range w.in {
		clear(w.in[c][:])
	}

	if w.blocks <= emptyBlocks || w.err != nil {
		return
	}

	if _, err := w.w.Write(frame); err != nil {
		w.err = fmt.Errorf("atrac3: error writing frame: %w", err)
	}
}

// frames returns the number of frames written.
func (w *Writer) frames() int64 {
	return max(w.blocks-emptyBlocks, 0)
}
