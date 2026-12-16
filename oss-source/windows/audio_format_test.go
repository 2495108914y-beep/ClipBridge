package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"math"
	"testing"
)

func fixtureFormat(rate int, channels, bits, tag uint16, ext bool) []byte {
	out := make([]byte, 18)
	if ext {
		out = make([]byte, 40)
	}
	le := binary.LittleEndian
	le.PutUint16(out, tag)
	le.PutUint16(out[2:], channels)
	le.PutUint32(out[4:], uint32(rate))
	le.PutUint16(out[12:], channels*bits/8)
	le.PutUint16(out[14:], bits)
	if ext {
		le.PutUint16(out, extensibleTag)
		le.PutUint16(out[16:], 22)
		le.PutUint16(out[18:], bits)
		le.PutUint16(out[24:], tag)
		copy(out[26:], "\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71")
	}
	return out
}
func TestMixFormatsConvertible(t *testing.T) {
	for _, rate := range []int{44100, 48000, 96000} {
		for _, tc := range []struct {
			channels, bits, kind uint16
			ext                  bool
			src, want            []byte
		}{
			{2, 16, pcmTag, false, []byte{0x34, 0x12, 0xbc, 0xfa}, []byte{0x34, 0x12, 0xbc, 0xfa}},
			{1, 24, pcmTag, true, []byte{0xb9, 0x98, 0xf2}, []byte{0x98, 0xf2, 0x98, 0xf2}},
			{2, 32, pcmTag, true, []byte{0x27, 0x00, 0x17, 0x11, 0x01, 0x5a, 0x29, 0xeb}, []byte{0x17, 0x11, 0x29, 0xeb}},
			{1, 32, floatTag, true, []byte{0, 0, 0, 63}, []byte{0, 64, 0, 64}},
		} {
			f, e := parseMixFormat(fixtureFormat(rate, tc.channels, tc.bits, tc.kind, tc.ext))
			if e != nil || f.rate != rate {
				t.Fatal(f, e)
			}
			b, sound, e := f.packet(tc.src, 1, false)
			if e != nil || !sound || len(b) != 8 || binary.BigEndian.Uint32(b) != 4 || !bytes.Equal(b[4:], tc.want) {
				t.Fatal(b, sound, e)
			}
			b, sound, e = f.packet(nil, 1, true)
			if e != nil || sound || !bytes.Equal(b[4:], make([]byte, 4)) {
				t.Fatal(b, sound, e)
			}
			b, sound, e = f.packet(make([]byte, f.stride), 1, false)
			if e != nil || sound || !bytes.Equal(b[4:], make([]byte, 4)) {
				t.Fatal(b, sound, e)
			}
		}
	}
}
func TestMixBadFormatsAndValidBitPosition(t *testing.T) {
	for _, bad := range [][]byte{nil, fixtureFormat(192000, 2, 32, pcmTag, false),
		fixtureFormat(48000, 16, 32, pcmTag, true), fixtureFormat(48000, 2, 24, floatTag, true),
		fixtureFormat(48000, 2, 16, pcmTag, true)[:20]} {
		if _, e := parseMixFormat(bad); !errors.Is(e, errAudioFormat) {
			t.Fatal(e)
		}
	}
	m := fixtureFormat(48000, 1, 32, pcmTag, true)
	binary.LittleEndian.PutUint16(m[18:], 24)
	f, e := parseMixFormat(m)
	if e != nil {
		t.Fatal(e)
	}
	b, sound, e := f.packet([]byte{0, 0x48, 0, 0xc0}, 1, false)
	if e != nil || !sound || !bytes.Equal(b[4:], []byte{0, 0xc0, 0, 0xc0}) {
		t.Fatal(b, sound, e)
	}
	m = fixtureFormat(48000, 1, 32, floatTag, true)
	f, e = parseMixFormat(m)
	if e != nil {
		t.Fatal(e)
	}
	src := make([]byte, 4)
	binary.LittleEndian.PutUint32(src, math.Float32bits(float32(math.NaN())))
	b, sound, e = f.packet(src, 1, false)
	if e != nil || sound || !bytes.Equal(b[4:], make([]byte, 4)) {
		t.Fatal(b, sound, e)
	}
}

func surroundFixture(channels uint16, mask uint32, bits, tag uint16) []byte {
	out := fixtureFormat(48000, channels, bits, tag, true)
	binary.LittleEndian.PutUint32(out[20:], mask)
	binary.LittleEndian.PutUint32(out[8:], 48000*uint32(channels)*uint32(bits)/8)
	return out
}
func pcmPair(out []byte, at int) (int16, int16) {
	return int16(binary.LittleEndian.Uint16(out[4+at*4:])), int16(binary.LittleEndian.Uint16(out[6+at*4:]))
}
func floatFrame(src []byte, channels ...float32) {
	for i, v := range channels {
		binary.LittleEndian.PutUint32(src[i*4:], math.Float32bits(v))
	}
}
func nearPCM(t *testing.T, actual int16, target float64) {
	t.Helper()
	if math.Abs(float64(actual)-target*32768) > 1 {
		t.Fatalf("PCM %d != %0.4f ± 1", actual, target*32768)
	}
}

func TestMixHECATEG6ProFloat71(t *testing.T) {
	const frames = 960 // Typical 20 ms chunk at 48 kHz
	f, e := parseMixFormat(surroundFixture(8, 0x63f, 32, floatTag))
	if e != nil || f.assumedMask || f.rate != 48000 || f.channels != 8 || f.stride != 32 || f.channelMask != 0x63f || !f.floating {
		t.Fatalf("unrecognized HECATE format: %+v %v", f, e)
	}
	// Independent reference weights for 7.1 standard, in actual interleaved order.
	want := [8][2]float64{{1, 0}, {0, 1}, {math.Sqrt(0.5), math.Sqrt(0.5)}, {0, 0}, {0.5, 0}, {0, 0.5}, {0.5, 0}, {0, 0.5}}
	scale := 0.9 / (2 + math.Sqrt(0.5))
	samples := make([]byte, frames*32)
	// Verify the entire packet, using position/time dependent samples, not
	// uniform values which would hide channel mapping and stride bugs.
	for i := 0; i < frames; i++ {
		for ch := 0; ch < 8; ch++ {
			v := float32(0.4 * math.Sin(2*math.Pi*float64(110*(ch+1))*float64(i)/48000))
			binary.LittleEndian.PutUint32(samples[i*32+ch*4:], math.Float32bits(v))
		}
	}
	b, signal, e := f.packet(samples, frames, false)
	if e != nil || !signal || len(b) != 3844 || binary.BigEndian.Uint32(b) != 3840 {
		t.Fatal(signal, len(b), e)
	}
	for i := 0; i < frames; i++ {
		var left, right float64
		for ch := 0; ch < 8; ch++ {
			v := float64(math.Float32frombits(binary.LittleEndian.Uint32(samples[i*32+ch*4:])))
			left += v * want[ch][0] * scale
			right += v * want[ch][1] * scale
		}
		l, r := pcmPair(b, i)
		nearPCM(t, l, left)
		nearPCM(t, r, right)
	}
}
func TestMixWideBackSideAndFallback(t *testing.T) {
	table := []struct {
		ch              uint16
		mask, effective uint32
		assumed         bool
		weight          float64
	}{
		{8, 0x63f, 0x63f, false, 0.5}, {8, 0xff, 0xff, false, math.Sqrt(0.5)},
		{6, 0x3f, 0x3f, false, 0.5}, {6, 0x60f, 0x60f, false, 0.5},
		{8, 0, 0x63f, true, 0.5}, {8, 0x3, 0x63f, true, 0.5},
		{8, 0x8000023f, 0x63f, true, 0.5}, {6, 0, 0x3f, true, 0.5},
	}
	const center = 0.7071067811865476
	for _, tt := range table {
		f, e := parseMixFormat(surroundFixture(tt.ch, tt.mask, 32, floatTag))
		if e != nil || f.assumedMask != tt.assumed || f.declaredMask != tt.mask || f.channelMask != tt.effective {
			t.Fatalf("%+v %+v %v", tt, f, e)
		}
		raw := make([]byte, f.stride)
		// Last channel is side-right, back-right, or front-right-of-center.
		binary.LittleEndian.PutUint32(raw[(f.channels-1)*4:], math.Float32bits(1))
		b, signal, e := f.packet(raw, 1, false)
		if e != nil || !signal {
			t.Fatal(tt, e)
		}
		left, right := pcmPair(b, 0)
		sum := 1.0 + center + tt.weight
		if tt.ch == 8 {
			sum += 0.5
		}
		nearPCM(t, left, 0)
		nearPCM(t, right, tt.weight*0.9/sum)
		clear(raw)
		binary.LittleEndian.PutUint32(raw[8:], math.Float32bits(0.75))
		b, signal, e = f.packet(raw, 1, false)
		if e != nil || !signal {
			t.Fatal(tt, e)
		}
		left, right = pcmPair(b, 0)
		nearPCM(t, left, 0.75*center*0.9/sum)
		nearPCM(t, right, 0.75*center*0.9/sum)
	}
}
func TestMixBoundedAndLFEPolicy(t *testing.T) {
	f, e := parseMixFormat(surroundFixture(8, 0x63f, 32, floatTag))
	if e != nil {
		t.Fatal(e)
	}
	raw := make([]byte, f.stride*3)
	floatFrame(raw[0:], 2, 2, 2, 2, 2, 2, 2, 2) // Driver overshoot and correlated max
	floatFrame(raw[32:], -2, -2, -2, -2, -2, -2, -2, -2)
	floatFrame(raw[64:], float32(math.NaN()), float32(math.Inf(1)), float32(math.Inf(-1)), 0.99, 0, 0, 0, 0)
	out, signal, e := f.packet(raw, 3, false)
	if e != nil || !signal {
		t.Fatal(e)
	}
	l, r := pcmPair(out, 0)
	nearPCM(t, l, 0.9)
	nearPCM(t, r, 0.9)
	l, r = pcmPair(out, 1)
	nearPCM(t, l, -0.9)
	nearPCM(t, r, -0.9)
	l, r = pcmPair(out, 2)
	if l != 0 || r != 0 {
		t.Fatal(l, r)
	}
	// Silent flags and an LFE-only input must not light the audible indicator.
	if b, has, e := f.packet(raw[64:], 1, false); e != nil || has || !bytes.Equal(b[4:], make([]byte, 4)) {
		t.Fatal(b, has, e)
	}
	if b, has, e := f.packet(nil, 3, true); e != nil || has || !bytes.Equal(b[4:], make([]byte, 12)) {
		t.Fatal(b, has, e)
	}
	if _, _, e := f.packet(raw[:31], 1, false); e == nil {
		t.Fatal("an incomplete multichannel frame was accepted")
	}
}
func TestMixMultichannelPCMValidBits(t *testing.T) {
	for _, bits := range []uint16{16, 24, 32} {
		m := surroundFixture(6, 0x3f, bits, pcmTag)
		if bits == 32 {
			binary.LittleEndian.PutUint16(m[18:], 24)
		}
		f, e := parseMixFormat(m)
		if e != nil {
			t.Fatal(e)
		}
		raw := make([]byte, f.stride)
		raw[f.bytesPerSample-1] = 0x80   // signed -1.0 on front-left
		raw[2*f.bytesPerSample-1] = 0x40 // signed +0.5 on front-right
		b, signal, e := f.packet(raw, 1, false)
		if e != nil || !signal {
			t.Fatal(e)
		}
		left, right := pcmPair(b, 0)
		scale := 0.9 / (1.5 + math.Sqrt(0.5))
		nearPCM(t, left, -scale)
		nearPCM(t, right, 0.5*scale)
	}
}
