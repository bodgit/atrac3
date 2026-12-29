// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3

// bitWriter writes bits, most significant first. Without a buffer it only
// counts them.
type bitWriter struct {
	buf []byte
	pos int
}

// put writes the low n bits of v.
func (w *bitWriter) put(v, n int) {
	if w.pos+n > 8*len(w.buf) {
		w.pos += n

		return
	}

	for n > 0 {
		room := 8 - w.pos&7
		k := min(n, room)

		w.buf[w.pos>>3] |= byte(v >> (n - k) & (1<<k - 1) << (room - k)) //nolint:gosec
		w.pos += k
		n -= k
	}
}
