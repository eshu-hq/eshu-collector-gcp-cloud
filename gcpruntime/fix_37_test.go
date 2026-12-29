// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
)

func TestConfigValidateRejectsBogusBlankAndExplicitMultiScope(t *testing.T) {
	t.Parallel()
	bogus := testScope()
	bogus.ContentFamilies = []string{"BOGUS_FAMILY"}
	if err := testConfig(bogus).Validate(); err == nil || !strings.Contains(err.Error(), "BOGUS_FAMILY") {
		t.Fatalf("bogus family err = %v", err)
	}
	blank := testScope()
	blank.ContentFamily = ""
	blank.ContentFamilies = []string{"", "  "}
	if err := testConfig(blank).Validate(); err == nil || !strings.Contains(err.Error(), "blank") {
		t.Fatalf("blank families err = %v", err)
	}
	bogusSingle := testScope()
	bogusSingle.ContentFamily = "BOGUS_FAMILY"
	if err := testConfig(bogusSingle).Validate(); err == nil {
		t.Fatal("bogus single content_family accepted")
	}
	explicit := testScope()
	explicit.ScopeID = "custom-id"
	explicit.ContentFamilies = []string{"RESOURCE", "IAM_POLICY"}
	if err := testConfig(explicit).Validate(); err == nil || !strings.Contains(err.Error(), "scope_id") {
		t.Fatalf("explicit scope_id + multi err = %v", err)
	}
	// Explicit id with a single family still validates and is preserved.
	single := testScope()
	single.ScopeID = "custom-id"
	if err := testConfig(single).Validate(); err != nil {
		t.Fatalf("explicit single Validate: %v", err)
	}
	if got := testConfig(single).ResolvedScopes()[0].ScopeID; got != "custom-id" {
		t.Fatalf("ScopeID = %q want custom-id", got)
	}
}

func TestConfigValidateRejectsUnboundedAssetTypeFamily(t *testing.T) {
	t.Parallel()
	for _, valid := range []string{"", "mixed", "compute", "bigquery", "storage"} {
		scope := testScope()
		scope.AssetTypeFamily = valid
		if err := testConfig(scope).Validate(); err != nil {
			t.Fatalf("Validate(asset_type_family=%q) error = %v, want nil", valid, err)
		}
	}
	for _, hostile := range []string{
		"projects/secret-123/evil",
		"my-secret-project-123",
		"compute/instances",
		"compute, storage.googleapis.com/Bucket",
	} {
		scope := testScope()
		scope.AssetTypeFamily = hostile
		err := testConfig(scope).Validate()
		if err == nil {
			t.Fatalf("Validate(asset_type_family=%q) error = nil, want rejection", hostile)
		}
		if strings.Contains(err.Error(), "secret-123") || strings.Contains(err.Error(), "evil") {
			t.Fatalf("Validate error leaked hostile family: %v", err)
		}
	}
}

func TestLegacySingleContentFamilyCasePreservesScopeID(t *testing.T) {
	t.Parallel()
	upper := testScope()
	upper.ContentFamily = "RESOURCE"
	resolved := testConfig(upper).ResolvedScopes()
	if len(resolved) != 1 || resolved[0].ContentFamily != "RESOURCE" {
		t.Fatalf("legacy RESOURCE resolved = %#v", resolved)
	}
	if !strings.Contains(resolved[0].ScopeID, ":RESOURCE:") {
		t.Fatalf("legacy ScopeID = %q, want :RESOURCE: segment", resolved[0].ScopeID)
	}
	lower := testScope()
	lower.ContentFamily = "resource"
	resolved = testConfig(lower).ResolvedScopes()
	if resolved[0].ContentFamily != "resource" || !strings.Contains(resolved[0].ScopeID, ":resource:") {
		t.Fatalf("legacy resource resolved = %#v", resolved)
	}
}

func TestTagsFetchedOncePerMultiFamilyTarget(t *testing.T) {
	t.Parallel()
	scopeCfg := testScope()
	scopeCfg.ContentFamily = ""
	scopeCfg.ContentFamilies = []string{"RESOURCE", "IAM_POLICY", "RELATIONSHIP"}
	scopeCfg.DirectTagsEnabled = true
	scopeCfg.EffectiveTagsEnabled = true
	resource := gcpcloud.ResourceObservation{
		Name:           "//compute.googleapis.com/projects/my-project/zones/us-central1-a/instances/api-1",
		AssetType:      "compute.googleapis.com/Instance",
		SourceRecordID: "assets/api-1",
	}
	pages := map[string][]gcpcloud.AssetsListPage{}
	for _, resolved := range testConfig(scopeCfg).ResolvedScopes() {
		pages[resolved.ScopeID] = []gcpcloud.AssetsListPage{{Resources: []gcpcloud.ResourceObservation{resource}}}
	}
	tagProvider := &recordingTagProvider{pages: map[string][]TagPage{
		tagProviderKey(resource.Name, catalog.TagSourceKindDirect):    {{Tags: map[string]string{"123/env": "prod"}, SourceURI: "resourcemanager://tagBindings.list"}},
		tagProviderKey(resource.Name, catalog.TagSourceKindEffective): {{Tags: map[string]string{"123/team": "platform"}, SourceURI: "resourcemanager://effectiveTags.list"}},
	}}
	src := newSource(t, testConfig(scopeCfg), NewFixturePageProvider(pages), nil)
	src.TagProvider = tagProvider
	for {
		_, ok, err := src.Next(context.Background())
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		if !ok {
			break
		}
	}
	// 3 shards x 1 resource, but tags only on the resource shard:
	// one direct + one effective call total, not 3x.
	if got := len(tagProvider.requests); got != 2 {
		t.Fatalf("FetchTagPage calls = %d, want 2 (once per target): %#v", got, tagProvider.requests)
	}
}

func TestContentDigestIgnoresReadTime(t *testing.T) {
	t.Parallel()
	base := func(readTime string) gcpcloud.Envelope {
		return gcpcloud.Envelope{
			FactKind: "gcp_cloud_resource", StableFactKey: "k1",
			Payload: map[string]any{
				"full_resource_name": "//compute.googleapis.com/projects/p/instances/i",
				"read_time":          readTime,
				"attributes":         map[string]any{"read_time": readTime, "state": "RUNNING"},
			},
		}
	}
	first := ContentDigest([]gcpcloud.Envelope{base("2026-06-16T12:00:00Z")})
	second := ContentDigest([]gcpcloud.Envelope{base("2026-06-16T12:05:00Z")})
	if first == "" || first != second {
		t.Fatalf("digests differ across read_time: %q vs %q", first, second)
	}
	changed := base("2026-06-16T12:00:00Z")
	changed.Payload["attributes"].(map[string]any)["state"] = "STOPPED"
	if ContentDigest([]gcpcloud.Envelope{changed}) == first {
		t.Fatal("digest must still move when real content changes")
	}
}

func TestScopeQuotaProjectOverridesClientDefault(t *testing.T) {
	t.Parallel()
	var header string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header = r.Header.Get("X-Goog-User-Project")
		_, _ = w.Write([]byte(`{"readTime":"2026-06-16T12:00:00Z","assets":[]}`))
	}))
	defer server.Close()
	scopeCfg := testScope()
	scopeCfg.QuotaProjectID = "scope-quota"
	client := LiveClient{
		TokenSource: staticTokenSource("tok"), HTTPClient: server.Client(), Endpoint: server.URL,
		QuotaProjectID: "client-default-quota",
	}
	if _, err := client.FetchPage(context.Background(), PageRequest{Scope: scopeCfg.withDefaults()}); err != nil {
		t.Fatalf("FetchPage: %v", err)
	}
	if header != "scope-quota" {
		t.Fatalf("quota header = %q, want scope-level scope-quota over client default", header)
	}
}

func TestPerAttemptTimeoutDegradesToProviderWarning(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer server.Close()
	client := LiveClient{
		TokenSource: staticTokenSource("tok"), HTTPClient: server.Client(), Endpoint: server.URL,
		RequestTimeout: 20 * time.Millisecond, MaxAttempts: 1,
	}
	_, err := client.FetchPage(context.Background(), PageRequest{Scope: testScope().withDefaults()})
	var warning ProviderWarning
	if !errors.As(err, &warning) {
		t.Fatalf("err = %v (%T), want ProviderWarning", err, err)
	}
	if !warning.Retryable || warning.WarningKind != catalog.WarningKindUnavailable {
		t.Fatalf("warning = %+v, want retryable unavailable", warning)
	}
}
