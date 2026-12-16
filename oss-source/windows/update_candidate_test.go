package main

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func peFixture() []byte {
	image := make([]byte, 640)
	copy(image, []byte("MZ"))
	binary.LittleEndian.PutUint32(image[60:], 128)
	h := image[128:]
	copy(h, []byte("PE\x00\x00"))
	binary.LittleEndian.PutUint16(h[4:], 0x8664)
	binary.LittleEndian.PutUint16(h[6:], 1)
	binary.LittleEndian.PutUint16(h[20:], 240)
	binary.LittleEndian.PutUint16(h[22:], 2)
	binary.LittleEndian.PutUint16(h[24:], 0x20b)
	return image
}
func TestUpdatePEOnlyWindowsX64Exe(t *testing.T) {
	good := peFixture()
	if err := checkUpdatePE(bytes.NewReader(good), int64(len(good))); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]func([]byte) []byte{
		"ELF":       func(b []byte) []byte { copy(b, []byte("\x7fELF")); return b },
		"x86":       func(b []byte) []byte { binary.LittleEndian.PutUint16(b[132:], 0x14c); return b },
		"arm64":     func(b []byte) []byte { binary.LittleEndian.PutUint16(b[132:], 0xaa64); return b },
		"DLL":       func(b []byte) []byte { binary.LittleEndian.PutUint16(b[150:], 0x2002); return b },
		"offset":    func(b []byte) []byte { binary.LittleEndian.PutUint32(b[60:], 0xffffffff); return b },
		"truncated": func(b []byte) []byte { return b[:256] },
		"sections":  func(b []byte) []byte { binary.LittleEndian.PutUint16(b[134:], 99); return b },
		"pe32":      func(b []byte) []byte { binary.LittleEndian.PutUint16(b[152:], 0x10b); return b },
	} {
		t.Run(name, func(t *testing.T) {
			bad := f(peFixture())
			if checkUpdatePE(bytes.NewReader(bad), int64(len(bad))) == nil {
				t.Fatal("invalid update candidate accepted")
			}
		})
	}
}
