// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package redact

import (
	sdkredact "github.com/eshu-hq/eshu-sdk/collector/redact"
)

// Key is deployment-scoped secret material used to produce redaction markers.
//
// It aliases collector/redact Key so callers share one Go type identity with
// the SDK across package boundaries.
type Key = sdkredact.Key

// Value is a redaction result that can replace a sensitive scalar in facts,
// maps, logs, or spans without retaining raw secret material.
//
// It aliases collector/redact Value directly.
type Value = sdkredact.Value

// NewKey constructs a redaction key from deployment-scoped secret material.
//
// The material is copied. Blank key material is rejected because unkeyed
// redaction markers are vulnerable to offline guessing for low-entropy values.
func NewKey(material []byte) (Key, error) {
	return sdkredact.NewKey(material)
}

// String redacts a sensitive string into a deterministic non-secret marker.
//
// Empty strings still produce a marker. Blank reason or source values are
// normalized to "unknown" so callers fail closed instead of passing raw input
// through.
func String(raw string, reason string, source string, key Key) Value {
	return sdkredact.String(raw, reason, source, key)
}

// Bytes redacts sensitive bytes into a deterministic non-secret marker.
//
// The marker digest includes the raw bytes, normalized reason, and normalized
// source. Only the digest is returned; raw bytes are not retained.
func Bytes(raw []byte, reason string, source string, key Key) Value {
	return sdkredact.Bytes(raw, reason, source, key)
}

// Scalar redacts a sensitive scalar into a deterministic non-secret marker.
//
// Supported scalar inputs are nil, strings, bytes, booleans, integers, unsigned
// integers, floats, values implementing encoding.TextMarshaler, and JSON
// numbers. Unsupported values still produce a marker from their type class
// and context without serializing the value, so accidental structs, slices,
// or maps do not leak.
func Scalar(raw any, reason string, source string, key Key) Value {
	return sdkredact.Scalar(raw, reason, source, key)
}

// IsRedactedValue reports whether v is the JSON round-trip shape of a Value
// produced by String, Bytes, or Scalar: a map[string]any carrying the
// complete "marker", "reason", and "source" fields, with "marker" starting
// with the redaction prefix.
//
// The check is shape-based, not a textual prefix match on a raw string value:
// only a decoded JSON object carrying all three fields qualifies, so a bare
// marker string persisted on its own is never misclassified as redacted.
func IsRedactedValue(v any) bool {
	return sdkredact.IsRedactedValue(v)
}
