// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
)

func TestLiveEnvelopeMergerReplaceRespectsMaxPageBytes(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
	const (
		frn       = "//storage.googleapis.com/budget-bucket"
		assetType = "storage.googleapis.com/Bucket"
	)

	stub := gcpcloud.Envelope{
		FactKind:      gcpcloud.GCPCloudResourceFactKind,
		SchemaVersion: gcpcloud.GCPCloudResourceSchemaVersion,
		StableFactKey: "res:stub",
		ObservedAt:    now,
		Payload: map[string]any{
			"full_resource_name": frn,
			"asset_type":         assetType,
			"content_family":     "iam_policy",
		},
	}
	rich := gcpcloud.Envelope{
		FactKind:      gcpcloud.GCPCloudResourceFactKind,
		SchemaVersion: gcpcloud.GCPCloudResourceSchemaVersion,
		StableFactKey: "res:rich",
		ObservedAt:    now.Add(time.Second),
		Payload: map[string]any{
			"full_resource_name": frn,
			"asset_type":         assetType,
			"content_family":     "resource",
			"location":           "us-central1",
			"display_name":       "budget-bucket",
			"attributes": map[string]any{
				"blob": strings.Repeat("x", 5000),
			},
		},
	}

	stubBytes := gcpruntime.EnvelopeBytes(stub)
	richBytes := gcpruntime.EnvelopeBytes(rich)
	maxBytes := stubBytes + 10
	if richBytes <= maxBytes {
		t.Fatalf("test setup error: richBytes=%d must exceed maxBytes=%d", richBytes, maxBytes)
	}

	merger := newLiveEnvelopeMerger(ResourceUse{
		MaxRecordsPerClaim: 100,
		MaxPageBytes:       maxBytes,
	})
	if truncated := merger.add("project\x00p1", stub); truncated {
		t.Fatal("adding initial stub unexpectedly truncated")
	}
	if merger.byteCount != stubBytes || merger.byteCount > maxBytes {
		t.Fatalf("byteCount after stub = %d, want %d (<= %d)", merger.byteCount, stubBytes, maxBytes)
	}

	if truncated := merger.add("project\x00p1", rich); !truncated {
		t.Fatalf("replacing stub (%dB) with rich (%dB) under MaxPageBytes=%d did not report truncation (byteCount=%d)", stubBytes, richBytes, maxBytes, merger.byteCount)
	}
	if merger.byteCount > maxBytes {
		t.Fatalf("byteCount = %d exceeded MaxPageBytes = %d", merger.byteCount, maxBytes)
	}
	got := merger.envelopes
	if len(got) != 1 || got[0].StableFactKey != "res:stub" {
		t.Fatalf("expected existing stub to remain intact, got %+v", got)
	}

	// Verify replacement succeeds when the rich envelope fits within MaxPageBytes.
	roomy := newLiveEnvelopeMerger(ResourceUse{
		MaxRecordsPerClaim: 100,
		MaxPageBytes:       richBytes + 64,
	})
	if roomy.add("project\x00p1", stub) {
		t.Fatal("adding stub to roomy merger unexpectedly truncated")
	}
	if roomy.add("project\x00p1", rich) {
		t.Fatal("replacing stub with fitting rich envelope unexpectedly truncated")
	}
	if roomy.byteCount != richBytes {
		t.Fatalf("roomy byteCount = %d, want %d", roomy.byteCount, richBytes)
	}
	if len(roomy.envelopes) != 1 || roomy.envelopes[0].StableFactKey != "res:rich" {
		t.Fatalf("expected rich envelope after fitting replacement, got %+v", roomy.envelopes)
	}
}

func TestDedupeDualIndexInvariant(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 14, 20, 0, 0, 0, time.UTC)
	const (
		frn       = "//compute.googleapis.com/projects/p1/zones/us-central1-a/instances/vm-1"
		assetType = "compute.googleapis.com/Instance"
	)

	assertNoDuplicates := func(t *testing.T, label string, envs []gcpcloud.Envelope) {
		t.Helper()
		seenFact := make(map[factEnvelopeKey]struct{}, len(envs))
		seenRes := make(map[resourceEnvelopeKey]struct{}, len(envs))
		for _, env := range envs {
			fk := factEnvelopeKey{factKind: env.FactKind, stableKey: env.StableFactKey}
			if _, dup := seenFact[fk]; dup {
				t.Fatalf("%s: duplicate (FactKind, StableFactKey) = (%q, %q)", label, env.FactKind, env.StableFactKey)
			}
			seenFact[fk] = struct{}{}
			if env.FactKind == gcpcloud.GCPCloudResourceFactKind {
				if rk, ok := resourceKeyForEnvelope(env); ok {
					if _, dup := seenRes[rk]; dup {
						t.Fatalf("%s: duplicate (FRN, asset_type) = (%q, %q)", label, rk.fullResourceName, rk.assetType)
					}
					seenRes[rk] = struct{}{}
				}
			}
		}
	}

	envA := gcpcloud.Envelope{
		FactKind:      gcpcloud.GCPCloudResourceFactKind,
		SchemaVersion: gcpcloud.GCPCloudResourceSchemaVersion,
		StableFactKey: "S1",
		ObservedAt:    now,
		Payload: map[string]any{
			"full_resource_name": frn,
			"asset_type":         assetType,
			"content_family":     "iam_policy",
		},
	}
	envB := gcpcloud.Envelope{
		FactKind:      gcpcloud.GCPCloudResourceFactKind,
		SchemaVersion: gcpcloud.GCPCloudResourceSchemaVersion,
		StableFactKey: "S2",
		ObservedAt:    now.Add(time.Second),
		Payload: map[string]any{
			"content_family": "relationship",
		},
	}
	envC := gcpcloud.Envelope{
		FactKind:      gcpcloud.GCPCloudResourceFactKind,
		SchemaVersion: gcpcloud.GCPCloudResourceSchemaVersion,
		StableFactKey: "S2",
		ObservedAt:    now.Add(2 * time.Second),
		Payload: map[string]any{
			"full_resource_name": frn,
			"asset_type":         assetType,
			"content_family":     "resource",
			"location":           "us-central1-a",
			"display_name":       "vm-1",
			"attributes":         map[string]any{"status": "RUNNING"},
		},
	}

	t.Run("probe_A_B_C_cross_slot_collision", func(t *testing.T) {
		t.Parallel()
		// dedupeClaimEnvelopes
		deduped := dedupeClaimEnvelopes([]gcpcloud.Envelope{envA, envB, envC})
		assertNoDuplicates(t, "dedupeClaimEnvelopes", deduped)
		if len(deduped) != 1 || deduped[0].StableFactKey != "S2" || deduped[0].Payload["content_family"] != "resource" {
			t.Fatalf("dedupeClaimEnvelopes = %+v, want single rich envC", deduped)
		}

		// liveEnvelopeMerger
		merger := newLiveEnvelopeMerger(ResourceUse{MaxRecordsPerClaim: 100, MaxPageBytes: 1 << 20})
		for _, env := range []gcpcloud.Envelope{envA, envB, envC} {
			if merger.add("project\x00p1", env) {
				t.Fatalf("unexpected truncation on %s", env.StableFactKey)
			}
		}
		merged := merger.result()
		assertNoDuplicates(t, "liveEnvelopeMerger", merged)
		if len(merged) != 1 || merged[0].StableFactKey != "S2" || merged[0].Payload["content_family"] != "resource" {
			t.Fatalf("liveEnvelopeMerger = %+v, want single rich envC", merged)
		}
	})

	t.Run("fact_index_upgrade_registers_resource_index", func(t *testing.T) {
		t.Parallel()
		envD := gcpcloud.Envelope{
			FactKind:      gcpcloud.GCPCloudResourceFactKind,
			SchemaVersion: gcpcloud.GCPCloudResourceSchemaVersion,
			StableFactKey: "S3",
			ObservedAt:    now.Add(3 * time.Second),
			Payload: map[string]any{
				"full_resource_name": frn,
				"asset_type":         assetType,
				"content_family":     "iam_policy",
			},
		}

		deduped := dedupeClaimEnvelopes([]gcpcloud.Envelope{envB, envC, envD})
		assertNoDuplicates(t, "dedupeClaimEnvelopes(B,C,D)", deduped)
		if len(deduped) != 1 || deduped[0].StableFactKey != "S2" {
			t.Fatalf("dedupeClaimEnvelopes(B,C,D) = %+v, want single rich envC", deduped)
		}

		merger := newLiveEnvelopeMerger(ResourceUse{MaxRecordsPerClaim: 100, MaxPageBytes: 1 << 20})
		for _, env := range []gcpcloud.Envelope{envB, envC, envD} {
			if merger.add("project\x00p1", env) {
				t.Fatalf("unexpected truncation on %s", env.StableFactKey)
			}
		}
		merged := merger.result()
		assertNoDuplicates(t, "liveEnvelopeMerger(B,C,D)", merged)
		if len(merged) != 1 || merged[0].StableFactKey != "S2" {
			t.Fatalf("liveEnvelopeMerger(B,C,D) = %+v, want single rich envC", merged)
		}
	})
}

func TestDedupeEqualRichnessPrefersNewerObservedAt(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 12, 14, 19, 0, 0, 0, time.UTC)
	t2 := t1.Add(30 * time.Second)

	t.Run("gcp_cloud_resource_equal_richness", func(t *testing.T) {
		t.Parallel()
		older := gcpcloud.Envelope{
			FactKind:      gcpcloud.GCPCloudResourceFactKind,
			SchemaVersion: gcpcloud.GCPCloudResourceSchemaVersion,
			StableFactKey: "res:1",
			ObservedAt:    t1,
			Payload: map[string]any{
				"full_resource_name": "//storage.googleapis.com/b1",
				"asset_type":         "storage.googleapis.com/Bucket",
				"content_family":     "resource",
				"location":           "us-central1",
				"display_name":       "old-name",
			},
		}
		newer := gcpcloud.Envelope{
			FactKind:      gcpcloud.GCPCloudResourceFactKind,
			SchemaVersion: gcpcloud.GCPCloudResourceSchemaVersion,
			StableFactKey: "res:1",
			ObservedAt:    t2,
			Payload: map[string]any{
				"full_resource_name": "//storage.googleapis.com/b1",
				"asset_type":         "storage.googleapis.com/Bucket",
				"content_family":     "resource",
				"location":           "us-central1",
				"display_name":       "new-name",
			},
		}

		got := dedupeClaimEnvelopes([]gcpcloud.Envelope{older, newer})
		if len(got) != 1 || got[0].Payload["display_name"] != "new-name" || !got[0].ObservedAt.Equal(t2) {
			t.Fatalf("older then newer: got %+v, want newer", got)
		}
		gotRev := dedupeClaimEnvelopes([]gcpcloud.Envelope{newer, older})
		if len(gotRev) != 1 || gotRev[0].Payload["display_name"] != "new-name" || !gotRev[0].ObservedAt.Equal(t2) {
			t.Fatalf("newer then older: got %+v, want newer", gotRev)
		}
	})

	t.Run("gcp_iam_policy_observation_and_dns_record", func(t *testing.T) {
		t.Parallel()
		for _, kind := range []string{
			gcpcloud.GCPIAMPolicyObservationFactKind,
			gcpcloud.GCPDNSRecordFactKind,
		} {
			older := gcpcloud.Envelope{
				FactKind:      kind,
				StableFactKey: kind + ":k1",
				ObservedAt:    t1,
				Payload: map[string]any{
					"project_id": "proj-1",
					"etag":       "old",
				},
			}
			newer := gcpcloud.Envelope{
				FactKind:      kind,
				StableFactKey: kind + ":k1",
				ObservedAt:    t2,
				Payload: map[string]any{
					"project_id": "proj-1",
					"etag":       "new",
				},
			}
			got := dedupeClaimEnvelopes([]gcpcloud.Envelope{older, newer})
			if len(got) != 1 || got[0].Payload["etag"] != "new" || !got[0].ObservedAt.Equal(t2) {
				t.Fatalf("%s older then newer: got %+v, want newer", kind, got)
			}
			// Populated project_id still beats missing project_id even if missing is newer.
			noProjectNewer := gcpcloud.Envelope{
				FactKind:      kind,
				StableFactKey: kind + ":k1",
				ObservedAt:    t2.Add(time.Minute),
				Payload: map[string]any{
					"etag": "no-project",
				},
			}
			gotProj := dedupeClaimEnvelopes([]gcpcloud.Envelope{older, noProjectNewer})
			if len(gotProj) != 1 || gotProj[0].Payload["etag"] != "old" {
				t.Fatalf("%s populated project_id lost to empty project_id: got %+v", kind, gotProj)
			}
		}
	})
}
