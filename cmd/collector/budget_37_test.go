// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	collector "github.com/eshu-hq/eshu-collector-gcp-cloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// TestByteBudgetTruncationIsPartialWithWarning proves the end-to-end page
// budget contract: an oversized claim returns ResultPartial carrying a
// gcp_collection_warning fact, marshals within MaxPageBytes, and is never
// masked as unchanged on a repeat claim.
func TestByteBudgetTruncationIsPartialWithWarning(t *testing.T) {
	t.Parallel()

	scope := drainTestScope("budget-proj", "sa-budget")
	pages := map[string][]gcpcloud.AssetsListPage{
		"budget-proj": {drainTestPage(t, "assets_list_page1.json"), drainTestPage(t, "assets_list_page2.json")},
	}
	claim := sdk.Claim{
		CollectorKind: "gcp", SourceSystem: "gcp", InstanceID: "gcp-cloud-drain-test",
		Scope:        sdk.Scope{ID: "gcp:project:budget-proj:mixed:resource:global", Kind: "account"},
		GenerationID: "gen-drain", SourceRunID: "gen-drain", FencingToken: "7",
	}
	limits := collector.DefaultResourceUse()
	limits.MaxRecordsPerClaim = 5000
	limits.MaxPageBytes = 6000

	collect := func(previousDigest string) (sdk.Result, string) {
		t.Helper()
		source, _ := drainTestSource(t, []gcpruntime.ScopeConfig{scope}, pages)
		merged, reason, err := drainLiveSnapshots(context.Background(), source, limits)
		if err != nil {
			t.Fatalf("drainLiveSnapshots: %v", err)
		}
		if reason != "" {
			t.Fatalf("terminal reason = %q, want partial truncation", reason)
		}
		result, digest, err := collectSnapshotResult(claim, merged, limits, previousDigest, time.Now().UTC())
		if err != nil {
			t.Fatalf("collectSnapshotResult: %v", err)
		}
		return result, digest
	}

	result, digest := collect("")
	if result.State != sdk.ResultPartial {
		t.Fatalf("state = %q, want partial (never terminal page-budget-exceeded)", result.State)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	if len(encoded) > limits.MaxPageBytes {
		t.Fatalf("marshalled result = %d bytes, want <= %d", len(encoded), limits.MaxPageBytes)
	}
	warningFacts := 0
	for _, fact := range result.Facts {
		if fact.Kind == gcpcloud.GCPCollectionWarningFactKind {
			warningFacts++
		}
	}
	if warningFacts == 0 {
		t.Fatal("partial result carries no gcp_collection_warning fact")
	}
	warningCount := 0
	for _, status := range result.Statuses {
		warningCount += status.WarningCount
	}
	if warningCount < 1 {
		t.Fatalf("WarningCount = %d, want >= 1", warningCount)
	}
	if digest == "" {
		t.Fatal("partial result digest empty")
	}

	// A repeat claim with the recorded digest must not read as unchanged:
	// the result is partial, so the host must see the warning again.
	repeat, _ := collect(digest)
	if repeat.State == sdk.ResultUnchanged {
		t.Fatal("partial result masked as unchanged on repeat")
	}
	if repeat.State != sdk.ResultPartial {
		t.Fatalf("repeat state = %q, want partial", repeat.State)
	}
}
