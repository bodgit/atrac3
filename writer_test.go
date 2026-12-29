// Copyright (c) the openat3 contributors.
// Go port copyright (c) 2026 Matt Dainty.
// SPDX-License-Identifier: LGPL-2.1-or-later

package atrac3_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/bodgit/atrac3"
)

const headerSize = 76

var errWrite = errors.New("write failed")

// signal returns PCM that is the same everywhere, as it only uses integers:
// triangle waves which change pitch, bursts of noise and some silence.
func signal(samples, channels int) []byte {
	pcm := make([]byte, 0, 2*samples*channels)
	seed := uint32(1)

	for i := range samples {
		for c := range channels {
			period := 40 + 30*c + i/4096*7
			v := (i%period*2 - period) * 9000 / period

			seed = seed*1664525 + 1013904223
			if i/1500%4 == c {
				v += int(seed>>16)%12000 - 6000
			}

			if i/8192%5 == 3 {
				v = 0
			}

			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(v)))
		}
	}

	return pcm
}

func encode(t *testing.T, f atrac3.Format, pcm []byte) []byte {
	t.Helper()

	var b bytes.Buffer

	w, err := atrac3.NewWriter(&b, f)
	if err != nil {
		t.Fatal(err)
	}

	if n, err := w.Write(pcm); err != nil || n != len(pcm) {
		t.Fatalf("Write() = %d, %v", n, err)
	}

	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	return b.Bytes()
}

func formats() []atrac3.Format {
	return []atrac3.Format{atrac3.LP2, atrac3.LP4, atrac3.Stereo105, atrac3.Mono66, atrac3.Mono52}
}

// TestFileWriter compares whole files with those of the original encoder.
func TestFileWriter(t *testing.T) {
	t.Parallel()

	tables := []struct {
		format atrac3.Format
		sha256 string
	}{
		{atrac3.LP2, "be044b33b0041c9914382daab5c83b0a132ea8eda1dd7c1f1eb8060893f5575d"},
		{atrac3.LP4, "cfe7b1c345c155a5ac5d3f05ec51116609a38c187d7681498948612cea9332ac"},
		{atrac3.Stereo105, "43c16273a1ba0f3076832cdd9d8c7cab650f67068bfbf68288074f927c1a6deb"},
		{atrac3.Mono66, "3d5ad0a8541dbfa246bf3a799136652d014e855e02d995d9ac897db0b210ec9b"},
		{atrac3.Mono52, "487b556cade18c5a330291a9094ea2dd83211476724886bad55831946e233603"},
	}

	for _, table := range tables {
		t.Run(table.format.String(), func(t *testing.T) {
			t.Parallel()

			pcm := signal(100000, table.format.Channels())

			f, err := os.Create(filepath.Join(t.TempDir(), "test.at3"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close() //nolint:errcheck

			w, err := atrac3.NewFileWriter(f, table.format)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := w.Write(pcm); err != nil {
				t.Fatal(err)
			}

			if err := w.Close(); err != nil {
				t.Fatal(err)
			}

			got, err := os.ReadFile(f.Name())
			if err != nil {
				t.Fatal(err)
			}

			if sum := sha256.Sum256(got); hex.EncodeToString(sum[:]) != table.sha256 {
				t.Errorf("wrong output: %x", sum)
			}

			if !bytes.Equal(got[headerSize:], encode(t, table.format, pcm)) {
				t.Error("Writer and FileWriter differ")
			}
		})
	}
}

// TestWriterLength checks the number of frames around the points where one
// more is needed. The numbers come from the original encoder.
func TestWriterLength(t *testing.T) {
	t.Parallel()

	for samples, frames := range map[int]int{
		6144: 8, 7098: 8, 7099: 9, 7237: 9, 7238: 9, 8122: 9, 8123: 10,
	} {
		if n := len(encode(t, atrac3.LP2, signal(samples, 2))) / atrac3.LP2.FrameSize(); n != frames {
			t.Errorf("%d samples gave %d frames, want %d", samples, n, frames)
		}
	}
}

func TestWriterChunks(t *testing.T) {
	t.Parallel()

	pcm := signal(9000, 2)
	want := encode(t, atrac3.LP2, pcm)

	for _, size := range []int{1, 3, 4, 7, 4095} {
		var b bytes.Buffer

		w, err := atrac3.NewWriter(&b, atrac3.LP2)
		if err != nil {
			t.Fatal(err)
		}

		for i := 0; i < len(pcm); i += size {
			if n, err := w.Write(pcm[i:min(i+size, len(pcm))]); err != nil || n != min(size, len(pcm)-i) {
				t.Fatalf("Write() = %d, %v", n, err)
			}
		}

		if err := w.Close(); err != nil {
			t.Fatal(err)
		}

		if !bytes.Equal(b.Bytes(), want) {
			t.Errorf("writing %d bytes at a time gave something else", size)
		}
	}
}

type failWriter struct {
	left int
}

func (w *failWriter) Write(p []byte) (int, error) {
	if w.left == 0 {
		return 0, errWrite
	}

	w.left--

	return len(p), nil
}

func (w *failWriter) Seek(int64, int) (int64, error) {
	return 0, errWrite
}

func TestWriterErrors(t *testing.T) {
	t.Parallel()

	tables := []struct {
		name  string
		pcm   []byte
		left  int
		write error
		close error
	}{
		{name: "empty", left: 100, close: atrac3.ErrShort},
		{name: "short", pcm: signal(atrac3.MinSamples-1, 2), left: 100, close: atrac3.ErrShort},
		{name: "partial", pcm: signal(atrac3.MinSamples+1, 2)[1:], left: 100, close: io.ErrUnexpectedEOF},
		{name: "write", pcm: signal(20000, 2), left: 3, write: errWrite, close: errWrite},
		{name: "last write", pcm: signal(atrac3.MinSamples, 2), left: 6, close: errWrite},
	}

	for _, table := range tables {
		t.Run(table.name, func(t *testing.T) {
			t.Parallel()

			w, err := atrac3.NewWriter(&failWriter{left: table.left}, atrac3.LP2)
			if err != nil {
				t.Fatal(err)
			}

			if _, err := w.Write(table.pcm); !errors.Is(err, table.write) {
				t.Errorf("Write() = %v, want %v", err, table.write)
			}

			for range 2 {
				if err := w.Close(); !errors.Is(err, table.close) {
					t.Errorf("Close() = %v, want %v", err, table.close)
				}
			}

			if _, err := w.Write(nil); !errors.Is(err, atrac3.ErrClosed) {
				t.Errorf("Write() after Close() = %v", err)
			}
		})
	}
}

func TestFileWriterErrors(t *testing.T) {
	t.Parallel()

	if _, err := atrac3.NewFileWriter(new(failWriter), atrac3.LP2); !errors.Is(err, errWrite) {
		t.Errorf("NewFileWriter() = %v", err)
	}

	w, err := atrac3.NewFileWriter(&failWriter{left: 100}, atrac3.LP2)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := w.Write(signal(atrac3.MinSamples, 2)); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err := w.Close(); !errors.Is(err, errWrite) {
			t.Errorf("Close() = %v", err)
		}
	}
}

func TestFormat(t *testing.T) {
	t.Parallel()

	if s := atrac3.LP4.String(); s != "66 kbps joint stereo" {
		t.Errorf("String() = %q", s)
	}

	bad := atrac3.Format(-1)
	if bad.Bitrate() != 0 || bad.Channels() != 0 || bad.FrameSize() != 0 || bad.String() != "Format(-1)" {
		t.Error("an unknown format has properties")
	}

	if _, err := atrac3.NewWriter(io.Discard, bad); !errors.Is(err, atrac3.ErrFormat) {
		t.Errorf("NewWriter() = %v", err)
	}

	if _, err := atrac3.NewFileWriter(new(failWriter), bad); !errors.Is(err, atrac3.ErrFormat) {
		t.Errorf("NewFileWriter() = %v", err)
	}
}

// FuzzWriter repeats the data until it is long enough, and checks every frame
// starts as it should.
func FuzzWriter(f *testing.F) {
	f.Add([]byte{0, 128, 255, 127}, 1)
	f.Add([]byte{1}, 2000)
	f.Add(signal(3000, 2), 1)

	f.Fuzz(func(t *testing.T, data []byte, hold int) {
		if len(data) == 0 {
			return
		}

		hold = max(1, min(hold, 4000))
		pcm := make([]byte, 4*9000)

		for i := range pcm {
			pcm[i] = data[i/4/hold*4%len(data)+min(i%4, len(data)-1-i/4/hold*4%len(data))]
		}

		for _, format := range formats() {
			size := format.FrameSize()
			out := encode(t, format, pcm)

			if len(out)%size != 0 {
				t.Fatalf("%v: %d bytes", format, len(out))
			}

			for i := 0; i < len(out); i += size {
				if out[i]>>2 != 0x28 {
					t.Fatalf("%v: bad frame at %d", format, i)
				}
			}
		}
	})
}

func BenchmarkWriter(b *testing.B) {
	pcm := signal(atrac3.SampleRate, 2)

	w, err := atrac3.NewWriter(io.Discard, atrac3.LP2)
	if err != nil {
		b.Fatal(err)
	}

	b.SetBytes(int64(len(pcm)))

	for b.Loop() {
		if _, err := w.Write(pcm); err != nil {
			b.Fatal(err)
		}
	}
}
