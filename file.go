// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
)

const (
	formatTag = 0x0270
	formatLen = 32
	factLen   = 8
	headerLen = 12 + 8 + formatLen + 8 + factLen + 8
)

// FileWriter encodes PCM as an .at3 file, which is a RIFF/WAVE file.
type FileWriter struct {
	*Writer

	ws io.WriteSeeker
}

// NewFileWriter returns a [FileWriter] that writes to ws, starting where it is
// now. The caller must call Close to finish the file, as the header holds the
// length of the audio.
func NewFileWriter(ws io.WriteSeeker, f Format) (*FileWriter, error) {
	w, err := NewWriter(ws, f)
	if err != nil {
		return nil, err
	}

	if _, err := ws.Write(make([]byte, headerLen)); err != nil {
		return nil, fmt.Errorf("atrac3: error writing header: %w", err)
	}

	return &FileWriter{Writer: w, ws: ws}, nil
}

// Close encodes what is left and writes the header. It doesn't close the
// underlying writer. See [Writer.Close] for its errors. It also returns
// [ErrLong] if the audio is too long for the header.
func (w *FileWriter) Close() error {
	if w.closed {
		return w.err
	}

	if err := w.Writer.Close(); err != nil {
		return err
	}

	w.err = w.finish()

	return w.err
}

func (w *FileWriter) finish() error {
	size := w.frames() * int64(w.info.frameSize)
	if size > math.MaxUint32-FrameSamples || w.samples > math.MaxUint32 {
		return ErrLong
	}

	if _, err := w.ws.Seek(-size-headerLen, io.SeekCurrent); err != nil {
		return fmt.Errorf("atrac3: error seeking to header: %w", err)
	}

	_, err := w.ws.Write(w.header(uint32(size))) //nolint:gosec
	_, seekErr := w.ws.Seek(size, io.SeekCurrent)

	if err := errors.Join(err, seekErr); err != nil {
		return fmt.Errorf("atrac3: error writing header: %w", err)
	}

	return nil
}

//nolint:gosec
func (w *FileWriter) header(size uint32) []byte {
	le := binary.LittleEndian
	joint := uint16(btoi(w.info.joint))
	channels, frameSize := w.info.channels, w.info.frameSize

	b := append(make([]byte, 0, headerLen), "RIFF"...)
	b = le.AppendUint32(b, headerLen-8+size)
	b = append(b, "WAVEfmt "...)
	b = le.AppendUint32(b, formatLen)
	b = le.AppendUint16(b, formatTag)
	b = le.AppendUint16(b, uint16(channels))
	b = le.AppendUint32(b, SampleRate)
	b = le.AppendUint32(b, uint32((frameSize*SampleRate+FrameSamples/2)/FrameSamples)) // bytes a second
	b = le.AppendUint16(b, uint16(frameSize))
	b = le.AppendUint16(b, 0)  // bits in a sample
	b = le.AppendUint16(b, 14) // size of the rest
	b = le.AppendUint16(b, 1)
	b = le.AppendUint32(b, uint32(FrameSamples*bytesPerSample*channels))
	b = le.AppendUint16(b, joint)
	b = le.AppendUint16(b, joint)
	b = le.AppendUint16(b, 1) // frame factor
	b = le.AppendUint16(b, 0)
	b = append(b, "fact"...)
	b = le.AppendUint32(b, factLen)
	b = le.AppendUint32(b, uint32(w.samples))
	b = le.AppendUint32(b, FrameSamples) // the decoder's delay, without the filter bank's
	b = append(b, "data"...)

	return le.AppendUint32(b, size)
}
