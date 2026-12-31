package main

import (
	"encoding/binary"
	"math"
	"time"
)

// The picture and sound go to ffmpeg together, as one Matroska stream. With a pipe for each, ffmpeg can
// wait for more of one while the app waits to write the other. How much ffmpeg wants depends on its version.

// element is one piece of a Matroska file. IDs are listed at https://www.matroska.org/technical/elements.html
func element(id uint32, parts ...[]byte) []byte {
	size := 0
	for _, p := range parts {
		size += len(p)
	}
	out := elementStart(id, size)
	for _, p := range parts {
		out = append(out, p...)
	}
	return out
}

func elementStart(id uint32, size int) []byte {
	out := binary.BigEndian.AppendUint32(nil, id)
	for out[0] == 0 {
		out = out[1:]
	}
	return binary.BigEndian.AppendUint64(out, 1<<56|uint64(size))
}

func number(n uint64) []byte { return binary.BigEndian.AppendUint64(nil, n) }

func matroskaStart(s size) []byte {
	track := func(id, kind uint64, codec string, rest ...[]byte) []byte {
		return element(0xAE, append([][]byte{element(0xD7, number(id)), element(0x73C5, number(id)),
			element(0x83, number(kind)), element(0x86, []byte(codec))}, rest...)...)
	}
	picture := track(1, 1, "V_UNCOMPRESSED",
		element(0x23E383, number(uint64(time.Second)/uint64(s.fps))),
		element(0xE0, element(0xB0, number(uint64(s.w))), element(0xBA, number(uint64(s.h))), element(0x2EB524, []byte("I420"))))
	sound := track(2, 2, "A_PCM/INT/LIT",
		element(0xE1, element(0xB5, number(math.Float64bits(soundRate))), element(0x9F, number(2)), element(0x6264, number(16))))
	out := element(0x1A45DFA3, element(0x4282, []byte("matroska")))
	out = append(out, elementStart(0x18538067, 1<<56-1)...) // a live stream has no known length
	out = append(out, element(0x1549A966, element(0x2AD7B1, number(uint64(time.Millisecond))))...)
	return append(out, element(0x1654AE6B, picture, sound)...)
}

// matroskaStep is everything for one step except the picture itself, which must follow it.
func matroskaStep(at time.Duration, samples []stereo, pictureBytes int) []byte {
	block := func(track byte) []byte { return []byte{0x80 | track, 0, 0, 0x80} }
	sound := block(2)
	for _, v := range samples {
		sound = binary.LittleEndian.AppendUint16(sound, uint16(v[0]))
		sound = binary.LittleEndian.AppendUint16(sound, uint16(v[1]))
	}
	body := element(0xE7, number(uint64(at.Milliseconds())))
	body = append(body, element(0xA3, sound)...)
	body = append(body, elementStart(0xA3, 4+pictureBytes)...)
	body = append(body, block(1)...)
	return append(elementStart(0x1F43B675, len(body)+pictureBytes), body...)
}
