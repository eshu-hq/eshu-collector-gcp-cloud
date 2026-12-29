// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
)

// drainLiveSnapshots drains scope snapshots incrementally, checking record
// and byte budgets as each snapshot arrives. Hitting a budget truncates to
// the limit and returns a partial snapshot instead of a terminal result, so
// one oversized scope cannot discard all evidence. An empty drain stays
// terminal.
func drainLiveSnapshots(ctx context.Context, source *gcpruntime.Source, limits ResourceUse) (gcpruntime.CollectedSnapshot, string, error) {
	var first gcpruntime.CollectedSnapshot
	merger := newLiveEnvelopeMerger(limits)
	partial := false
drain:
	// HasNext guards the span: exactly one scope_scan per drained scope,
	// never a phantom trailing span for the exhaustion check.
	for source.HasNext() {
		scanCtx, endScan := telemetryFromContext(ctx).startSpan(ctx, "gcp_cloud.scope_scan")
		snapshot, ok, err := source.Next(scanCtx)
		endScan()
		if err != nil {
			return gcpruntime.CollectedSnapshot{}, "", err
		}
		if !ok {
			break
		}
		if first.Scope.ScopeID == "" {
			first = snapshot
		}
		partial = partial || snapshot.Partial
		for _, envelope := range snapshot.Envelopes {
			if merger.add(envelope) {
				partial = true
				break drain
			}
		}
	}
	envelopes := merger.result()
	if len(envelopes) == 0 {
		return gcpruntime.CollectedSnapshot{}, "live-scope-empty", nil
	}
	merged := first
	merged.Envelopes = envelopes
	merged.Partial = partial
	merged.Generation.FreshnessHint = gcpruntime.ContentDigest(envelopes)
	return merged, "", nil
}
