package main

import (
	"encoding/binary"
	"errors"
	"io"
)

const (
	windowsVersion          = "1.8.3"
	windowsBuild      int64 = 10803
	windowsUpdateName       = "ClipBridge-Update.exe"
)

var errCandidatePE = errors.New("更新文件不是可识别的 Windows x64 程序")

func checkUpdatePE(r io.ReaderAt, size int64) error {
	// This is an additional format check, not an authenticity decision. A
	// signed manifest and SHA-256 are compulsory before evaluating this.
	if size < 128 || size > 128<<20 {
		return errCandidatePE
	}
	var dos [64]byte
	if _, err := r.ReadAt(dos[:], 0); err != nil || string(dos[:2]) != "MZ" {
		return errCandidatePE
	}
	pos := int64(binary.LittleEndian.Uint32(dos[60:]))
	if pos < 64 || pos > size-26 {
		return errCandidatePE
	}
	var pe [26]byte
	if _, err := r.ReadAt(pe[:], pos); err != nil || string(pe[:4]) != "PE\x00\x00" {
		return errCandidatePE
	}
	flags := binary.LittleEndian.Uint16(pe[22:])
	opt := binary.LittleEndian.Uint16(pe[20:])
	n := binary.LittleEndian.Uint16(pe[6:])
	if binary.LittleEndian.Uint16(pe[4:]) != 0x8664 || n == 0 || n > 128 || flags&2 == 0 || flags&0x2000 != 0 ||
		opt < 112 || pos+24+int64(opt)+40*int64(n) > size || binary.LittleEndian.Uint16(pe[24:]) != 0x20b {
		return errCandidatePE
	}
	return nil
}
