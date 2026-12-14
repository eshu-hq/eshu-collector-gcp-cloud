// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	collector "github.com/eshu-hq/eshu-collector-gcp-cloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/redact"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"gopkg.in/yaml.v3"
)

func gcpHostContract(t *testing.T) (sdk.Contract, map[string]json.RawMessage) {
	t.Helper()
	var manifest conformance.Manifest
	if err := yaml.Unmarshal(collector.ManifestYAML, &manifest); err != nil {
		t.Fatalf("yaml.Unmarshal(ManifestYAML): %v", err)
	}
	schemas := make(map[string]json.RawMessage, len(manifest.Spec.EmittedFacts))
	for _, family := range manifest.Spec.EmittedFacts {
		schema, ok := fixturepack.SchemaFor(family.Kind)
		if !ok {
			t.Fatalf("fixturepack missing schema for %q", family.Kind)
		}
		schemas[family.Kind] = schema
	}
	return manifest.Contract(), schemas
}

type recordingMultiFamilyTagProvider struct {
	pages    map[string]gcpruntime.TagPage
	warnings map[string]gcpruntime.ProviderWarning
	requests []gcpruntime.TagRequest
}

func (p *recordingMultiFamilyTagProvider) FetchTagPage(_ context.Context, req gcpruntime.TagRequest) (gcpruntime.TagPage, error) {
	p.requests = append(p.requests, req)
	if warn, ok := p.warnings[req.SourceKind]; ok {
		return gcpruntime.TagPage{}, warn
	}
	if page, ok := p.pages[req.FullResourceName+"\x00"+req.SourceKind]; ok {
		return page, nil
	}
	return gcpruntime.TagPage{}, nil
}

func parseCAIPage(t *testing.T, body string) gcpcloud.AssetsListPage {
	t.Helper()
	page, err := gcpcloud.ParseAssetsListPage([]byte(body))
	if err != nil {
		t.Fatalf("ParseAssetsListPage: %v", err)
	}
	return page
}

func tickingClock(start time.Time) func() time.Time {
	current := start
	return func() time.Time {
		now := current
		current = current.Add(time.Second)
		return now
	}
}

func multiFamilyClaim(scopeID, generationID string, now time.Time) sdk.Claim {
	return sdk.Claim{
		ComponentID:   collector.ComponentID,
		InstanceID:    "gcp-cloud-cx-ops-qa",
		CollectorKind: collector.CollectorKind,
		SourceSystem:  collector.SourceSystem,
		Scope:         sdk.Scope{ID: scopeID, Kind: "account"},
		SourceRunID:   generationID,
		GenerationID:  generationID,
		WorkItemID:    "work-boat-trader-1",
		FencingToken:  "11",
		Attempt:       1,
		Deadline:      now.Add(time.Hour),
		ConfigHandle:  "component-config:gcp-cloud-boat-trader",
	}
}

// TestMultiFamilyLiveClaimPassesSDKHostValidator simulates the live QA
// multi-family claim (content_families: RESOURCE + IAM_POLICY + RELATIONSHIP,
// direct + effective tags enabled) where the same assets appear across all
// three CAI content types, plus IAM-only and relationship-only assets, DNS
// records, image references, trust policies, direct tags, and aggregated tag
// permission warnings. The returned sdk.Result must pass the real SDK host
// Validator.ValidateResult with zero errors and zero duplicate stable keys.
func TestMultiFamilyLiveClaimPassesSDKHostValidator(t *testing.T) {
	t.Parallel()

	key, err := redact.NewKey([]byte("boat-trader-multi-family-test-key"))
	if err != nil {
		t.Fatalf("redact.NewKey: %v", err)
	}
	now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)

	const (
		vmName      = "//compute.googleapis.com/projects/boat-trader/zones/us-central1-a/instances/web-1"
		bucketName  = "//storage.googleapis.com/boat-assets"
		saName      = "//iam.googleapis.com/projects/boat-trader/serviceAccounts/ops@boat-trader.iam.gserviceaccount.com"
		dnsName     = "//dns.googleapis.com/projects/boat-trader/managedZones/prod-zone/rrsets/api.boat-trader.com./A"
		runName     = "//run.googleapis.com/projects/boat-trader/locations/us-central1/services/checkout"
		iamOnlyName = "//cloudresourcemanager.googleapis.com/projects/123456789"
		relOnlyName = "//compute.googleapis.com/projects/boat-trader/global/networks/legacy-net"
	)

	resourcePage := parseCAIPage(t, `{
		"readTime": "2026-12-14T18:00:00Z",
		"assets": [
			{
				"name": "`+vmName+`",
				"assetType": "compute.googleapis.com/Instance",
				"updateTime": "2026-12-14T17:55:00Z",
				"ancestors": ["projects/123456789"],
				"resource": {
					"location": "us-central1-a",
					"data": {
						"name": "web-1",
						"status": "RUNNING",
						"machineType": "zones/us-central1-a/machineTypes/e2-standard-2",
						"labels": {"env": "prod"},
						"networkInterfaces": [{"subnetwork": "projects/boat-trader/regions/us-central1/subnetworks/default"}]
					}
				}
			},
			{
				"name": "`+bucketName+`",
				"assetType": "storage.googleapis.com/Bucket",
				"updateTime": "2026-12-14T17:55:00Z",
				"ancestors": ["projects/123456789"],
				"resource": {
					"location": "us-central1",
					"data": {"name": "boat-assets", "labels": {"tier": "media"}}
				}
			},
			{
				"name": "`+saName+`",
				"assetType": "iam.googleapis.com/ServiceAccount",
				"updateTime": "2026-12-14T17:55:00Z",
				"ancestors": ["projects/123456789"],
				"resource": {
					"location": "global",
					"data": {"displayName": "Ops SA", "email": "ops@boat-trader.iam.gserviceaccount.com"}
				}
			},
			{
				"name": "`+dnsName+`",
				"assetType": "dns.googleapis.com/ResourceRecordSet",
				"updateTime": "2026-12-14T17:55:00Z",
				"ancestors": ["projects/123456789"],
				"resource": {
					"location": "global",
					"data": {"name": "api.boat-trader.com.", "type": "A", "ttl": 300, "rrdatas": ["34.120.1.10"]}
				}
			},
			{
				"name": "`+runName+`",
				"assetType": "run.googleapis.com/Service",
				"updateTime": "2026-12-14T17:55:00Z",
				"ancestors": ["projects/123456789"],
				"resource": {
					"location": "us-central1",
					"data": {
						"name": "checkout",
						"template": {"containers": [{"name": "app", "image": "us-docker.pkg.dev/boat-trader/app/checkout@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}]}
					}
				}
			}
		]
	}`)

	iamPage := parseCAIPage(t, `{
		"readTime": "2026-12-14T18:00:01Z",
		"assets": [
			{
				"name": "`+vmName+`",
				"assetType": "compute.googleapis.com/Instance",
				"updateTime": "2026-12-14T17:55:00Z",
				"ancestors": ["projects/123456789"],
				"iamPolicy": {
					"etag": "etag-vm",
					"bindings": [{"role": "roles/compute.instanceAdmin.v1", "members": ["group:platform@boat-trader.invalid"]}]
				}
			},
			{
				"name": "`+bucketName+`",
				"assetType": "storage.googleapis.com/Bucket",
				"updateTime": "2026-12-14T17:55:00Z",
				"ancestors": ["projects/123456789"],
				"iamPolicy": {
					"etag": "etag-bucket",
					"bindings": [{"role": "roles/storage.objectViewer", "members": ["allUsers"]}]
				}
			},
			{
				"name": "`+saName+`",
				"assetType": "iam.googleapis.com/ServiceAccount",
				"updateTime": "2026-12-14T17:55:00Z",
				"ancestors": ["projects/123456789"],
				"iamPolicy": {
					"etag": "etag-sa",
					"bindings": [{"role": "roles/iam.workloadIdentityUser", "members": ["serviceAccount:boat-trader.svc.id.goog[prod/checkout]"]}]
				}
			},
			{
				"name": "`+iamOnlyName+`",
				"assetType": "cloudresourcemanager.googleapis.com/Project",
				"updateTime": "2026-12-14T17:55:00Z",
				"ancestors": ["projects/123456789"],
				"iamPolicy": {
					"etag": "etag-proj",
					"bindings": [{"role": "roles/viewer", "members": ["group:auditors@boat-trader.invalid"]}]
				}
			}
		]
	}`)

	relationshipPage := parseCAIPage(t, `{
		"readTime": "2026-12-14T18:00:02Z",
		"assets": [
			{
				"name": "`+vmName+`",
				"assetType": "compute.googleapis.com/Instance",
				"updateTime": "2026-12-14T17:55:00Z",
				"ancestors": ["projects/123456789"],
				"relatedAsset": {
					"asset": "`+relOnlyName+`",
					"assetType": "compute.googleapis.com/Network",
					"relationshipType": "INSTANCE_TO_INSTANCEGROUP"
				}
			},
			{
				"name": "`+relOnlyName+`",
				"assetType": "compute.googleapis.com/Network",
				"updateTime": "2026-12-14T17:55:00Z",
				"ancestors": ["projects/123456789"],
				"relatedAsset": {
					"asset": "`+bucketName+`",
					"assetType": "storage.googleapis.com/Bucket",
					"relationshipType": "NETWORK_TO_BUCKET"
				}
			}
		]
	}`)

	cfg := gcpruntime.Config{
		CollectorInstanceID: "gcp-cloud-cx-ops-qa",
		Scopes: []gcpruntime.ScopeConfig{{
			ParentScopeKind:      catalog.ParentScopeProject,
			ParentScopeID:        "boat-trader",
			ContentFamilies:      []string{"RESOURCE", "IAM_POLICY", "RELATIONSHIP"},
			DirectTagsEnabled:    true,
			EffectiveTagsEnabled: true,
			CredentialRef:        "sa-boat-trader",
			FencingToken:         1,
		}},
	}
	resolved := cfg.ResolvedScopes()
	if len(resolved) != 3 {
		t.Fatalf("resolved scopes = %d, want 3", len(resolved))
	}
	claim := multiFamilyClaim(resolved[0].ScopeID, "gen-boat-trader-1", now)

	provider := gcpruntime.NewFixturePageProvider(map[string][]gcpcloud.AssetsListPage{
		resolved[0].ScopeID: {resourcePage},
		resolved[1].ScopeID: {iamPage},
		resolved[2].ScopeID: {relationshipPage},
	})
	tagProvider := &recordingMultiFamilyTagProvider{
		pages: map[string]gcpruntime.TagPage{
			vmName + "\x00" + catalog.TagSourceKindDirect: {
				Tags:      map[string]string{"123456789/env": "prod"},
				SourceURI: catalog.TagBindingsSourceURI,
			},
		},
		warnings: map[string]gcpruntime.ProviderWarning{
			catalog.TagSourceKindEffective: {
				WarningKind: catalog.WarningKindPartialPermission,
				Outcome:     catalog.OutcomePartial,
				Reason:      "effectiveTags permission denied",
				SourceURI:   catalog.EffectiveTagsSourceURI,
			},
		},
	}

	source := &gcpruntime.Source{
		Config:       cfg,
		Provider:     provider,
		TagProvider:  tagProvider,
		RedactionKey: key,
		Clock:        tickingClock(now),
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
	result, _, err := collectSnapshotResult(claim, merged, limits, "", now)
	if err != nil {
		t.Fatalf("collectSnapshotResult: %v", err)
	}
	if result.State != sdk.ResultPartial {
		t.Fatalf("state = %q, want partial (effectiveTags warning)", result.State)
	}

	// Pass the exact returned sdk.Result through the REAL SDK host validator.
	contract, schemas := gcpHostContract(t)
	report, err := sdk.NewValidator(contract).ValidateResult(result)
	if err != nil {
		t.Fatalf("sdk.Validator.ValidateResult failed: %v", err)
	}
	if report.DuplicateCount != 0 {
		t.Fatalf("ValidateResult DuplicateCount = %d, want 0", report.DuplicateCount)
	}
	if err := conformance.ValidatePayloadSchemas(schemas, result); err != nil {
		t.Fatalf("conformance.ValidatePayloadSchemas failed: %v", err)
	}

	// Verify Resource Manager tags were queried only on the RESOURCE shard (5 resources x 2 tag kinds = 10), not 3x across IAM_POLICY & RELATIONSHIP.
	if got := len(tagProvider.requests); got != 10 {
		t.Fatalf("FetchTagPage calls = %d, want 10 (5 resource-shard assets x 2 tag kinds)", got)
	}
	for _, req := range tagProvider.requests {
		if req.Scope.ContentFamily != "resource" {
			t.Fatalf("FetchTagPage called for non-resource family %q", req.Scope.ContentFamily)
		}
	}

	resourcesByName := map[string]sdk.Fact{}
	kindCounts := map[string]int{}
	for _, fact := range result.Facts {
		if fact.SourceRef.ScopeID != claim.Scope.ID {
			t.Fatalf("fact %q source_ref.scope_id = %q, want %q", fact.Kind, fact.SourceRef.ScopeID, claim.Scope.ID)
		}
		if fact.SourceRef.GenerationID != claim.GenerationID {
			t.Fatalf("fact %q source_ref.generation_id = %q, want %q", fact.Kind, fact.SourceRef.GenerationID, claim.GenerationID)
		}
		kindCounts[fact.Kind]++
		if fact.Kind == gcpcloud.GCPCloudResourceFactKind {
			name, _ := fact.Payload["full_resource_name"].(string)
			if _, dup := resourcesByName[name]; dup {
				t.Fatalf("duplicate gcp_cloud_resource for %q", name)
			}
			resourcesByName[name] = fact
		}
	}

	// 5 from RESOURCE + 1 IAM-only + 1 relationship-only = 7 unique resources.
	if got := len(resourcesByName); got != 7 {
		t.Fatalf("unique gcp_cloud_resource count = %d, want 7", got)
	}
	vmFact := resourcesByName[vmName]
	if vmFact.Payload["display_name"] != "web-1" || vmFact.Payload["location"] != "us-central1-a" || vmFact.Payload["state"] != "RUNNING" {
		t.Fatalf("web-1 lost rich RESOURCE fields: display_name=%v location=%v state=%v",
			vmFact.Payload["display_name"], vmFact.Payload["location"], vmFact.Payload["state"])
	}
	if vmFact.Payload["content_family"] != "resource" {
		t.Fatalf("web-1 content_family = %v, want resource", vmFact.Payload["content_family"])
	}
	if _, ok := resourcesByName[iamOnlyName]; !ok {
		t.Fatalf("IAM-only asset %q was dropped", iamOnlyName)
	}
	if _, ok := resourcesByName[relOnlyName]; !ok {
		t.Fatalf("relationship-only asset %q was dropped", relOnlyName)
	}
	for _, wantKind := range []string{
		gcpcloud.GCPCloudResourceFactKind,
		gcpcloud.GCPCloudRelationshipFactKind,
		gcpcloud.GCPTagObservationFactKind,
		gcpcloud.GCPIAMPolicyObservationFactKind,
		gcpcloud.GCPIAMTrustPolicyFactKind,
		gcpcloud.GCPDNSRecordFactKind,
		gcpcloud.GCPImageReferenceFactKind,
		gcpcloud.GCPCollectionWarningFactKind,
	} {
		if kindCounts[wantKind] == 0 {
			t.Fatalf("missing expected fact kind %q (counts=%v)", wantKind, kindCounts)
		}
	}
}

func TestMultiFamilyLiveConfigAcceptsWithOrWithoutExplicitScopeID(t *testing.T) {
	t.Parallel()

	for _, withScopeID := range []bool{false, true} {
		scope := map[string]any{
			"parent_scope_kind":      "project",
			"parent_scope_id":        "boat-trader",
			"credential_ref":         "sa-boat-trader",
			"content_families":       []any{"RESOURCE", "IAM_POLICY", "RELATIONSHIP"},
			"direct_tags_enabled":    true,
			"effective_tags_enabled": true,
		}
		if withScopeID {
			scope["scope_id"] = "gcp:project:boat-trader:mixed:resource:global"
		}
		parsed, err := parseLiveConfig(map[string]any{
			"collector_instance_id": "gcp-cloud-cx-ops-qa",
			"scopes":                []any{scope},
		})
		if err != nil {
			t.Fatalf("parseLiveConfig(withScopeID=%v): %v", withScopeID, err)
		}
		cfg := gcpruntime.Config{CollectorInstanceID: parsed.CollectorInstanceID, Scopes: parsed.Scopes}
		resolved := cfg.ResolvedScopes()
		if len(resolved) != 3 {
			t.Fatalf("withScopeID=%v resolved=%d, want 3", withScopeID, len(resolved))
		}
		if !strings.HasSuffix(resolved[0].ScopeID, ":resource:global") {
			t.Fatalf("withScopeID=%v first resolved scope = %q", withScopeID, resolved[0].ScopeID)
		}
	}
}
