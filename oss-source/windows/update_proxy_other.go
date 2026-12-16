//go:build !windows

package main

import (
	"context"
	"net/url"
)

func systemUpdateProxy(_ context.Context, _ *url.URL) (*url.URL, error) { return nil, nil }
