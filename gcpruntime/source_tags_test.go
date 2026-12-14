// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
)

func TestSourceEmitsOptInDirectAndEffectiveTagFacts(t *testing.T) {
	scopeCfg := testScope()
	scopeCfg.DirectTagsEnabled = true
	scopeCfg.EffectiveTagsEnabled = true
	resolved := scopeCfg.withDefaults()
	resource := gcpcloud.ResourceObservation{
		Name:           "//compute.googleapis.com/projects/sanitized-project/zones/us-central1-a/instances/api-1",
		AssetType:      "compute.googleapis.com/Instance",
		SourceRecordID: "assets/api-1",
	}
	provider := NewFixturePageProvider(map[string][]gcpcloud.AssetsListPage{
		resolved.ScopeID: {
			{Resources: []gcpcloud.ResourceObservation{resource}},
		},
	})
	tagProvider := &recordingTagProvider{
		pages: map[string][]TagPage{
			tagProviderKey(resource.Name, catalog.TagSourceKindDirect): {
				{Tags: map[string]string{"123/env": "prod"}, SourceURI: "resourcemanager://tagBindings.list"},
			},
			tagProviderKey(resource.Name, catalog.TagSourceKindEffective): {
				{
					Tags:             map[string]string{"123/env": "prod", "123/team": "platform"},
					InheritanceState: map[string]string{"123/env": "direct", "123/team": "inherited"},
					SourceURI:        "resourcemanager://effectiveTags.list",
				},
			},
		},
	}
	src := newSource(t, testConfig(scopeCfg), provider, nil)
	src.TagProvider = tagProvider

	collected, ok, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if !ok {
		t.Fatal("Next returned ok=false, want a generation")
	}
	envs := drainFacts(t, collected)
	if got := countKind(envs, gcpcloud.GCPTagObservationFactKind); got != 2 {
		t.Fatalf("tag fact count = %d, want 2 direct/effective facts", got)
	}
	seen := map[string]gcpcloud.Envelope{}
	for _, env := range envs {
		if env.FactKind != gcpcloud.GCPTagObservationFactKind {
			continue
		}
		payloadText := stringify(env.Payload)
		if containsAny(payloadText, "prod", "platform") {
			t.Fatalf("raw tag value leaked in payload: %s", payloadText)
		}
		seen[stringify(env.Payload["source_kind"])] = env
	}
	if _, ok := seen[catalog.TagSourceKindDirect]; !ok {
		t.Fatalf("direct tag fact missing: %#v", seen)
	}
	effective := seen[catalog.TagSourceKindEffective]
	if effective.FactKind == "" {
		t.Fatalf("effective tag fact missing: %#v", seen)
	}
	state, ok := effective.Payload["tag_inheritance_state"].(map[string]string)
	if !ok || state["123/team"] != "inherited" {
		t.Fatalf("effective tag inheritance state = %#v", effective.Payload["tag_inheritance_state"])
	}
	if len(tagProvider.requests) != 2 {
		t.Fatalf("tag requests = %d, want 2", len(tagProvider.requests))
	}
}

func TestSourceTagProviderWarningBecomesCollectionWarning(t *testing.T) {
	scopeCfg := testScope()
	scopeCfg.DirectTagsEnabled = true
	resolved := scopeCfg.withDefaults()
	resource := gcpcloud.ResourceObservation{
		Name:      "//compute.googleapis.com/projects/sanitized-project/zones/us-central1-a/instances/api-1",
		AssetType: "compute.googleapis.com/Instance",
	}
	provider := NewFixturePageProvider(map[string][]gcpcloud.AssetsListPage{
		resolved.ScopeID: {
			{Resources: []gcpcloud.ResourceObservation{resource}},
		},
	})
	src := newSource(t, testConfig(scopeCfg), provider, nil)
	src.TagProvider = warningTagProvider{warning: ProviderWarning{
		WarningKind: catalog.WarningKindPartialPermission,
		Outcome:     catalog.OutcomePartial,
		Reason:      "resource manager tag permission denied",
		SourceURI:   "resourcemanager://tagBindings.list",
	}}

	collected, ok, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if !ok {
		t.Fatal("Next returned ok=false, want a generation")
	}
	envs := drainFacts(t, collected)
	if got := countKind(envs, gcpcloud.GCPCollectionWarningFactKind); got != 1 {
		t.Fatalf("warning fact count = %d, want 1", got)
	}
	warning := firstEnvelopeKind(t, envs, gcpcloud.GCPCollectionWarningFactKind)
	if got := warning.Payload["warning_kind"]; got != catalog.WarningKindPartialPermission {
		t.Fatalf("warning_kind = %v, want partial_permission", got)
	}
	if got := warning.SourceRef.SourceURI; got != "resourcemanager://tagBindings.list" {
		t.Fatalf("source_uri = %v, want tagBindings source", got)
	}
}

func TestSourceMergesPaginatedTagPagesIntoOneFact(t *testing.T) {
	scopeCfg := testScope()
	scopeCfg.EffectiveTagsEnabled = true
	resolved := scopeCfg.withDefaults()
	resource := gcpcloud.ResourceObservation{
		Name:           "//compute.googleapis.com/projects/sanitized-project/zones/us-central1-a/instances/api-1",
		AssetType:      "compute.googleapis.com/Instance",
		SourceRecordID: "assets/api-1",
	}
	provider := NewFixturePageProvider(map[string][]gcpcloud.AssetsListPage{
		resolved.ScopeID: {
			{Resources: []gcpcloud.ResourceObservation{resource}},
		},
	})
	tagProvider := &recordingTagProvider{
		pages: map[string][]TagPage{
			tagProviderKey(resource.Name, catalog.TagSourceKindEffective): {
				{
					Tags:             map[string]string{"123/env": "prod"},
					InheritanceState: map[string]string{"123/env": "direct"},
					NextPageToken:    "PAGE2",
					SourceURI:        "resourcemanager://effectiveTags.list",
				},
				{
					Tags:             map[string]string{"123/team": "platform"},
					InheritanceState: map[string]string{"123/team": "inherited"},
					SourceURI:        "resourcemanager://effectiveTags.list",
				},
			},
		},
	}
	src := newSource(t, testConfig(scopeCfg), provider, nil)
	src.TagProvider = tagProvider

	collected, ok, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if !ok {
		t.Fatal("Next returned ok=false, want a generation")
	}
	envs := drainFacts(t, collected)
	if got := countKind(envs, gcpcloud.GCPTagObservationFactKind); got != 1 {
		t.Fatalf("tag fact count = %d, want one merged effective fact", got)
	}
	tag := firstEnvelopeKind(t, envs, gcpcloud.GCPTagObservationFactKind)
	fingerprints, ok := tag.Payload["tag_value_fingerprints"].(map[string]string)
	if !ok || len(fingerprints) != 2 {
		t.Fatalf("tag_value_fingerprints = %#v, want two merged entries", tag.Payload["tag_value_fingerprints"])
	}
	state, ok := tag.Payload["tag_inheritance_state"].(map[string]string)
	if !ok || state["123/team"] != "inherited" || state["123/env"] != "direct" {
		t.Fatalf("tag_inheritance_state = %#v, want merged states", tag.Payload["tag_inheritance_state"])
	}
	if len(tagProvider.requests) != 2 {
		t.Fatalf("tag requests = %d, want 2 pages", len(tagProvider.requests))
	}
	if got := tagProvider.requests[1].PageToken; got != "PAGE2" {
		t.Fatalf("second page token = %q, want PAGE2", got)
	}
}

type recordingTagProvider struct {
	pages    map[string][]TagPage
	requests []TagRequest
}

func (p *recordingTagProvider) FetchTagPage(_ context.Context, req TagRequest) (TagPage, error) {
	p.requests = append(p.requests, req)
	key := tagProviderKey(req.FullResourceName, req.SourceKind)
	pages := p.pages[key]
	if len(pages) == 0 {
		return TagPage{}, ProviderWarning{
			WarningKind: catalog.WarningKindUnsupported,
			Outcome:     catalog.OutcomeUnsupported,
			Reason:      "test tag page missing",
			SourceURI:   "resourcemanager://test",
		}
	}
	if strings.TrimSpace(req.PageToken) == "" {
		return pages[0], nil
	}
	for i, page := range pages {
		if strings.TrimSpace(page.NextPageToken) == strings.TrimSpace(req.PageToken) {
			if i+1 < len(pages) {
				return pages[i+1], nil
			}
			break
		}
	}
	return TagPage{}, ProviderWarning{
		WarningKind: catalog.WarningKindPageTokenExpired,
		Outcome:     catalog.OutcomePartial,
		Reason:      "test tag page token expired",
		SourceURI:   "resourcemanager://test",
	}
}

type warningTagProvider struct {
	warning ProviderWarning
}

func (p warningTagProvider) FetchTagPage(context.Context, TagRequest) (TagPage, error) {
	return TagPage{}, p.warning
}

type perSourceKindWarningTagProvider struct {
	warnings map[string]ProviderWarning
}

func (p perSourceKindWarningTagProvider) FetchTagPage(_ context.Context, req TagRequest) (TagPage, error) {
	return TagPage{}, p.warnings[req.SourceKind]
}

func TestSourceAggregatesTagWarningsAcrossResourcesAndSourceKinds(t *testing.T) {
	scopeCfg := testScope()
	scopeCfg.DirectTagsEnabled = true
	scopeCfg.EffectiveTagsEnabled = true
	resolved := scopeCfg.withDefaults()
	resources := []gcpcloud.ResourceObservation{
		{
			Name:      "//compute.googleapis.com/projects/sanitized-project/zones/us-central1-a/instances/api-1",
			AssetType: "compute.googleapis.com/Instance",
		},
		{
			Name:      "//compute.googleapis.com/projects/sanitized-project/zones/us-central1-a/instances/api-2",
			AssetType: "compute.googleapis.com/Instance",
		},
		{
			Name:      "//compute.googleapis.com/projects/sanitized-project/zones/us-central1-a/instances/api-3",
			AssetType: "compute.googleapis.com/Instance",
		},
	}
	provider := NewFixturePageProvider(map[string][]gcpcloud.AssetsListPage{
		resolved.ScopeID: {{Resources: resources}},
	})
	src := newSource(t, testConfig(scopeCfg), provider, nil)
	src.TagProvider = perSourceKindWarningTagProvider{
		warnings: map[string]ProviderWarning{
			catalog.TagSourceKindDirect: {
				WarningKind: catalog.WarningKindPartialPermission,
				Outcome:     catalog.OutcomePartial,
				Reason:      "direct tagBindings permission denied",
				SourceURI:   catalog.TagBindingsSourceURI,
			},
			catalog.TagSourceKindEffective: {
				WarningKind: catalog.WarningKindPartialPermission,
				Outcome:     catalog.OutcomePartial,
				Reason:      "effectiveTags permission denied",
				SourceURI:   catalog.EffectiveTagsSourceURI,
			},
		},
	}

	collected, ok, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if !ok {
		t.Fatal("Next returned ok=false, want a generation")
	}

	claim := sdkcollector.Claim{
		CollectorKind: CollectorKind,
		SourceSystem:  CollectorKind,
		InstanceID:    "gcp-collector-1",
		Scope:         sdkcollector.Scope{ID: resolved.ScopeID, Kind: "account"},
		GenerationID:  collected.Generation.GenerationID,
		SourceRunID:   collected.Generation.GenerationID,
		FencingToken:  "1",
	}
	result, err := ToSDKResult(claim, collected)
	if err != nil {
		t.Fatalf("ToSDKResult: %v", err)
	}

	type factKey struct {
		kind string
		key  string
	}
	seen := make(map[factKey]sdkcollector.Fact, len(result.Facts))
	warningsByRecord := map[string]sdkcollector.Fact{}
	for _, fact := range result.Facts {
		k := factKey{kind: fact.Kind, key: fact.StableKey}
		if _, dup := seen[k]; dup {
			t.Fatalf("duplicate (FactKind, StableKey) in SDK result: (%q, %q)", fact.Kind, fact.StableKey)
		}
		seen[k] = fact
		if fact.Kind == gcpcloud.GCPCollectionWarningFactKind {
			warningsByRecord[fact.SourceRef.RecordID] = fact
		}
	}

	if got := len(warningsByRecord); got != 2 {
		t.Fatalf("warning fact count = %d, want 2 aggregated warnings (direct + effective)", got)
	}
	for _, want := range []struct {
		recordID  string
		sourceURI string
		reason    string
	}{
		{
			recordID:  "tags:" + catalog.TagSourceKindDirect + ":" + catalog.WarningKindPartialPermission + ":" + catalog.OutcomePartial,
			sourceURI: catalog.TagBindingsSourceURI,
			reason:    "direct tagBindings permission denied",
		},
		{
			recordID:  "tags:" + catalog.TagSourceKindEffective + ":" + catalog.WarningKindPartialPermission + ":" + catalog.OutcomePartial,
			sourceURI: catalog.EffectiveTagsSourceURI,
			reason:    "effectiveTags permission denied",
		},
	} {
		fact, ok := warningsByRecord[want.recordID]
		if !ok {
			t.Fatalf("missing aggregated warning with record_id %q; got keys %#v", want.recordID, warningsByRecord)
		}
		if fact.SourceRef.URI != want.sourceURI {
			t.Fatalf("record_id %q source_uri = %q, want %q", want.recordID, fact.SourceRef.URI, want.sourceURI)
		}
		if got := fact.Payload["hidden_count"]; got != 3 {
			t.Fatalf("record_id %q hidden_count = %v, want 3", want.recordID, got)
		}
		if got := fact.Payload["reason"]; got != want.reason {
			t.Fatalf("record_id %q reason = %v, want %q", want.recordID, got, want.reason)
		}
	}
}

func tagProviderKey(fullResourceName string, sourceKind string) string {
	return strings.TrimSpace(fullResourceName) + "\x00" + strings.TrimSpace(sourceKind)
}

func stringify(v any) string {
	return fmt.Sprintf("%v", v)
}

func containsAny(haystack string, needles ...string) bool {
	for _, needle := range needles {
		if strings.Contains(haystack, needle) {
			return true
		}
	}
	return false
}

var _ TagProvider = (*recordingTagProvider)(nil)
