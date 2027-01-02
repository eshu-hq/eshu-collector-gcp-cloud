// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"reflect"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
)

func TestTruncationWarningEnvelopeAndHelpers(t *testing.T) {
	t.Parallel()

	snap := CollectedSnapshot{
		Scope: ScopeInfo{
			ScopeID: "gcp:project:proj-123:mixed:resource:global",
			Metadata: map[string]string{
				"collector_instance_id": "gcp-collector-1",
				"parent_scope_kind":     string(catalog.ParentScopeProject),
				"asset_type_family":     "mixed",
				"content_family":        "resource",
				"location_bucket":       "global",
			},
		},
		Generation: GenerationInfo{
			GenerationID: "gen-1",
			ObservedAt:   time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC),
		},
	}

	env, err := TruncationWarningEnvelope(snap, 0)
	if err != nil {
		t.Fatalf("TruncationWarningEnvelope(snap, 0) error = %v", err)
	}
	if env.FactKind != gcpcloud.GCPCollectionWarningFactKind {
		t.Fatalf("FactKind = %q, want %q", env.FactKind, gcpcloud.GCPCollectionWarningFactKind)
	}
	pair, err := TruncationWarningEnvelopes(snap, 0)
	if err != nil {
		t.Fatalf("TruncationWarningEnvelopes(snap, 0) error = %v", err)
	}
	if len(pair) != 2 || pair[0].FactKind != gcpcloud.GCPCollectionWarningFactKind || pair[1].FactKind != gcpcloud.CloudWarningFactKind {
		t.Fatalf("TruncationWarningEnvelopes kinds = %+v, want [gcp_collection_warning cloud.warning]", pair)
	}
	if !HasWarningEnvelope([]gcpcloud.Envelope{env}) {
		t.Fatal("HasWarningEnvelope(legacy) = false, want true")
	}
	if !HasWarningEnvelope([]gcpcloud.Envelope{pair[1]}) {
		t.Fatal("HasWarningEnvelope(canonical) = false, want true")
	}
	if HasWarningEnvelope([]gcpcloud.Envelope{{FactKind: gcpcloud.GCPCloudResourceFactKind}}) {
		t.Fatal("HasWarningEnvelope = true for non-warning envelope, want false")
	}
	if HasWarningEnvelope(nil) {
		t.Fatal("HasWarningEnvelope(nil) = true, want false")
	}

	badSnap := CollectedSnapshot{
		Scope: ScopeInfo{ScopeID: "too-short"},
	}
	if _, err := TruncationWarningEnvelope(badSnap, 2); err == nil {
		t.Fatal("TruncationWarningEnvelope(badSnap) error = nil, want error")
	}
	if _, err := TruncationWarningEnvelopes(badSnap, 2); err == nil {
		t.Fatal("TruncationWarningEnvelopes(badSnap) error = nil, want error")
	}
	if got := parentScopeIDFromScopeID("too-short"); got != "" {
		t.Fatalf("parentScopeIDFromScopeID(too-short) = %q, want empty", got)
	}
	if got := parentScopeIDFromScopeID("gcp:project:my-proj:mixed:resource:global"); got != "my-proj" {
		t.Fatalf("parentScopeIDFromScopeID = %q, want my-proj", got)
	}
}

func TestStripVolatileKeysAndEnvelopeBytesBranches(t *testing.T) {
	t.Parallel()

	input := map[string]any{
		"read_time": "2026-12-14T00:00:00Z",
		"tags":      []string{"a", "b"},
		"items": []any{
			map[string]any{"name": "one", "read_time": "drop-me"},
			"literal",
		},
		"nested_maps": []map[string]any{
			{"k": "v", "read_time": "drop-nested"},
		},
	}

	cleaned, ok := stripVolatileKeys(input).(map[string]any)
	if !ok {
		t.Fatalf("stripVolatileKeys returned %T, want map[string]any", cleaned)
	}
	if _, exists := cleaned["read_time"]; exists {
		t.Fatal("top-level read_time was not stripped")
	}
	if _, exists := input["read_time"]; !exists {
		t.Fatal("input map was mutated")
	}
	if !reflect.DeepEqual(cleaned["tags"], []string{"a", "b"}) {
		t.Fatalf("tags = %#v, want [a b]", cleaned["tags"])
	}
	items, ok := cleaned["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("items = %#v, want 2-element []any", cleaned["items"])
	}
	item0, ok := items[0].(map[string]any)
	if !ok {
		t.Fatalf("items[0] = %T, want map[string]any", items[0])
	}
	if _, exists := item0["read_time"]; exists {
		t.Fatal("nested []any map read_time was not stripped")
	}
	nestedMaps, ok := cleaned["nested_maps"].([]any)
	if !ok || len(nestedMaps) != 1 {
		t.Fatalf("nested_maps = %#v, want 1-element []any", cleaned["nested_maps"])
	}
	nm0, ok := nestedMaps[0].(map[string]any)
	if !ok {
		t.Fatalf("nested_maps[0] = %T, want map[string]any", nestedMaps[0])
	}
	if _, exists := nm0["read_time"]; exists {
		t.Fatal("[]map[string]any read_time was not stripped")
	}

	if got := ContentDigest(nil); got != "" {
		t.Fatalf("ContentDigest(nil) = %q, want empty", got)
	}
	unmarshalable := gcpcloud.Envelope{
		FactKind:      gcpcloud.GCPCloudResourceFactKind,
		StableFactKey: "k1",
		Payload:       map[string]any{"bad": func() {}},
	}
	if got := ContentDigest([]gcpcloud.Envelope{unmarshalable}); got == "" {
		t.Fatal("ContentDigest with unmarshalable payload = empty, want fallback digest")
	}
	if got := EnvelopeBytes(unmarshalable); got != len(unmarshalable.StableFactKey)+len(unmarshalable.FactKind) {
		t.Fatalf("EnvelopeBytes(unmarshalable) = %d, want %d", got, len(unmarshalable.StableFactKey)+len(unmarshalable.FactKind))
	}
}
