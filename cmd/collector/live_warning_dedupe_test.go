// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"testing"
	"time"

	collector "github.com/eshu-hq/eshu-collector-gcp-cloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/redact"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

type multiFamilyWarningProvider struct {
	pages    map[string][]gcpcloud.AssetsListPage
	warnings map[string]gcpruntime.ProviderWarning
}

func (p multiFamilyWarningProvider) FetchPage(_ context.Context, req gcpruntime.PageRequest) (gcpcloud.AssetsListPage, error) {
	if warn, ok := p.warnings[req.Scope.ScopeID]; ok {
		return gcpcloud.AssetsListPage{}, warn
	}
	pages := p.pages[req.Scope.ScopeID]
	if len(pages) == 0 {
		return gcpcloud.AssetsListPage{}, nil
	}
	return pages[0], nil
}

type multiFamilyTagWarningProvider struct {
	warnings map[string]gcpruntime.ProviderWarning
}

func (p multiFamilyTagWarningProvider) FetchTagPage(_ context.Context, req gcpruntime.TagRequest) (gcpruntime.TagPage, error) {
	return gcpruntime.TagPage{}, p.warnings[req.SourceKind]
}

func TestDrainLiveSnapshotsMultiFamilyWarningsHaveUniqueStableKeys(t *testing.T) {
	t.Parallel()

	key, err := redact.NewKey([]byte("live-warning-dedupe-test-key"))
	if err != nil {
		t.Fatalf("redact.NewKey: %v", err)
	}
	// Two scopes for the same parent: one multi-family scope with both tag
	// sources enabled, and a second location-bucket shard for the same
	// parent+asset+content family that hits the same CAI warning after
	// BindClaim stamps one shared GenerationID.
	scopes := []gcpruntime.ScopeConfig{
		{
			ParentScopeKind:      catalog.ParentScopeProject,
			ParentScopeID:        "ops-qa-project",
			ContentFamilies:      []string{"RESOURCE", "IAM_POLICY", "RELATIONSHIP"},
			DirectTagsEnabled:    true,
			EffectiveTagsEnabled: true,
			CredentialRef:        "sa-ops-qa",
			FencingToken:         1,
		},
		{
			ParentScopeKind: catalog.ParentScopeProject,
			ParentScopeID:   "ops-qa-project",
			ContentFamily:   "iam_policy",
			LocationBucket:  "us-central1",
			CredentialRef:   "sa-ops-qa",
			FencingToken:    1,
		},
	}
	cfg := gcpruntime.Config{
		CollectorInstanceID: "gcp-cloud-cx-ops-qa",
		Scopes:              scopes,
	}
	resolved := cfg.ResolvedScopes()
	resourceScopeID := resolved[0].ScopeID
	iamGlobalScopeID := resolved[1].ScopeID
	relScopeID := resolved[2].ScopeID
	iamRegionalScopeID := resolved[3].ScopeID

	provider := multiFamilyWarningProvider{
		pages: map[string][]gcpcloud.AssetsListPage{
			resourceScopeID: {{
				Resources: []gcpcloud.ResourceObservation{
					{
						Name:      "//compute.googleapis.com/projects/ops-qa-project/zones/us-central1-a/instances/vm-1",
						AssetType: "compute.googleapis.com/Instance",
					},
					{
						Name:      "//compute.googleapis.com/projects/ops-qa-project/zones/us-central1-a/instances/vm-2",
						AssetType: "compute.googleapis.com/Instance",
					},
				},
			}},
		},
		warnings: map[string]gcpruntime.ProviderWarning{
			iamGlobalScopeID: {
				WarningKind: catalog.WarningKindPartialPermission,
				Outcome:     catalog.OutcomePartial,
				Reason:      "iam policy permission denied on global shard",
				HiddenCount: 1,
				SourceURI:   "cai://assets.list",
			},
			relScopeID: {
				WarningKind: catalog.WarningKindUnsupported,
				Outcome:     catalog.OutcomeUnsupported,
				Reason:      "relationship content family unsupported",
				SourceURI:   "cai://assets.list",
			},
			iamRegionalScopeID: {
				WarningKind: catalog.WarningKindPartialPermission,
				Outcome:     catalog.OutcomePartial,
				Reason:      "iam policy permission denied on regional shard",
				HiddenCount: 2,
				SourceURI:   "cai://assets.list",
			},
		},
	}
	tagProvider := multiFamilyTagWarningProvider{
		warnings: map[string]gcpruntime.ProviderWarning{
			catalog.TagSourceKindDirect: {
				WarningKind: catalog.WarningKindPartialPermission,
				Outcome:     catalog.OutcomePartial,
				Reason:      "resource manager direct tagBindings permission denied",
				SourceURI:   catalog.TagBindingsSourceURI,
			},
			catalog.TagSourceKindEffective: {
				WarningKind: catalog.WarningKindPartialPermission,
				Outcome:     catalog.OutcomePartial,
				Reason:      "resource manager effectiveTags permission denied",
				SourceURI:   catalog.EffectiveTagsSourceURI,
			},
		},
	}

	claim := sdk.Claim{
		CollectorKind: "gcp",
		SourceSystem:  "gcp",
		InstanceID:    "gcp-cloud-cx-ops-qa",
		Scope:         sdk.Scope{ID: resourceScopeID, Kind: "account"},
		GenerationID:  "gen-ops-qa-1",
		SourceRunID:   "gen-ops-qa-1",
		FencingToken:  "9",
	}
	source := &gcpruntime.Source{
		Config:       cfg,
		Provider:     provider,
		TagProvider:  tagProvider,
		RedactionKey: key,
	}
	if err := source.BindClaim(claim); err != nil {
		t.Fatalf("BindClaim: %v", err)
	}

	limits := collector.DefaultResourceUse()
	merged, terminalReason, err := drainLiveSnapshots(context.Background(), source, limits)
	if err != nil {
		t.Fatalf("drainLiveSnapshots: %v", err)
	}
	if terminalReason != "" {
		t.Fatalf("terminalReason = %q, want empty", terminalReason)
	}
	result, _, err := collectSnapshotResult(claim, merged, limits, "", time.Now().UTC())
	if err != nil {
		t.Fatalf("collectSnapshotResult: %v", err)
	}
	if result.State != sdk.ResultPartial {
		t.Fatalf("state = %q, want partial", result.State)
	}

	type factKey struct {
		kind string
		key  string
	}
	seen := make(map[factKey]struct{}, len(result.Facts))
	warningCount := 0
	for _, fact := range result.Facts {
		k := factKey{kind: fact.Kind, key: fact.StableKey}
		if _, dup := seen[k]; dup {
			t.Fatalf("duplicate (FactKind, StableKey) in merged SDK result: (%q, %q)", fact.Kind, fact.StableKey)
		}
		seen[k] = struct{}{}
		if fact.Kind == gcpcloud.GCPCollectionWarningFactKind {
			warningCount++
		}
	}
	// Expect 4 unique warnings: direct_tags, effective_tags, iam_policy (coalesced across 2 location buckets), relationship.
	if warningCount != 4 {
		t.Fatalf("warningCount = %d, want 4", warningCount)
	}
}

func TestCollectSnapshotResultDeduplicatesConflictingWarningStableKeys(t *testing.T) {
	t.Parallel()

	observedAt := time.Date(2026, 6, 9, 12, 0, 0, 0, time.UTC)
	b1 := gcpcloud.Boundary{
		CollectorInstanceID: "gcp-cloud-cx-ops-qa",
		ParentScopeKind:     catalog.ParentScopeProject,
		ParentScopeID:       "ops-qa-project",
		AssetTypeFamily:     "mixed",
		ContentFamily:       "resource",
		LocationBucket:      "global",
		ScopeID:             "gcp:project:ops-qa-project:mixed:resource:global",
		GenerationID:        "gen-dedupe-1",
		FencingToken:        5,
		ObservedAt:          observedAt,
	}
	b2 := b1
	b2.LocationBucket = "us-central1"
	b2.ScopeID = "gcp:project:ops-qa-project:mixed:resource:us-central1"

	w1, err := gcpcloud.NewCollectionWarningEnvelope(gcpcloud.WarningObservation{
		Boundary:    b1,
		WarningKind: catalog.WarningKindPartialPermission,
		Outcome:     catalog.OutcomePartial,
		Reason:      "first shard warning",
		Retryable:   false,
		HiddenCount: 2,
		SourceURI:   "cai://assets.list",
	})
	if err != nil {
		t.Fatalf("NewCollectionWarningEnvelope w1: %v", err)
	}
	w2, err := gcpcloud.NewCollectionWarningEnvelope(gcpcloud.WarningObservation{
		Boundary:    b2,
		WarningKind: catalog.WarningKindPartialPermission,
		Outcome:     catalog.OutcomePartial,
		Reason:      "second shard warning with different payload",
		Retryable:   true,
		HiddenCount: 3,
		SourceURI:   "cai://assets.list",
	})
	if err != nil {
		t.Fatalf("NewCollectionWarningEnvelope w2: %v", err)
	}
	if w1.StableFactKey != w2.StableFactKey {
		t.Fatalf("test setup expected colliding warning keys: %q vs %q", w1.StableFactKey, w2.StableFactKey)
	}

	claim := sdk.Claim{
		CollectorKind: "gcp",
		SourceSystem:  "gcp",
		InstanceID:    "gcp-cloud-cx-ops-qa",
		Scope:         sdk.Scope{ID: b1.ScopeID, Kind: "account"},
		GenerationID:  b1.GenerationID,
		SourceRunID:   b1.GenerationID,
		FencingToken:  "5",
	}
	snap := gcpruntime.CollectedSnapshot{
		Scope: gcpruntime.ScopeInfo{
			ScopeID: b1.ScopeID,
			Metadata: map[string]string{
				"collector_instance_id": b1.CollectorInstanceID,
				"parent_scope_kind":     string(b1.ParentScopeKind),
				"asset_type_family":     b1.AssetTypeFamily,
				"content_family":        b1.ContentFamily,
				"location_bucket":       b1.LocationBucket,
			},
		},
		Generation: gcpruntime.GenerationInfo{
			GenerationID: b1.GenerationID,
			ScopeID:      b1.ScopeID,
			ObservedAt:   observedAt,
		},
		Envelopes: []gcpcloud.Envelope{w1, w2},
		Partial:   true,
	}

	result, _, err := collectSnapshotResult(claim, snap, collector.DefaultResourceUse(), "", observedAt)
	if err != nil {
		t.Fatalf("collectSnapshotResult: %v", err)
	}
	if len(result.Facts) != 1 {
		t.Fatalf("result.Facts = %d, want 1 deduplicated warning", len(result.Facts))
	}
	if got := result.Facts[0].Payload["hidden_count"]; got != 5 {
		t.Fatalf("coalesced hidden_count = %v, want 5", got)
	}
	if got := result.Facts[0].Payload["retryable"]; got != true {
		t.Fatalf("coalesced retryable = %v, want true", got)
	}
}
