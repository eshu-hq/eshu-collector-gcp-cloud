// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	collector "github.com/eshu-hq/eshu-collector-gcp-cloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
)

func TestCanonicalCloudWarningCursorBudgetDedupeAndTelemetry(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 14, 21, 0, 0, 0, time.UTC)

	t.Run("cursor_treats_canonical_cloud_warning_as_degraded", func(t *testing.T) {
		t.Parallel()
		res := sdk.Result{
			State: sdk.ResultComplete,
			Claim: sdk.Claim{Scope: sdk.Scope{ID: "s1", Kind: "account"}, GenerationID: "g1"},
			Generation: sdk.Generation{
				ID:            "g1",
				FreshnessHint: "gcp:digest-1",
			},
			Facts: []sdk.Fact{{
				Kind:          gcpcloud.CloudWarningFactKind,
				SchemaVersion: gcpcloud.CloudSchemaVersionV1,
				StableKey:     "warn-1",
			}},
		}
		if !degradedResult(res) {
			t.Fatal("degradedResult = false for cloud.warning fact, want true")
		}
		got, update := applyHostCursor(context.Background(), res, "gcp:digest-1", hostCursor{}, "fp", now, nil)
		if got.Generation.FreshnessHint != "" {
			t.Fatalf("FreshnessHint = %q, want cleared on cloud.warning", got.Generation.FreshnessHint)
		}
		if update == nil || update.CursorValue != cursorUnconfirmedSentinel {
			t.Fatalf("cursor update = %#v, want unconfirmed sentinel", update)
		}
	})

	t.Run("budget_preserves_canonical_cloud_warning_and_emits_both_truncation_warnings", func(t *testing.T) {
		t.Parallel()
		claim := sdk.Claim{
			CollectorKind: "gcp",
			SourceSystem:  "gcp",
			Scope:         sdk.Scope{ID: "gcp:project:proj-1:mixed:resource:global", Kind: "account"},
			GenerationID:  "gen-1",
			FencingToken:  "1",
		}
		snap := gcpruntime.CollectedSnapshot{
			Scope: gcpruntime.ScopeInfo{
				ScopeID: claim.Scope.ID,
				Metadata: map[string]string{
					"collector_instance_id": "gcp-inst-1",
					"parent_scope_kind":     string(catalog.ParentScopeProject),
					"asset_type_family":     "mixed",
					"content_family":        "resource",
					"location_bucket":       "global",
				},
			},
			Generation: gcpruntime.GenerationInfo{
				ScopeID:      claim.Scope.ID,
				GenerationID: "gen-1",
				ObservedAt:   now,
			},
			Envelopes: []gcpcloud.Envelope{
				{FactKind: gcpcloud.GCPCloudResourceFactKind, SchemaVersion: gcpcloud.GCPCloudResourceSchemaVersion, StableFactKey: "r1", Payload: map[string]any{"full_resource_name": "a", "asset_type": "t"}},
				{FactKind: gcpcloud.CloudResourceFactKind, SchemaVersion: gcpcloud.CloudSchemaVersionV1, StableFactKey: "r2", Payload: map[string]any{"provider": "gcp", "account_id": "proj-1", "resource_id": "a", "resource_type": "t"}},
				{FactKind: gcpcloud.GCPCloudResourceFactKind, SchemaVersion: gcpcloud.GCPCloudResourceSchemaVersion, StableFactKey: "r3", Payload: map[string]any{"full_resource_name": "b", "asset_type": "t"}},
			},
		}
		limits := collector.DefaultResourceUse()
		limits.MaxRecordsPerClaim = 2
		fitted, err := fitSnapshotToBudgets(claim, snap, limits)
		if err != nil {
			t.Fatalf("fitSnapshotToBudgets() error = %v", err)
		}
		if !fitted.Partial {
			t.Fatal("fitted.Partial = false, want true")
		}
		var legacyWarn, canonicalWarn int
		for _, env := range fitted.Envelopes {
			switch env.FactKind {
			case gcpcloud.GCPCollectionWarningFactKind:
				legacyWarn++
			case gcpcloud.CloudWarningFactKind:
				canonicalWarn++
				if _, err := factschema.DecodeCloudWarning(factschema.Envelope{
					FactKind:      env.FactKind,
					SchemaVersion: env.SchemaVersion,
					Payload:       env.Payload,
				}); err != nil {
					t.Fatalf("DecodeCloudWarning(truncation) error = %v", err)
				}
			}
		}
		if legacyWarn != 1 || canonicalWarn != 1 {
			t.Fatalf("truncation warnings = (legacy=%d, canonical=%d), want (1, 1)", legacyWarn, canonicalWarn)
		}

		// Tight MaxRecordsPerClaim=1 drops the paired cloud.warning so the legacy
		// gcp_collection_warning still fits within the 1-record cap.
		limitsOne := collector.DefaultResourceUse()
		limitsOne.MaxRecordsPerClaim = 1
		fittedOne, err := fitSnapshotToBudgets(claim, snap, limitsOne)
		if err != nil {
			t.Fatalf("fitSnapshotToBudgets(maxRecords=1) error = %v", err)
		}
		if !fittedOne.Partial || len(fittedOne.Envelopes) != 1 || fittedOne.Envelopes[0].FactKind != gcpcloud.GCPCollectionWarningFactKind {
			t.Fatalf("maxRecords=1 fitted = (partial=%v, len=%d, kinds=%v), want partial with 1 legacy warning",
				fittedOne.Partial, len(fittedOne.Envelopes), fittedOne.Envelopes)
		}

		// Tight MaxPageBytes that fits one warning fact but not two also drops
		// the paired cloud.warning so the result remains partial rather than terminal.
		oneRes, err := gcpruntime.ToSDKResult(claim, fittedOne)
		if err != nil {
			t.Fatalf("ToSDKResult(one) error = %v", err)
		}
		oneBytes, err := json.Marshal(oneRes)
		if err != nil {
			t.Fatalf("marshal(one) error = %v", err)
		}
		twoRes, err := gcpruntime.ToSDKResult(claim, fitted)
		if err != nil {
			t.Fatalf("ToSDKResult(two) error = %v", err)
		}
		twoBytes, err := json.Marshal(twoRes)
		if err != nil {
			t.Fatalf("marshal(two) error = %v", err)
		}
		if len(oneBytes) >= len(twoBytes) {
			t.Fatalf("expected 1-warning result (%d B) < 2-warning result (%d B)", len(oneBytes), len(twoBytes))
		}
		limitsBytes := collector.DefaultResourceUse()
		limitsBytes.MaxPageBytes = len(oneBytes)
		fittedBytes, err := fitSnapshotToBudgets(claim, snap, limitsBytes)
		if err != nil {
			t.Fatalf("fitSnapshotToBudgets(tightMaxPageBytes) error = %v", err)
		}
		if !fittedBytes.Partial || len(fittedBytes.Envelopes) != 1 || fittedBytes.Envelopes[0].FactKind != gcpcloud.GCPCollectionWarningFactKind {
			t.Fatalf("tightMaxPageBytes fitted = (partial=%v, len=%d), want partial with 1 legacy warning",
				fittedBytes.Partial, len(fittedBytes.Envelopes))
		}
	})

	t.Run("dedupe_handles_canonical_resource_and_warning_without_colliding_with_legacy", func(t *testing.T) {
		t.Parallel()
		const (
			frn       = "//storage.googleapis.com/projects/_/buckets/shared"
			assetType = "storage.googleapis.com/Bucket"
		)
		legacyRich := gcpcloud.Envelope{
			FactKind:      gcpcloud.GCPCloudResourceFactKind,
			SchemaVersion: gcpcloud.GCPCloudResourceSchemaVersion,
			StableFactKey: "legacy:rich",
			ObservedAt:    now,
			Payload: map[string]any{
				"full_resource_name": frn,
				"asset_type":         assetType,
				"content_family":     "resource",
				"location":           "us-central1",
				"display_name":       "shared",
			},
		}
		canonicalStub := gcpcloud.Envelope{
			FactKind:      gcpcloud.CloudResourceFactKind,
			SchemaVersion: gcpcloud.CloudSchemaVersionV1,
			StableFactKey: "canonical:stub",
			ObservedAt:    now,
			Payload: map[string]any{
				"provider":       "gcp",
				"account_id":     "proj-1",
				"resource_id":    frn,
				"resource_type":  assetType,
				"content_family": "iam_policy",
			},
		}
		canonicalRich := gcpcloud.Envelope{
			FactKind:      gcpcloud.CloudResourceFactKind,
			SchemaVersion: gcpcloud.CloudSchemaVersionV1,
			StableFactKey: "canonical:rich",
			ObservedAt:    now.Add(time.Second),
			Payload: map[string]any{
				"provider":       "gcp",
				"account_id":     "proj-1",
				"resource_id":    frn,
				"resource_type":  assetType,
				"content_family": "resource",
				"region":         "us-central1",
				"name":           "shared",
				"tags":           map[string]string{"env": "prod"},
			},
		}
		w1 := gcpcloud.Envelope{
			FactKind:      gcpcloud.CloudWarningFactKind,
			SchemaVersion: gcpcloud.CloudSchemaVersionV1,
			StableFactKey: "canonical:warn",
			ObservedAt:    now,
			Payload: map[string]any{
				"provider":     "gcp",
				"warning_kind": catalog.WarningKindPartialPermission,
				"outcome":      catalog.OutcomePartial,
				"hidden_count": int64(2),
				"retryable":    false,
			},
		}
		w2 := gcpcloud.Envelope{
			FactKind:      gcpcloud.CloudWarningFactKind,
			SchemaVersion: gcpcloud.CloudSchemaVersionV1,
			StableFactKey: "canonical:warn",
			ObservedAt:    now.Add(time.Second),
			Payload: map[string]any{
				"provider":     "gcp",
				"warning_kind": catalog.WarningKindPartialPermission,
				"outcome":      catalog.OutcomePartial,
				"hidden_count": int64(3),
				"retryable":    true,
			},
		}
		deduped := dedupeClaimEnvelopes([]gcpcloud.Envelope{legacyRich, canonicalStub, canonicalRich, w1, w2})
		if len(deduped) != 3 {
			t.Fatalf("deduped len = %d, want 3 (1 legacy resource + 1 canonical resource + 1 coalesced canonical warning)", len(deduped))
		}
		var sawLegacy, sawCanonicalRes, sawCanonicalWarn bool
		for _, env := range deduped {
			switch env.FactKind {
			case gcpcloud.GCPCloudResourceFactKind:
				sawLegacy = true
			case gcpcloud.CloudResourceFactKind:
				sawCanonicalRes = true
				if env.StableFactKey != "canonical:rich" {
					t.Fatalf("canonical resource kept %q, want canonical:rich", env.StableFactKey)
				}
			case gcpcloud.CloudWarningFactKind:
				sawCanonicalWarn = true
				decoded, err := factschema.DecodeCloudWarning(factschema.Envelope{
					FactKind:      env.FactKind,
					SchemaVersion: env.SchemaVersion,
					Payload:       env.Payload,
				})
				if err != nil {
					t.Fatalf("DecodeCloudWarning(coalesced) error = %v", err)
				}
				if decoded.HiddenCount == nil || *decoded.HiddenCount != 5 || decoded.Retryable == nil || !*decoded.Retryable {
					t.Fatalf("coalesced canonical warning = %#v, want hidden_count=5 retryable=true", decoded)
				}
			}
		}
		if !sawLegacy || !sawCanonicalRes || !sawCanonicalWarn {
			t.Fatalf("deduped kinds = (legacy=%v, canonicalRes=%v, canonicalWarn=%v), want all true", sawLegacy, sawCanonicalRes, sawCanonicalWarn)
		}
	})

	t.Run("file_claim_telemetry_records_canonical_fact_kinds", func(t *testing.T) {
		t.Parallel()
		var stdout, stderr bytes.Buffer
		if err := run([]string{"--input", "../../testdata/complete.json"}, strings.NewReader(""), &stdout, &stderr); err != nil {
			t.Fatalf("run() error = %v", err)
		}
		result := decodeStdoutResult(t, stdout.Bytes())
		if result.Telemetry == nil {
			t.Fatal("Result.Telemetry = nil")
		}
		emittedKinds := map[string]float64{}
		for _, counter := range result.Telemetry.Counters {
			if counter.Name == "eshu_dp_gcp_cloud_facts_emitted_total" {
				emittedKinds[counter.Labels["fact_kind"]] += counter.Value
			}
		}
		for _, want := range []string{
			gcpcloud.GCPCloudResourceFactKind,
			gcpcloud.CloudResourceFactKind,
			gcpcloud.GCPTagObservationFactKind,
			gcpcloud.CloudTagObservationFactKind,
		} {
			if emittedKinds[want] == 0 {
				t.Fatalf("telemetry missing facts_emitted_total for %q: got %v", want, emittedKinds)
			}
		}
	})
}
