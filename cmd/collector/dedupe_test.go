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
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
)

// TestMultiFamilyLiveClaimCrossFamilyDuplicateStableKeysAndReverseOrder proves
// that:
//  1. When IAM_POLICY runs BEFORE RESOURCE, the rich RESOURCE gcp_cloud_resource
//     still replaces the earlier sparse IAM_POLICY stub.
//  2. When the same service-account IAM bindings appear in multiple shards
//     (producing identical (gcp_iam_principal, StableKey),
//     (gcp_iam_permission_policy, StableKey), and (gcp_iam_trust_policy,
//     StableKey) with different ObservedAt timestamps), claim-level
//     deduplication prevents conflicting duplicate stable keys.
//  3. Component-style claim scope IDs (distinct from every derived shard scope
//     ID) are stamped onto every emitted fact.
func TestMultiFamilyLiveClaimCrossFamilyDuplicateStableKeysAndReverseOrder(t *testing.T) {
	t.Parallel()

	key, err := redact.NewKey([]byte("boat-trader-dup-stable-key-test"))
	if err != nil {
		t.Fatalf("redact.NewKey: %v", err)
	}
	now := time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)

	const (
		bucketName = "//storage.googleapis.com/shared-bucket"
		secretName = "//secretmanager.googleapis.com/projects/boat-trader/secrets/db-password"
		saName     = "//iam.googleapis.com/projects/boat-trader/serviceAccounts/ops@boat-trader.iam.gserviceaccount.com"
	)

	iamPage := parseCAIPage(t, `{
		"readTime": "2026-12-14T19:00:00Z",
		"assets": [
			{
				"name": "`+bucketName+`",
				"assetType": "storage.googleapis.com/Bucket",
				"updateTime": "2026-12-14T18:50:00Z",
				"iamPolicy": {
					"etag": "etag-1",
					"bindings": [{"role": "roles/storage.objectViewer", "members": ["serviceAccount:ops@boat-trader.iam.gserviceaccount.com"]}]
				}
			},
			{
				"name": "`+secretName+`",
				"assetType": "secretmanager.googleapis.com/Secret",
				"updateTime": "2026-12-14T18:50:00Z",
				"iamPolicy": {
					"etag": "etag-secret",
					"bindings": [{"role": "roles/secretmanager.secretAccessor", "members": ["serviceAccount:ops@boat-trader.iam.gserviceaccount.com"]}]
				}
			},
			{
				"name": "`+saName+`",
				"assetType": "iam.googleapis.com/ServiceAccount",
				"updateTime": "2026-12-14T18:50:00Z",
				"iamPolicy": {
					"etag": "etag-2",
					"bindings": [{"role": "roles/iam.workloadIdentityUser", "members": ["serviceAccount:boat-trader.svc.id.goog[prod/checkout]"]}]
				}
			}
		]
	}`)
	resourcePage := parseCAIPage(t, `{
		"readTime": "2026-12-14T19:00:05Z",
		"assets": [
			{
				"name": "`+bucketName+`",
				"assetType": "storage.googleapis.com/Bucket",
				"updateTime": "2026-12-14T18:50:00Z",
				"iamPolicy": {
					"etag": "etag-1",
					"bindings": [{"role": "roles/storage.objectViewer", "members": ["serviceAccount:ops@boat-trader.iam.gserviceaccount.com"]}]
				},
				"resource": {
					"location": "us-central1",
					"data": {"name": "shared-bucket", "labels": {"env": "prod"}}
				}
			},
			{
				"name": "`+secretName+`",
				"assetType": "secretmanager.googleapis.com/Secret",
				"updateTime": "2026-12-14T18:50:00Z",
				"iamPolicy": {
					"etag": "etag-secret",
					"bindings": [{"role": "roles/secretmanager.secretAccessor", "members": ["serviceAccount:ops@boat-trader.iam.gserviceaccount.com"]}]
				},
				"resource": {
					"location": "global",
					"data": {"name": "projects/boat-trader/secrets/db-password"}
				}
			},
			{
				"name": "`+saName+`",
				"assetType": "iam.googleapis.com/ServiceAccount",
				"updateTime": "2026-12-14T18:50:00Z",
				"iamPolicy": {
					"etag": "etag-2",
					"bindings": [{"role": "roles/iam.workloadIdentityUser", "members": ["serviceAccount:boat-trader.svc.id.goog[prod/checkout]"]}]
				},
				"resource": {
					"location": "global",
					"data": {"displayName": "Ops SA", "email": "ops@boat-trader.iam.gserviceaccount.com"}
				}
			}
		]
	}`)

	cfg := gcpruntime.Config{
		CollectorInstanceID: "gcp-cloud-cx-ops-qa",
		Scopes: []gcpruntime.ScopeConfig{{
			ParentScopeKind: catalog.ParentScopeProject,
			ParentScopeID:   "boat-trader",
			ContentFamilies: []string{"IAM_POLICY", "RESOURCE"},
			CredentialRef:   "sa-boat-trader",
			FencingToken:    1,
		}},
	}
	resolved := cfg.ResolvedScopes()
	claim := multiFamilyClaim("component:gcp-cloud-cx-ops-qa", "gen-boat-trader-2", now)

	source := &gcpruntime.Source{
		Config: cfg,
		Provider: gcpruntime.NewFixturePageProvider(map[string][]gcpcloud.AssetsListPage{
			resolved[0].ScopeID: {iamPage},
			resolved[1].ScopeID: {resourcePage},
		}),
		RedactionKey: key,
		Clock:        tickingClock(now),
	}
	if err := source.BindClaim(claim); err != nil {
		t.Fatalf("BindClaim: %v", err)
	}
	limits := collector.DefaultResourceUse()
	merged, reason, err := drainLiveSnapshots(context.Background(), source, limits)
	if err != nil || reason != "" {
		t.Fatalf("drainLiveSnapshots err=%v reason=%q", err, reason)
	}
	result, _, err := collectSnapshotResult(claim, merged, limits, "", now)
	if err != nil {
		t.Fatalf("collectSnapshotResult: %v", err)
	}

	contract, schemas := gcpHostContract(t)
	if err := conformance.ValidatePayloadSchemas(schemas, result); err != nil {
		t.Fatalf("conformance.ValidatePayloadSchemas failed: %v", err)
	}

	report, err := sdk.NewValidator(contract).ValidateResult(result)
	if err != nil {
		t.Fatalf("sdk.Validator.ValidateResult failed: %v", err)
	}
	if report.DuplicateCount != 0 {
		t.Fatalf("ValidateResult DuplicateCount = %d, want 0", report.DuplicateCount)
	}

	type factKey struct {
		kind string
		key  string
	}
	seen := make(map[factKey]struct{}, len(result.Facts))
	var bucketFact sdk.Fact
	var principalCount, permCount, trustCount int
	var sawSecretTrue, sawSecretFalse bool
	for _, fact := range result.Facts {
		if fact.SourceRef.ScopeID != claim.Scope.ID {
			t.Fatalf("fact %q source_ref.scope_id = %q, want %q", fact.Kind, fact.SourceRef.ScopeID, claim.Scope.ID)
		}
		if fact.SourceRef.GenerationID != claim.GenerationID {
			t.Fatalf("fact %q source_ref.generation_id = %q, want %q", fact.Kind, fact.SourceRef.GenerationID, claim.GenerationID)
		}
		k := factKey{kind: fact.Kind, key: fact.StableKey}
		if _, dup := seen[k]; dup {
			t.Fatalf("duplicate (FactKind, StableKey) in merged result: (%q, %q)", fact.Kind, fact.StableKey)
		}
		seen[k] = struct{}{}
		switch fact.Kind {
		case gcpcloud.GCPCloudResourceFactKind:
			if fact.Payload["full_resource_name"] == bucketName {
				bucketFact = fact
			}
		case gcpcloud.GCPIAMPrincipalFactKind:
			principalCount++
		case gcpcloud.GCPIAMPermissionPolicyFactKind:
			permCount++
			switch v, ok := fact.Payload["resource_is_secret"].(bool); {
			case ok && v:
				sawSecretTrue = true
			case ok && !v:
				sawSecretFalse = true
			}
		case gcpcloud.GCPIAMTrustPolicyFactKind:
			trustCount++
		}
	}
	if bucketFact.Kind == "" || bucketFact.Payload["display_name"] != "shared-bucket" || bucketFact.Payload["location"] != "us-central1" || bucketFact.Payload["content_family"] != "resource" {
		t.Fatalf("reverse-order rich RESOURCE did not replace IAM_POLICY stub: %#v", bucketFact.Payload)
	}
	if principalCount != 1 || permCount != 2 || trustCount != 1 {
		t.Fatalf("secrets-IAM counts = (principal=%d, perm=%d, trust=%d), want (1, 2, 1)", principalCount, permCount, trustCount)
	}
	if !sawSecretTrue || !sawSecretFalse {
		t.Fatalf("resource_is_secret coverage = (true=%v, false=%v), want both true", sawSecretTrue, sawSecretFalse)
	}
}

// TestCollectSnapshotResultDeduplicatesAcrossDistinctParentScopes proves that
// when two configured scopes in one claim return the same resource (with
// different parent_scope_id values and timestamps), collectSnapshotResult
// deduplicates them into a single SDK-validator-clean result.
func TestCollectSnapshotResultDeduplicatesAcrossDistinctParentScopes(t *testing.T) {
	t.Parallel()

	key, err := redact.NewKey([]byte("cross-parent-dedupe-test-key"))
	if err != nil {
		t.Fatalf("redact.NewKey: %v", err)
	}
	now := time.Date(2026, 12, 14, 19, 30, 0, 0, time.UTC)

	sharedPage := parseCAIPage(t, `{
		"readTime": "2026-12-14T19:30:00Z",
		"assets": [{
			"name": "//storage.googleapis.com/org-shared-bucket",
			"assetType": "storage.googleapis.com/Bucket",
			"updateTime": "2026-12-14T19:00:00Z",
			"resource": {"location": "us-central1", "data": {"name": "org-shared-bucket"}}
		}]
	}`)
	cfg := gcpruntime.Config{
		CollectorInstanceID: "gcp-cloud-cx-ops-qa",
		Scopes: []gcpruntime.ScopeConfig{
			{ParentScopeKind: catalog.ParentScopeProject, ParentScopeID: "proj-a", ContentFamily: "resource", CredentialRef: "sa", FencingToken: 1},
			{ParentScopeKind: catalog.ParentScopeProject, ParentScopeID: "proj-b", ContentFamily: "resource", CredentialRef: "sa", FencingToken: 1},
		},
	}
	resolved := cfg.ResolvedScopes()
	claim := multiFamilyClaim("component:gcp-cloud-cx-ops-qa", "gen-cross-parent-1", now)

	source := &gcpruntime.Source{
		Config: cfg,
		Provider: gcpruntime.NewFixturePageProvider(map[string][]gcpcloud.AssetsListPage{
			resolved[0].ScopeID: {sharedPage},
			resolved[1].ScopeID: {sharedPage},
		}),
		RedactionKey: key,
		Clock:        tickingClock(now),
	}
	if err := source.BindClaim(claim); err != nil {
		t.Fatalf("BindClaim: %v", err)
	}
	limits := collector.DefaultResourceUse()
	limits.MaxRecordsPerClaim = 1
	merged, reason, err := drainLiveSnapshots(context.Background(), source, limits)
	if err != nil || reason != "" {
		t.Fatalf("drainLiveSnapshots err=%v reason=%q", err, reason)
	}
	if merged.Partial || len(merged.Envelopes) != 1 {
		t.Fatalf("drainLiveSnapshots = (partial=%v, envelopes=%d), want (false, 1)", merged.Partial, len(merged.Envelopes))
	}
	result, _, err := collectSnapshotResult(claim, merged, limits, "", now)
	if err != nil {
		t.Fatalf("collectSnapshotResult: %v", err)
	}

	contract, _ := gcpHostContract(t)
	report, err := sdk.NewValidator(contract).ValidateResult(result)
	if err != nil {
		t.Fatalf("sdk.Validator.ValidateResult failed: %v", err)
	}
	if report.FactCount != 1 || report.DuplicateCount != 0 {
		t.Fatalf("report = (facts=%d, dups=%d), want (1, 0)", report.FactCount, report.DuplicateCount)
	}
}
