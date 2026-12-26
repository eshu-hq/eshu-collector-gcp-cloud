// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package redact

import (
	"errors"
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

// failText is a TextMarshaler whose MarshalText always errors.
type failText struct{}

func (failText) MarshalText() ([]byte, error) {
	return nil, errors.New("marshal failed")
}

// TestFrozenBaseCommitParity pins exact HMAC-SHA256 markers recorded from the
// pre-delegation in-repo implementation so any wire drift in collector/redact
// breaks this test immediately.
func TestFrozenBaseCommitParity(t *testing.T) {
	t.Parallel()

	var zeroKey Key
	if !zeroKey.IsZero() {
		t.Fatal("zero Key.IsZero() = false, want true")
	}

	key, err := NewKey([]byte("gcp-delegation-parity-key"))
	if err != nil {
		t.Fatalf("NewKey: %v", err)
	}
	if key.IsZero() {
		t.Fatal("non-zero Key.IsZero() = true, want false")
	}

	stringCases := []struct {
		name   string
		got    Value
		marker string
		reason string
		source string
	}{
		{
			name:   "String secret",
			got:    String("secret", "sensitive_output", "gcp.label:key", key),
			marker: "redacted:hmac-sha256:4f43980a44c27364e9f06bcd970f187e91c363a003f553ca2ef2721fda983c61",
			reason: "sensitive_output",
			source: "gcp.label:key",
		},
		{
			name:   "String empty",
			got:    String("", "sensitive_output", "gcp.label:key", key),
			marker: "redacted:hmac-sha256:997903826665924d5f645ab2f1222e542fc218b8bb4a16115ad5282cf7cc1f8e",
			reason: "sensitive_output",
			source: "gcp.label:key",
		},
		{
			name:   "String unicode",
			got:    String("héllo-🔐", "sensitive_output", "gcp.label:key", key),
			marker: "redacted:hmac-sha256:601f5dcab53ba5508233faaa9de7d301f9a334271e82975a0fa3fe27c661a971",
			reason: "sensitive_output",
			source: "gcp.label:key",
		},
		{
			name:   "String blank metadata",
			got:    String("secret", "", "", key),
			marker: "redacted:hmac-sha256:974670fc983048edd07936609403c000b4b495ad9ecbd4c2d7a989f84558b9cf",
			reason: "unknown",
			source: "unknown",
		},
		{
			name:   "Bytes secret",
			got:    Bytes([]byte("secret"), "sensitive_output", "gcp.label:key", key),
			marker: "redacted:hmac-sha256:4f43980a44c27364e9f06bcd970f187e91c363a003f553ca2ef2721fda983c61",
			reason: "sensitive_output",
			source: "gcp.label:key",
		},
	}
	for _, tc := range stringCases {
		want := Value{Marker: tc.marker, Reason: tc.reason, Source: tc.source}
		if tc.got != want {
			t.Errorf("%s = %+v, want frozen base %+v", tc.name, tc.got, want)
		}
	}

	var typedNilText any = (*nilText)(nil)
	scalarCases := []struct {
		name   string
		raw    any
		marker string
	}{
		{"nil", nil, "redacted:hmac-sha256:d9268e97c6ebd97dbd952b761b24ec6f6a1065bf3b53de9fe9f0766bd8ad02d9"},
		{"true", true, "redacted:hmac-sha256:46218f5efd30ec6ef1e3d816e4b6213fb8f762b0060f637a881c25c265cebb8f"},
		{"int64", int64(-3), "redacted:hmac-sha256:8c06c2c927e389d8add2938f2fed81edd4756a107e205bf064428117c48d9979"},
		{"uint64", uint64(3), "redacted:hmac-sha256:eb4c2b2c59047a263092e0380b9d18bcb2041abe15d17f313b782a6184b97513"},
		{"float64", 1.5, "redacted:hmac-sha256:44930f3666f46a780deb7e67b410085bfc586e92bed24dcf4d3434ac85107fa9"},
		{"bytes", []byte("b"), "redacted:hmac-sha256:1c079de0b4a9a5f52408609fea983baba94e6f3b27a99407a9d7daeb295f0138"},
		{"unsupported struct", struct{ A int }{1}, "redacted:hmac-sha256:18cad09d8572bb295948fc59822faa72bccc754b285325f13b53bbdb93e3c411"},
		{"unsupported slice", []int{1}, "redacted:hmac-sha256:18cad09d8572bb295948fc59822faa72bccc754b285325f13b53bbdb93e3c411"},
		{"unsupported map", map[string]int{"a": 1}, "redacted:hmac-sha256:18cad09d8572bb295948fc59822faa72bccc754b285325f13b53bbdb93e3c411"},
		{"failing TextMarshaler", failText{}, "redacted:hmac-sha256:18cad09d8572bb295948fc59822faa72bccc754b285325f13b53bbdb93e3c411"},
		{"typed-nil TextMarshaler", typedNilText, "redacted:hmac-sha256:d9268e97c6ebd97dbd952b761b24ec6f6a1065bf3b53de9fe9f0766bd8ad02d9"},
	}
	for _, tc := range scalarCases {
		want := Value{Marker: tc.marker, Reason: "r", Source: "s"}
		if got := Scalar(tc.raw, "r", "s", key); got != want {
			t.Errorf("Scalar(%s) = %+v, want frozen base %+v", tc.name, got, want)
		}
	}

	validMarker := "redacted:hmac-sha256:4f43980a44c27364e9f06bcd970f187e91c363a003f553ca2ef2721fda983c61"
	if !IsRedactedValue(map[string]any{"marker": validMarker, "reason": "r", "source": "s"}) {
		t.Fatal("IsRedactedValue(valid map) = false, want true")
	}
	negativeCases := []struct {
		name string
		raw  any
	}{
		{"bare marker string", validMarker},
		{"missing reason", map[string]any{"marker": validMarker, "source": "s"}},
		{"missing source", map[string]any{"marker": validMarker, "reason": "r"}},
		{"wrong marker prefix", map[string]any{"marker": "sha256:abc", "reason": "r", "source": "s"}},
		{"nil", nil},
	}
	for _, tc := range negativeCases {
		if IsRedactedValue(tc.raw) {
			t.Errorf("IsRedactedValue(%s) = true, want false", tc.name)
		}
	}
}
