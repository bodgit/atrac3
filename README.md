[![GitHub release](https://img.shields.io/github/v/release/bodgit/atrac3)](https://github.com/bodgit/atrac3/releases)
[![Build Status](https://img.shields.io/github/actions/workflow/status/bodgit/atrac3/build.yml?branch=main)](https://github.com/bodgit/atrac3/actions?query=workflow%3ABuild)
[![Coverage Status](https://coveralls.io/repos/github/bodgit/atrac3/badge.svg?branch=main)](https://coveralls.io/github/bodgit/atrac3?branch=main)
[![GoDoc](https://godoc.org/github.com/bodgit/atrac3?status.svg)](https://godoc.org/github.com/bodgit/atrac3)
![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/bodgit/atrac3)

# atrac3

A Golang encoder for ATRAC3, the audio format of MiniDisc LP and of the music
in many PSP and PlayStation games. It is a port of the ATRAC3 part of
[openat3](https://github.com/nba28/openat3) (at commit `acee533`).

```golang
w, err := atrac3.NewFileWriter(f, atrac3.LP2)
if err != nil {
	return err
}

if _, err := io.Copy(w, pcm); err != nil {
	return err
}

return w.Close()
```

The input is raw PCM as on a CD: 44,100 Hz, signed 16-bit, little-endian and
interleaved. `NewFileWriter` writes an `.at3` file. `NewWriter` writes the same
frames without a header.

| Format | Bitrate | Channels |
|---|---|---|
| `LP2` | 132 kbps | Stereo |
| `Stereo105` | 105 kbps | Stereo |
| `LP4` | 66 kbps | Joint stereo |
| `Mono66` | 66 kbps | Mono |
| `Mono52` | 52 kbps | Mono |

There is no decoder, and openat3's support for ATRAC3plus, loops and `.oma`
files hasn't been ported.

## Licence

Like openat3, this module is licensed under the GNU Lesser General Public
License, version 2.1 or later. The tables of the format come from
[FFmpeg](https://ffmpeg.org), under the same licence; see `tables.go` for their
authors.
