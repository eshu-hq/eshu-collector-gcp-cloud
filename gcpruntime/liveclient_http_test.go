// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"net/http"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
)

// TestLiveClientDefaultHTTPClientIsBounded proves the zero-value LiveClient
// constructs a dedicated client carrying catalog.DefaultLiveRequestTimeout
// rather than falling back to the untimed http.DefaultClient.
func TestLiveClientDefaultHTTPClientIsBounded(t *testing.T) {
	t.Parallel()

	got := LiveClient{}.httpClient()
	if got == nil {
		t.Fatal("httpClient() = nil, want a timeout-bounded default client")
	}
	if got == http.DefaultClient {
		t.Fatal("httpClient() = http.DefaultClient, want a dedicated timeout-bounded client")
	}
	if got.Timeout != catalog.DefaultLiveRequestTimeout {
		t.Fatalf("httpClient().Timeout = %v, want %v", got.Timeout, catalog.DefaultLiveRequestTimeout)
	}
}

// TestLiveClientRequestTimeoutConfiguresHTTPClient proves a configured positive
// RequestTimeout is wired into the constructed client's Timeout while a
// non-positive RequestTimeout falls back to catalog.DefaultLiveRequestTimeout.
func TestLiveClientRequestTimeoutConfiguresHTTPClient(t *testing.T) {
	t.Parallel()

	customTimeout := 7 * time.Second
	if got := (LiveClient{RequestTimeout: customTimeout}).httpClient().Timeout; got != customTimeout {
		t.Fatalf("httpClient().Timeout = %v, want %v", got, customTimeout)
	}
	if got := (LiveClient{RequestTimeout: -time.Second}).httpClient().Timeout; got != catalog.DefaultLiveRequestTimeout {
		t.Fatalf("httpClient().Timeout for negative RequestTimeout = %v, want %v", got, catalog.DefaultLiveRequestTimeout)
	}
}

// TestLiveClientExplicitHTTPClientWins proves an injected client is returned
// unchanged, so tests and controlled deployments keep full transport control.
func TestLiveClientExplicitHTTPClientWins(t *testing.T) {
	t.Parallel()

	custom := &http.Client{}
	if got := (LiveClient{HTTPClient: custom}).httpClient(); got != custom {
		t.Fatalf("httpClient() = %p, want injected %p", got, custom)
	}
}
