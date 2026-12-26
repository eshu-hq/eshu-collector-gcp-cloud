// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"net/http"
	"testing"
)

// TestLiveClientDefaultHTTPClientIsBounded proves the zero-value LiveClient
// never falls back to the untimed http.DefaultClient: the default transport
// client carries a non-zero timeout so one hung Cloud Asset Inventory attempt
// cannot park a claim forever.
func TestLiveClientDefaultHTTPClientIsBounded(t *testing.T) {
	t.Parallel()

	got := LiveClient{}.httpClient()
	if got == nil {
		t.Fatal("httpClient() = nil, want a timeout-bounded default client")
	}
	if got == http.DefaultClient {
		t.Fatal("httpClient() = http.DefaultClient, want a dedicated timeout-bounded client")
	}
	if got.Timeout <= 0 {
		t.Fatalf("httpClient().Timeout = %v, want > 0", got.Timeout)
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
