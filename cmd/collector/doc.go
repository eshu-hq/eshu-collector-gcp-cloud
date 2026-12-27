// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package main is the offline-first Google Cloud collector binary.
//
// It serves the collector-sdk/v1alpha1 stdio contract (--sdk-stdio),
// runs fixture-driven seed claims, and wires explicitly injected live Cloud
// Asset Inventory transport only when the operator supplies a credential and
// a redaction key by environment reference. Live collection stays GET-only;
// secrets and key material never enter config, facts, logs, or labels.
//
// Opted-in hosts inject a scope cursor as host_scope_cursor. The command
// treats it as a canonical content-digest cursor: a clean complete claim
// whose digest matches a guard-checked cursor reports unchanged, a partial
// or degraded claim emits in full with an empty freshness_hint and advances
// the cursor to the unconfirmed sentinel (gcp-cloud-unconfirmed), and
// retryable or terminal results never carry a cursor.
package main
