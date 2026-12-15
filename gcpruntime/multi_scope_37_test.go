// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
)

func TestMultiContentFamiliesExpandPerTarget(t *testing.T) {
	t.Parallel()
	cfg := testConfig(ScopeConfig{
		ParentScopeKind: catalog.ParentScopeProject, ParentScopeID: "my-project", CredentialRef: "sa",
		ContentFamilies: []string{"RESOURCE", "iam-policy", "RELATIONSHIP", "resource"}, FencingToken: 1,
		DirectTagsEnabled: true, EffectiveTagsEnabled: true, QuotaProjectID: "quota-1",
	})
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	resolved := cfg.ResolvedScopes()
	if len(resolved) != 3 {
		t.Fatalf("resolved = %d, want 3 deduped families: %#v", len(resolved), resolved)
	}
	seenIDs := map[string]bool{}
	tagShards := 0
	for _, s := range resolved {
		if seenIDs[s.ScopeID] {
			t.Fatalf("duplicate scope id %q", s.ScopeID)
		}
		seenIDs[s.ScopeID] = true
		if s.QuotaProjectID != "quota-1" {
			t.Fatalf("scope quota not carried: %#v", s)
		}
		// Tags run once per target: only the resource shard keeps them.
		if s.DirectTagsEnabled || s.EffectiveTagsEnabled {
			tagShards++
			if s.ContentFamily != "resource" || !s.DirectTagsEnabled || !s.EffectiveTagsEnabled {
				t.Fatalf("tags on non-resource shard: %#v", s)
			}
		}
	}
	if tagShards != 1 {
		t.Fatalf("tag shards = %d, want exactly 1 (resource)", tagShards)
	}
	// Backwards compatibility: single content_family still yields one shard.
	single := testConfig(testScope())
	if got := len(single.ResolvedScopes()); got != 1 {
		t.Fatalf("single resolved = %d, want 1", got)
	}
	if single.ResolvedScopes()[0].ContentFamily != "resource" {
		t.Fatalf("single family = %q", single.ResolvedScopes()[0].ContentFamily)
	}
}

func TestQuotaProjectHeaderOnCAIAndTagRequests(t *testing.T) {
	t.Parallel()
	scopeCfg := testScope()
	scopeCfg.QuotaProjectID = "scope-quota"
	resolved := scopeCfg.withDefaults()
	var caiHeader, tagHeader string
	cai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caiHeader = r.Header.Get("X-Goog-User-Project")
		_, _ = w.Write([]byte(`{"readTime":"2026-06-16T12:00:00Z","assets":[]}`))
	}))
	defer cai.Close()
	rm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tagHeader = r.Header.Get("X-Goog-User-Project")
		_, _ = w.Write([]byte(`{"tagBindings":[]}`))
	}))
	defer rm.Close()
	client := LiveClient{TokenSource: staticTokenSource("tok"), HTTPClient: cai.Client(), Endpoint: cai.URL, ResourceManagerEndpoint: rm.URL}
	if _, err := client.FetchPage(context.Background(), PageRequest{Scope: resolved}); err != nil {
		t.Fatalf("FetchPage: %v", err)
	}
	client.HTTPClient = rm.Client()
	if _, err := client.FetchTagPage(context.Background(), TagRequest{Scope: resolved, FullResourceName: "//compute.googleapis.com/projects/p/zones/z/instances/i", SourceKind: catalog.TagSourceKindDirect}); err != nil {
		t.Fatalf("FetchTagPage: %v", err)
	}
	if caiHeader != "scope-quota" || tagHeader != "scope-quota" {
		t.Fatalf("quota headers cai=%q tag=%q, want scope-quota on both", caiHeader, tagHeader)
	}
	// Each content family maps to its CAI contentType.
	for family, want := range map[string]string{"resource": "RESOURCE", "iam_policy": "IAM_POLICY", "relationship": "RELATIONSHIP"} {
		got, err := liveContentType(family)
		if err != nil || got != want {
			t.Fatalf("liveContentType(%q) = %q,%v want %s", family, got, err, want)
		}
	}
}

func TestFreshnessHintDeterministicAndBudgetPartial(t *testing.T) {
	t.Parallel()
	scopeCfg := testScope()
	resolved := scopeCfg.withDefaults()
	pages := map[string][]gcpcloud.AssetsListPage{resolved.ScopeID: {readFixturePage(t, "assets_list_page1.json"), readFixturePage(t, "assets_list_page2.json")}}
	src := newSource(t, testConfig(scopeCfg), NewFixturePageProvider(pages), nil)
	snap, ok, err := src.Next(context.Background())
	if !ok || err != nil {
		t.Fatalf("Next ok=%v err=%v", ok, err)
	}
	if snap.Generation.FreshnessHint == "" || strings.Contains(snap.Generation.FreshnessHint, "2026") {
		t.Fatalf("FreshnessHint = %q, want content digest", snap.Generation.FreshnessHint)
	}
	if snap.Generation.FreshnessHint != ContentDigest(snap.Envelopes) {
		t.Fatal("FreshnessHint differs from ContentDigest")
	}
	claim := sdkcollector.Claim{CollectorKind: "gcp", SourceSystem: "gcp", GenerationID: "g1", FencingToken: "1"}
	result, err := ToSDKResult(claim, snap)
	if err != nil {
		t.Fatalf("ToSDKResult: %v", err)
	}
	if result.Generation.FreshnessHint != snap.Generation.FreshnessHint {
		t.Fatalf("sdk freshness = %q want %q", result.Generation.FreshnessHint, snap.Generation.FreshnessHint)
	}
	// Stability: same content, second source, same hint.
	src2 := newSource(t, testConfig(scopeCfg), NewFixturePageProvider(pages), nil)
	snap2, _, err := src2.Next(context.Background())
	if err != nil {
		t.Fatalf("Next2: %v", err)
	}
	if snap2.Generation.FreshnessHint != snap.Generation.FreshnessHint {
		t.Fatalf("hints differ: %q vs %q", snap2.Generation.FreshnessHint, snap.Generation.FreshnessHint)
	}
	// Streaming budget: MaxPages=1 with a second page pending -> partial.
	budgetSrc := newSource(t, testConfig(scopeCfg), NewFixturePageProvider(pages), nil)
	budgetSrc.MaxPagesPerScope = 1
	partialSnap, ok, err := budgetSrc.Next(context.Background())
	if !ok || err != nil {
		t.Fatalf("budget Next ok=%v err=%v", ok, err)
	}
	if !partialSnap.Partial {
		t.Fatal("budget snapshot Partial = false, want true")
	}
	partialResult, err := ToSDKResult(claim, partialSnap)
	if err != nil {
		t.Fatalf("ToSDKResult(partial): %v", err)
	}
	if partialResult.State != sdkcollector.ResultPartial {
		t.Fatalf("state = %q want partial", partialResult.State)
	}
	if partialResult.Generation.FreshnessHint == "" {
		t.Fatal("partial FreshnessHint empty")
	}
}

func TestFreshnessHelpersAndContentFamilyValidation(t *testing.T) {
	t.Parallel()
	if ContentDigest(nil) != "" {
		t.Fatal("empty digest must be empty")
	}
	env := gcpcloud.Envelope{FactKind: "k", StableFactKey: "s", Payload: map[string]any{"a": "b"}}
	if EnvelopeBytes(env) <= 0 || ContentDigest([]gcpcloud.Envelope{env}) == "" {
		t.Fatal("envelope helpers returned empty")
	}
	for _, f := range []string{"RESOURCE", "iam_policy", "relationship", "org-policy", "access_policy", "os_inventory"} {
		if !ValidContentFamily(f) {
			t.Fatalf("ValidContentFamily(%q) = false", f)
		}
	}
	if ValidContentFamily("bogus") {
		t.Fatal("bogus family accepted")
	}
	src := &Source{MaxRecordsPerScope: 2}
	if !src.budgetExceeded(0, 2, 0) || src.budgetExceeded(0, 1, 0) {
		t.Fatal("record budget check wrong")
	}
	src = &Source{MaxBytesPerScope: 10}
	if !src.budgetExceeded(0, 0, 10) {
		t.Fatal("byte budget check wrong")
	}
}

func TestExplicitScopeIDPreservedForSingleFamily(t *testing.T) {
	t.Parallel()
	cfg := testConfig(ScopeConfig{ScopeID: "custom-id", ParentScopeKind: catalog.ParentScopeProject, ParentScopeID: "p", CredentialRef: "sa", ContentFamily: "resource", FencingToken: 1})
	if got := cfg.ResolvedScopes()[0].ScopeID; got != "custom-id" {
		t.Fatalf("ScopeID = %q want custom-id", got)
	}
	if ContentDigest([]gcpcloud.Envelope{}) != "" {
		t.Fatal("empty slice digest must be empty")
	}
}
