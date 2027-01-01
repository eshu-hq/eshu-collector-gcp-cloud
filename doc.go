// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package collector defines the shared component identity, embedded manifest,
// and operator health primitives for the standalone Google Cloud collector
// (dev.eshu.collector.gcp-cloud).
//
// Manifest identity constants (ComponentID, CollectorKind, SourceSystem,
// MetricsPrefix) and the embedded ManifestYAML payload stay synchronized with
// manifest.yaml so the binary and seed installer expose one contract.
//
// ResourceUse, DefaultResourceUse, Health, and Monitor provide bounded claim
// limits and goroutine-safe operator health tracking shared with the binary.
//
// The executable entrypoint lives in package main under cmd/collector. The
// Cloud Asset Inventory and Resource Manager collection runtime lives in
// package gcpruntime, and asset parsers, extractors, and fact builders live in
// package gcpcloud.
package collector
