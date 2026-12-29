// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3_test

import (
	"bytes"
	"fmt"

	"github.com/bodgit/atrac3"
)

func Example() {
	pcm := make([]byte, 4*atrac3.SampleRate) // a second of stereo silence

	var frames bytes.Buffer

	w, err := atrac3.NewWriter(&frames, atrac3.LP2)
	if err != nil {
		panic(err)
	}

	if _, err := w.Write(pcm); err != nil {
		panic(err)
	}

	if err := w.Close(); err != nil {
		panic(err)
	}

	fmt.Println(frames.Len()/atrac3.LP2.FrameSize(), "frames")
	// Output: 45 frames
}
