package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"clipbridge.local/update"
)

type updateProxySettings struct {
	auto                bool
	pac, manual, bypass string
}
type updatePACResult struct {
	direct        bool
	proxy, bypass string
}
type updatePACLookup func(context.Context, *url.URL, string) (updatePACResult, error)

var errNoWPAD = errors.New("Windows did not discover a proxy configuration")

func proxyForUpdate(ctx context.Context, target *url.URL, cfg updateProxySettings, lookup updatePACLookup) (*url.URL, error) {
	if target == nil || target.Scheme != "https" || target.Hostname() == "" || target.User != nil {
		return nil, update.ErrProxyConfiguration
	}
	// An explicitly configured script is authoritative. An explicitly
	// configured manual server takes priority over background discovery.
	if cfg.pac != "" || cfg.auto && cfg.manual == "" {
		res, err := lookup(ctx, target, cfg.pac)
		if err != nil {
			if cfg.pac == "" && errors.Is(err, errNoWPAD) {
				return nil, nil
			}
			return nil, err
		}
		if res.direct || proxyBypassed(target, res.bypass) {
			return nil, nil
		}
		return parseWindowsProxy(res.proxy)
	}
	if cfg.manual == "" || proxyBypassed(target, cfg.bypass) {
		return nil, nil
	}
	return parseWindowsProxy(cfg.manual)
}

func proxyBypassed(target *url.URL, rules string) bool {
	host := strings.ToLower(target.Hostname())
	port := target.Port()
	if port == "" {
		port = "443"
	}
	for _, entry := range strings.FieldsFunc(strings.ToLower(rules), func(r rune) bool { return r == ';' || r == ',' || r == ' ' || r == '\t' }) {
		if entry == "<local>" {
			if !strings.ContainsAny(host, ".:") {
				return true
			}
			continue
		}
		entry = strings.TrimPrefix(entry, "https://")
		if entry == "" || strings.ContainsAny(entry, "/@?#\\%<>") {
			continue
		}
		pattern := entry
		if strings.Contains(entry, ":") {
			h, p, e := net.SplitHostPort(entry)
			if e != nil || p != port {
				continue
			}
			pattern = h
		}
		if wildcardProxyHost(pattern, host) {
			return true
		}
	}
	return false
}
func wildcardProxyHost(pattern, host string) bool {
	// Linear wildcard match; no regex, filesystem or DNS resolution.
	var i, j int
	star, advance := -1, 0
	for j < len(host) {
		switch {
		case i < len(pattern) && pattern[i] != '*' && pattern[i] == host[j]:
			i++
			j++
		case i < len(pattern) && pattern[i] == '*':
			star, advance = i, j
			i++
		case star >= 0:
			i = star + 1
			advance++
			j = advance
		default:
			return false
		}
	}
	for i < len(pattern) && pattern[i] == '*' {
		i++
	}
	return i == len(pattern)
}

func parseWindowsProxy(raw string) (*url.URL, error) {
	invalid := func() (*url.URL, error) { return nil, update.ErrProxyConfiguration }
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 4096 || strings.ContainsAny(raw, "\r\n\x00") {
		return invalid()
	}
	parts := strings.Split(raw, ";")
	selected := strings.TrimSpace(parts[0])
	keyed := false
	var firstHTTPS string
	for _, sub := range parts {
		key, val, ok := strings.Cut(strings.TrimSpace(sub), "=")
		if ok && !strings.ContainsAny(key, ":/ ") {
			keyed = true
			if strings.EqualFold(key, "https") && firstHTTPS == "" {
				firstHTTPS = strings.TrimSpace(val)
			}
		}
	}
	if keyed {
		if firstHTTPS == "" {
			return invalid()
		}
		selected = firstHTTPS
	}
	fields := strings.Fields(selected)
	switch {
	case len(fields) == 2 && strings.EqualFold(fields[0], "PROXY"):
		selected = fields[1]
	case len(fields) == 2 && strings.EqualFold(fields[0], "HTTPS"):
		selected = "https://" + fields[1]
	case len(fields) == 1:
		if strings.EqualFold(fields[0], "DIRECT") || strings.EqualFold(fields[0], "PROXY") || strings.EqualFold(fields[0], "SOCKS5") {
			return invalid()
		}
		selected = fields[0]
	default:
		return invalid()
	}
	if !strings.Contains(selected, "://") {
		selected = "http://" + selected
	}
	u, e := url.Parse(selected)
	if e != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Hostname() == "" ||
		(u.Path != "" && u.Path != "/") || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawFragment != "" || strings.ContainsAny(selected, "@#?\\%") {
		return invalid()
	}
	if strings.HasSuffix(u.Host, ":") {
		return invalid()
	}
	if port := u.Port(); port != "" {
		n, e := strconv.Atoi(port)
		if e != nil || n < 1 || n > 65535 {
			return invalid()
		}
	}
	h := u.Hostname()
	if ip, e := netip.ParseAddr(h); e == nil {
		if ip.IsUnspecified() || ip.IsMulticast() {
			return invalid()
		}
	} else {
		for _, b := range h {
			if b != '-' && b != '.' && (b < 'a' || b > 'z') && (b < 'A' || b > 'Z') && (b < '0' || b > '9') {
				return invalid()
			}
		}
	}
	u.Path = ""
	return u, nil
}
