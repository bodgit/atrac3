// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

// Package atrac3 encodes audio as ATRAC3, the format of MiniDisc LP and of
// the compressed music in many PSP and PlayStation games. It is a port of the
// ATRAC3 part of openat3. It can't decode, and it doesn't do ATRAC3plus.
//
// A [Writer] takes PCM and writes bare frames. A [FileWriter] writes the same
// frames as an .at3 file, which most players can read. The PCM is always
// 44,100 Hz, signed 16-bit, little-endian and interleaved, as on a CD.
package atrac3

import (
	"errors"
	"fmt"
)

const (
	// SampleRate is the sample rate of the audio.
	SampleRate = 44100
	// FrameSamples is the number of samples of each channel in a frame.
	FrameSamples = 1024
	// MinSamples is the smallest number of samples of each channel that can
	// be encoded.
	MinSamples = 6144
	// Delay is the number of samples a decoder gives before the first sample
	// of the input.
	Delay = 1093
)

var (
	// ErrFormat is returned for a [Format] that doesn't exist.
	ErrFormat = errors.New("atrac3: unknown format")
	// ErrShort is returned for audio with fewer than [MinSamples] samples.
	ErrShort = errors.New("atrac3: audio is too short")
	// ErrLong is returned for audio that is too long for an .at3 file.
	ErrLong = errors.New("atrac3: audio is too long for the file")
	// ErrClosed is returned when writing after Close.
	ErrClosed = errors.New("atrac3: write after close")
)

// Format is a bitrate and a number of channels.
type Format int

const (
	// LP2 is stereo at 132 kbps, as used for the CD audio of PS1 games.
	LP2 Format = iota
	// LP4 is joint stereo at 66 kbps.
	LP4
	// Stereo105 is stereo at 105 kbps.
	Stereo105
	// Mono66 is mono at 66 kbps.
	Mono66
	// Mono52 is mono at 52 kbps.
	Mono52
)

type formatInfo struct {
	kbps, channels, frameSize int
	joint                     bool
}

// Bitrate returns the nominal bitrate in kbps, or 0 for an unknown format.
func (f Format) Bitrate() int {
	info, _ := f.info()

	return info.kbps
}

// Channels returns the number of channels, or 0 for an unknown format.
func (f Format) Channels() int {
	info, _ := f.info()

	return info.channels
}

// FrameSize returns the size of a frame in bytes, or 0 for an unknown format.
func (f Format) FrameSize() int {
	info, _ := f.info()

	return info.frameSize
}

// String describes the format.
func (f Format) String() string {
	info, ok := f.info()

	switch {
	case !ok:
		return fmt.Sprintf("Format(%d)", int(f))
	case info.joint:
		return fmt.Sprintf("%d kbps joint stereo", info.kbps)
	case info.channels == 1:
		return fmt.Sprintf("%d kbps mono", info.kbps)
	default:
		return fmt.Sprintf("%d kbps stereo", info.kbps)
	}
}

func (f Format) info() (formatInfo, bool) {
	switch f {
	case LP2:
		return formatInfo{kbps: 132, channels: 2, frameSize: 384}, true
	case LP4:
		return formatInfo{kbps: 66, channels: 2, frameSize: 192, joint: true}, true
	case Stereo105:
		return formatInfo{kbps: 105, channels: 2, frameSize: 304}, true
	case Mono66:
		return formatInfo{kbps: 66, channels: 1, frameSize: 192}, true
	case Mono52:
		return formatInfo{kbps: 52, channels: 1, frameSize: 152}, true
	default:
		return formatInfo{}, false
	}
}
