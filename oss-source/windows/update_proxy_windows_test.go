//go:build windows && amd64

package main

import (
	"testing"
	"unsafe"
)

func TestWinHTTPProxyStructABI(t *testing.T) {
	var a winUserProxy
	var b winAutoOptions
	var c winProxyInfo
	if unsafe.Sizeof(a) != 32 || unsafe.Offsetof(a.pac) != 8 || unsafe.Offsetof(a.bypass) != 24 ||
		unsafe.Sizeof(b) != 32 || unsafe.Offsetof(b.url) != 8 || unsafe.Offsetof(b.autoLogin) != 28 ||
		unsafe.Sizeof(c) != 24 || unsafe.Offsetof(c.proxy) != 8 || unsafe.Offsetof(c.bypass) != 16 {
		t.Fatal("WinHTTP ABI mismatch")
	}
}
