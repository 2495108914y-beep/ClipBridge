package main

import (
	"context"
	"errors"
	"net/url"
	"syscall"
	"time"
	"unsafe"

	"clipbridge.local/update"
	"golang.org/x/sys/windows"
)

var (
	winHTTPProxy           = windows.NewLazySystemDLL("winhttp.dll")
	getCurrentUpdateProxy  = winHTTPProxy.NewProc("WinHttpGetIEProxyConfigForCurrentUser")
	openUpdateProxy        = winHTTPProxy.NewProc("WinHttpOpen")
	setUpdateProxyTimeouts = winHTTPProxy.NewProc("WinHttpSetTimeouts")
	getUpdateAutoProxy     = winHTTPProxy.NewProc("WinHttpGetProxyForUrl")
	closeUpdateProxy       = winHTTPProxy.NewProc("WinHttpCloseHandle")
	freeProxyMemory        = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree")
	pacWorker              = make(chan struct{}, 1)
)

type winUserProxy struct {
	auto               int32
	pac, proxy, bypass *uint16
}
type winAutoOptions struct {
	flags, detect uint32
	url           *uint16
	reserved      uintptr
	reservedWord  uint32
	autoLogin     int32
}
type winProxyInfo struct {
	kind          uint32
	proxy, bypass *uint16
}

func releaseProxyText(p *uint16) {
	if p != nil {
		freeProxyMemory.Call(uintptr(unsafe.Pointer(p)))
	}
}
func readCurrentProxy() (updateProxySettings, error) {
	if getCurrentUpdateProxy.Find() != nil || freeProxyMemory.Find() != nil {
		return updateProxySettings{}, update.ErrProxyConfiguration
	}
	var out winUserProxy
	ok, _, err := getCurrentUpdateProxy.Call(uintptr(unsafe.Pointer(&out)))
	defer releaseProxyText(out.pac)
	defer releaseProxyText(out.proxy)
	defer releaseProxyText(out.bypass)
	if ok == 0 {
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return updateProxySettings{}, nil
		}
		return updateProxySettings{}, update.ErrProxyConfiguration
	}
	return updateProxySettings{out.auto != 0, windows.UTF16PtrToString(out.pac), windows.UTF16PtrToString(out.proxy), windows.UTF16PtrToString(out.bypass)}, nil
}
func systemUpdateProxy(ctx context.Context, target *url.URL) (*url.URL, error) {
	cfg, err := readCurrentProxy()
	if err != nil {
		return nil, err
	}
	return proxyForUpdate(ctx, target, cfg, lookupWinPAC)
}
func lookupWinPAC(ctx context.Context, target *url.URL, pac string) (updatePACResult, error) {
	// WinHttpGetProxyForUrl is synchronous. Bound the caller and the number
	// of workers; a slow AutoProxy service cannot grow background work.
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	select {
	case pacWorker <- struct{}{}:
	case <-ctx.Done():
		return updatePACResult{}, ctx.Err()
	}
	type result struct {
		value updatePACResult
		err   error
	}
	ch := make(chan result, 1)
	address := target.String()
	go func() {
		defer func() { <-pacWorker }()
		v, e := winLookupPAC(address, pac)
		ch <- result{v, e}
	}()
	select {
	case v := <-ch:
		return v.value, v.err
	case <-ctx.Done():
		return updatePACResult{}, ctx.Err()
	}
}
func winLookupPAC(target, pac string) (updatePACResult, error) {
	const noProxy = 1
	const namedProxy = 3
	const autoDetect = 1
	const configURL = 2
	const dnsAndDHCP = 3
	if openUpdateProxy.Find() != nil || setUpdateProxyTimeouts.Find() != nil || getUpdateAutoProxy.Find() != nil {
		return updatePACResult{}, update.ErrProxyConfiguration
	}
	session, _, _ := openUpdateProxy.Call(uintptr(unsafe.Pointer(wide("ClipBridge-Update/1.8.1"))), noProxy, 0, 0, 0)
	if session == 0 {
		return updatePACResult{}, update.ErrProxyConfiguration
	}
	defer closeUpdateProxy.Call(session)
	if ok, _, _ := setUpdateProxyTimeouts.Call(session, 2500, 2500, 3500, 3500); ok == 0 {
		return updatePACResult{}, update.ErrProxyConfiguration
	}
	opt := winAutoOptions{flags: autoDetect, detect: dnsAndDHCP}
	if pac != "" {
		u, e := url.Parse(pac)
		if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			return updatePACResult{}, update.ErrProxyConfiguration
		}
		opt.flags, opt.detect, opt.url = configURL, 0, wide(pac)
		if opt.url == nil {
			return updatePACResult{}, update.ErrProxyConfiguration
		}
	}
	var output winProxyInfo
	ok, _, err := getUpdateAutoProxy.Call(session, uintptr(unsafe.Pointer(wide(target))), uintptr(unsafe.Pointer(&opt)), uintptr(unsafe.Pointer(&output)))
	defer releaseProxyText(output.proxy)
	defer releaseProxyText(output.bypass)
	if ok == 0 {
		if pac == "" && errors.Is(err, syscall.Errno(12180)) {
			return updatePACResult{}, errNoWPAD
		}
		if errors.Is(err, syscall.Errno(12002)) {
			return updatePACResult{}, update.ErrProxyTimeout
		}
		if errors.Is(err, syscall.Errno(12015)) {
			return updatePACResult{}, update.ErrProxyAuth
		}
		return updatePACResult{}, update.ErrProxyConfiguration
	}
	switch output.kind {
	case noProxy:
		return updatePACResult{direct: true}, nil
	case namedProxy:
		return updatePACResult{proxy: windows.UTF16PtrToString(output.proxy), bypass: windows.UTF16PtrToString(output.bypass)}, nil
	default:
		return updatePACResult{}, update.ErrProxyConfiguration
	}
}
