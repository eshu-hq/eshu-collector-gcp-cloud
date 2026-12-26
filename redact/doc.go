// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package redact constructs deterministic keyed HMAC-SHA256 redaction markers
// for sensitive GCP fact payload values without retaining raw secret material.
//
// Key and Value alias collector/redact so callers share one Go type identity
// with the SDK across package boundaries; NewKey, String, Bytes, Scalar, and
// IsRedactedValue delegate directly. String and Bytes return a marker plus
// normalized reason and source classification labels. Scalar fails closed on
// unsupported composite types, and IsRedactedValue recognizes only the JSON
// round-trip map shape of a Value, never a bare marker string.
package redact
