// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package collector is the standalone Google Cloud collector for Eshu: it
// reads Cloud Asset Inventory (CAI) asset data for one bounded
// organization, folder, or project scope and returns typed facts to the
// Eshu host process, which validates and commits them. This package holds
// the shared operator surface every other package here builds on — the
// resource bounds, the health monitor, and the embedded component
// manifest — while cmd/collector, gcpruntime, and gcpcloud carry the
// binary, the live runtime, and the CAI parsing and extraction logic.
//
// The collector is read-only by construction. Its only live transport is
// GET requests: assets.list on Cloud Asset Inventory for the RESOURCE,
// IAM_POLICY, and RELATIONSHIP content families (plus the other bounded
// families the runtime accepts), and, only for scopes that opt in, the
// Resource Manager tagBindings.list and effectiveTags.list tag reads. It
// never calls a write API, never stores facts itself, and never reads
// Google Cloud data-plane contents such as object data, secret values, or
// record payloads. Authorization is enforced by the caller's scoped,
// read-only Google Cloud IAM roles (see docs/reference/configuration.md);
// the collector names credentials, quota project, and redaction key only
// by reference and never carries secret material in config, facts, logs,
// or labels.
//
// The host contract is the collector SDK v1alpha1 process protocol: the
// host starts the binary once per claim with --sdk-stdio, writes one
// request to stdin, and reads one bounded result document from stdout.
// There is no multi-page continuation, so an over-budget claim truncates
// to a partial result with a collection warning instead of paging.
package collector
