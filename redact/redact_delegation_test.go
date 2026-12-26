// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package redact

import (
	"testing"

	sdkredact "github.com/eshu-hq/eshu-sdk/collector/redact"
)

// Compile-time pins: Key and Value are aliases of the SDK types, so values
// cross the boundary with no conversion.
var (
	_ sdkredact.Key   = Key{}
	_ sdkredact.Value = Value{}
	_ Key             = sdkredact.Key{}
	_ Value           = sdkredact.Value{}
)

// nilText is a TextMarshaler with pointer-receiver methods, so a typed-nil
// *nilText still matches the interface in a type switch.
type nilText struct{}

func (n *nilText) MarshalText() ([]byte, error) {
	if n == nil {
		return nil, nil
	}
	return []byte("nil-text"), nil
}

// TestDelegatesToSDKRedact pins the adoption contract: every exported symbol
// in this package produces byte-identical output to collector/redact, so
// callers observe zero behavior change from the delegation. The direct struct
// comparisons below only compile because Key and Value are SDK aliases.
func TestDelegatesToSDKRedact(t *testing.T) {
	t.Parallel()

	key, err := NewKey([]byte("gcp-delegation-parity-key"))
	if err != nil {
		t.Fatalf("NewKey: %v", err)
	}
	sdkKey, err := sdkredact.NewKey([]byte("gcp-delegation-parity-key"))
	if err != nil {
		t.Fatalf("sdk NewKey: %v", err)
	}

	if got, want := String("secret", "sensitive_output", "gcp.label:key", key), sdkredact.String("secret", "sensitive_output", "gcp.label:key", sdkKey); got != want {
		t.Fatalf("String() = %+v, want SDK %+v", got, want)
	}
	if got, want := Bytes([]byte("secret"), "sensitive_output", "gcp.label:key", key), sdkredact.Bytes([]byte("secret"), "sensitive_output", "gcp.label:key", sdkKey); got != want {
		t.Fatalf("Bytes() = %+v, want SDK %+v", got, want)
	}
	for _, raw := range []any{nil, "s", true, int64(-3), uint64(3), 1.5, []byte("b")} {
		if got, want := Scalar(raw, "r", "s", key), sdkredact.Scalar(raw, "r", "s", sdkKey); got != want {
			t.Fatalf("Scalar(%v) = %+v, want SDK %+v", raw, got, want)
		}
	}
	// Typed-nil TextMarshaler: the SDK fails closed to the empty marker input
	// instead of the "unsupported" token.
	var raw any = (*nilText)(nil)
	if got, want := Scalar(raw, "r", "s", key), sdkredact.Scalar(raw, "r", "s", sdkKey); got != want {
		t.Fatalf("Scalar(typed-nil) = %+v, want SDK %+v", got, want)
	}

	roundTrip := map[string]any{"marker": String("x", "r", "s", key).Marker, "reason": "r", "source": "s"}
	if got, want := IsRedactedValue(roundTrip), sdkredact.IsRedactedValue(roundTrip); got != want || !got {
		t.Fatalf("IsRedactedValue() = %v, want SDK %v (true)", got, want)
	}
}
