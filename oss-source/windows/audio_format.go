package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	mbits "math/bits"
)

var errAudioFormat = errors.New("请选择 1–8 声道、44.1 / 48 / 96 kHz 的 Windows 播放格式")

const (
	pcmTag        = 1
	floatTag      = 3
	extensibleTag = 0xfffe
)

type mixFormat struct {
	rate, stride, channels, bytesPerSample int
	floating                               bool
	channelMask, declaredMask              uint32
	assumedMask                            bool
	gain                                   [8][2]float64
}

func parseMixFormat(raw []byte) (mixFormat, error) {
	no := func(why string) (mixFormat, error) { return mixFormat{}, fmt.Errorf("%w：%s", errAudioFormat, why) }
	if len(raw) < 18 {
		return no("混音格式头不完整")
	}
	le := binary.LittleEndian
	tag, chanCount, rate, stride, bits := le.Uint16(raw), int(le.Uint16(raw[2:])), int(le.Uint32(raw[4:])), int(le.Uint16(raw[12:])), int(le.Uint16(raw[14:]))
	var mask uint32
	if tag == extensibleTag {
		const subtypeTail = "\x00\x00\x00\x00\x10\x00\x80\x00\x00\xaa\x00\x38\x9b\x71"
		if len(raw) < 40 || le.Uint16(raw[16:]) < 22 || string(raw[26:40]) != subtypeTail {
			return no("无法识别扩展混音格式")
		}
		tag = le.Uint16(raw[24:])
		mask = le.Uint32(raw[20:])
		valid := int(le.Uint16(raw[18:]))
		if valid > bits || (tag == floatTag && valid != 0 && valid != bits) {
			return no("无效的采样精度")
		}
	}
	if (chanCount < 1 || chanCount > 8) || (rate != 44100 && rate != 48000 && rate != 96000) {
		return no(fmt.Sprintf("当前 %d 声道、%d Hz", chanCount, rate))
	}
	if (tag != pcmTag && tag != floatTag) || (tag == floatTag && bits != 32) || (bits != 16 && bits != 24 && bits != 32) || stride != chanCount*bits/8 {
		return no(fmt.Sprintf("当前采样精度 %d bit", bits))
	}
	f := mixFormat{rate: rate, stride: stride, channels: chanCount, bytesPerSample: bits / 8, floating: tag == floatTag, declaredMask: mask, channelMask: mask}
	if chanCount > 2 {
		f.setDownmix()
	}
	return f, nil
}

// WAVEFORMATEXTENSIBLE channels are interleaved in the ascending order
// of the speaker position bits. 0x63f is FL, FR, FC, LFE, BL, BR, SL, SR;
// the older 0xff 7.1-wide layout instead finishes with FLC, FRC.
const knownSpeakerMask = 0x3ffff // FL .. top-back-right, Windows defined positions only.
func (f *mixFormat) setDownmix() {
	mask := f.declaredMask
	if mbits.OnesCount32(mask) != f.channels || (mask&^knownSpeakerMask) != 0 {
		// Some render drivers omit the mapping. Fall back to the conventional
		// order for this channel count, with a visible diagnostic.
		defaults := [9]uint32{0, 0, 0, 0x7, 0x33, 0x37, 0x3f, 0x70f, 0x63f}
		mask = defaults[f.channels]
		f.assumedMask = true
	}
	f.channelMask = mask
	var totalLeft, totalRight float64
	for i := 0; mask != 0; i++ {
		bit := mask & -mask
		mask &^= bit
		left, right := speakerGain(bit)
		f.gain[i] = [2]float64{left, right}
		totalLeft += left
		totalRight += right
	}
	// One scale for both outputs preserves left/right ratios. The sum-of-
	// coefficients bound gives 10% headroom even for correlated max signals.
	scale := 1.0
	if max(totalLeft, totalRight) > 0.9 {
		scale = 0.9 / max(totalLeft, totalRight)
	}
	for i := 0; i < f.channels; i++ {
		f.gain[i][0] *= scale
		f.gain[i][1] *= scale
	}
}
func speakerGain(bit uint32) (float64, float64) {
	const minus3 = 0.7071067811865476
	switch bit {
	case 0x1:
		return 1, 0 // Front left
	case 0x2:
		return 0, 1 // Front right
	case 0x4:
		return minus3, minus3 // Center (dialogue)
	case 0x8:
		return 0, 0 // LFE stays out of a two-speaker mix; don't double bass.
	case 0x10, 0x200:
		return 0.5, 0 // Back or side left
	case 0x20, 0x400:
		return 0, 0.5 // Back or side right
	case 0x40:
		return minus3, 0 // Front left-of-center (wide)
	case 0x80:
		return 0, minus3 // Front right-of-center (wide)
	case 0x100:
		return 0.35, 0.35 // Back center
	case 0x1000, 0x8000:
		return 0.35, 0 // Top front / back left
	case 0x4000, 0x20000:
		return 0, 0.35 // Top front / back right
	case 0x800, 0x2000, 0x10000:
		return 0.25, 0.25 // Height center
	default:
		return 0, 0
	}
}
func (f *mixFormat) sample(src []byte) float64 {
	le := binary.LittleEndian
	if f.floating {
		val := float64(math.Float32frombits(le.Uint32(src)))
		if math.IsNaN(val) || math.IsInf(val, 0) {
			return 0
		}
		return max(-1, min(1, val))
	}
	switch f.bytesPerSample {
	case 2:
		return float64(int16(le.Uint16(src))) / 32768
	case 3:
		val := int32(src[0]) | int32(src[1])<<8 | int32(src[2])<<16
		return float64(val<<8>>8) / 8388608
	default:
		return float64(int32(le.Uint32(src))) / 2147483648
	}
}
func pcm16(v float64) uint16 {
	v = max(-32768, min(32767, math.Round(v*32768)))
	return uint16(int16(v))
}
func (f *mixFormat) multiPacket(src []byte, frames int) ([]byte, bool) {
	out := make([]byte, 4+frames*4)
	binary.BigEndian.PutUint32(out, uint32(frames*4))
	audible := false
	for i := 0; i < frames; i++ {
		var left, right float64
		for ch := 0; ch < f.channels; ch++ {
			gl, gr := f.gain[ch][0], f.gain[ch][1]
			if gl == 0 && gr == 0 {
				continue
			}
			at := i*f.stride + ch*f.bytesPerSample
			v := f.sample(src[at : at+f.bytesPerSample])
			left += v * gl
			right += v * gr
		}
		l, r := pcm16(left), pcm16(right)
		audible = audible || l != 0 || r != 0
		binary.LittleEndian.PutUint16(out[4+i*4:], l)
		binary.LittleEndian.PutUint16(out[6+i*4:], r)
	}
	return out, audible
}

// WASAPI extensible PCM stores valid bits left-aligned. Keeping the upper
// 16 bits works with both 24/32-bit containers and 20/24 valid bits in 32.
func (f mixFormat) packet(src []byte, frames int, silent bool) ([]byte, bool, error) {
	if silent {
		b, e := pcm(nil, frames, false, true)
		return b, false, e
	}
	if frames <= 0 || frames > sampleLimit || len(src) != frames*f.stride {
		return nil, false, io.ErrUnexpectedEOF
	}
	if f.channels > 2 {
		out, audible := f.multiPacket(src, frames)
		return out, audible, nil
	}
	n := frames * 4
	var out []byte
	if f.floating {
		if f.channels == 1 {
			stereo := make([]byte, frames*8)
			for i := 0; i < frames; i++ {
				copy(stereo[i*8:i*8+4], src[i*4:i*4+4])
				copy(stereo[i*8+4:i*8+8], src[i*4:i*4+4])
			}
			src = stereo
		}
		var err error
		out, err = pcm(src, frames, true, false)
		if err != nil {
			return nil, false, err
		}
	} else {
		out = make([]byte, 4+n)
		binary.BigEndian.PutUint32(out, uint32(n))
		for i := 0; i < frames; i++ {
			left := i*f.stride + f.bytesPerSample - 2
			right := left
			if f.channels == 2 {
				right += f.bytesPerSample
			}
			copy(out[4+i*4:6+i*4], src[left:left+2])
			copy(out[6+i*4:8+i*4], src[right:right+2])
		}
	}
	for _, v := range out[4:] {
		if v != 0 {
			return out, true, nil
		}
	}
	return out, false, nil
}
