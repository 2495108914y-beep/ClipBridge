package main

import (
	"crypto/ecdsa"
	"encoding/base64"
	"errors"

	"clipbridge.local/update"
)

// Release defaults are intentionally blank. Official releases inject both
// strings at link time using -X. There is no CLI, UI, settings file or env
// variable that can change these trust anchors at runtime.
var (
	windowsUpdateOrigin   string
	windowsUpdatePublic64 string
	errUpdateUnconfigured = errors.New("未配置正式更新源")
)

func releaseKey(origin, key64 string) (*ecdsa.PublicKey, error) {
	if origin == "" || key64 == "" || len(key64) > 2048 {
		return nil, errUpdateUnconfigured
	}
	pem, err := base64.StdEncoding.Strict().DecodeString(key64)
	if err != nil {
		return nil, errUpdateUnconfigured
	}
	key, err := update.ParsePublicPEM(pem)
	if err != nil {
		return nil, errUpdateUnconfigured
	}
	return key, nil
}
func sourceWithWindowsBinding(origin, key64 string) (*update.Source, error) {
	key, err := releaseKey(origin, key64)
	if err != nil {
		return nil, err
	}
	src, err := update.NewSource(origin, update.WindowsTarget, key)
	if err != nil {
		return nil, errUpdateUnconfigured
	}
	return src, nil
}
func windowsRoutedSource(mirror string, prefer bool) (*update.RoutedSource, error) {
	key, err := releaseKey(windowsUpdateOrigin, windowsUpdatePublic64)
	if err != nil {
		return nil, err
	}
	return update.NewRoutedSourceWithProxy(windowsUpdateOrigin, mirror, update.WindowsTarget, key, prefer, systemUpdateProxy)
}
