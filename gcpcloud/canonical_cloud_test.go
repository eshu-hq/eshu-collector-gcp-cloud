// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpcloud

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/redact"
	"github.com/eshu-hq/eshu-sdk/factschema"
)

func TestCanonicalCloudResourceEnvelopeRoundTripAndRedaction(t *testing.T) {
	t.Parallel()

	key := testRedactionKey(t)
	boundary := testGenerationBoundary()
	updateAt := time.Date(2026, time.June, 9, 11, 50, 0, 0, time.UTC)

	obs := ResourceObservation{
		Name:        "//compute.googleapis.com/projects/demo-proj/zones/us-central1-a/instances/web-1",
		AssetType:   "compute.googleapis.com/Instance",
		DisplayName: "web-1",
		State:       "RUNNING",
		Location:    "us-central1-a",
		Ancestors:   []string{"projects/123456", "folders/789", "organizations/9988"},
		Labels: map[string]string{
			"env":       "prod",
			"api_token": "RAW_SECRET_TOKEN_VALUE",
		},
		LabelFingerprint:   map[string]string{"owner_hint": "1"},
		CorrelationAnchors: []string{"//compute.googleapis.com/projects/demo-proj/global/networks/default"},
		Attributes:         map[string]any{"machine_type": "e2-standard-2"},
		UpdateTime:         updateAt,
		SourceURI:          "cai://assets.list/demo-proj",
	}

	env, err := NewCanonicalCloudResourceEnvelope(boundary, obs, key)
	if err != nil {
		t.Fatalf("NewCanonicalCloudResourceEnvelope() error = %v", err)
	}
	if env.FactKind != factschema.FactKindCloudResource {
		t.Fatalf("FactKind = %q, want %q", env.FactKind, factschema.FactKindCloudResource)
	}
	if env.SchemaVersion != CloudSchemaVersionV1 {
		t.Fatalf("SchemaVersion = %q, want %q", env.SchemaVersion, CloudSchemaVersionV1)
	}
	raw, err := json.Marshal(env.Payload)
	if err != nil {
		t.Fatalf("json.Marshal(payload) error = %v", err)
	}
	if strings.Contains(string(raw), "RAW_SECRET_TOKEN_VALUE") {
		t.Fatalf("cloud.resource leaked sensitive label value: %s", raw)
	}

	decoded, err := factschema.DecodeCloudResource(factschema.Envelope{
		FactKind:      env.FactKind,
		SchemaVersion: env.SchemaVersion,
		Payload:       env.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeCloudResource() error = %v", err)
	}
	if decoded.Provider != "gcp" || decoded.AccountID != "demo-proj" || decoded.ResourceID != obs.Name || decoded.ResourceType != obs.AssetType {
		t.Fatalf("decoded identity = (%q, %q, %q, %q)", decoded.Provider, decoded.AccountID, decoded.ResourceID, decoded.ResourceType)
	}
	if decoded.Region == nil || *decoded.Region != "us-central1-a" {
		t.Fatalf("Region = %v, want us-central1-a", decoded.Region)
	}
	if decoded.ServiceKind == nil || *decoded.ServiceKind != "compute" {
		t.Fatalf("ServiceKind = %v, want compute", decoded.ServiceKind)
	}
	if decoded.Tags["env"] != "prod" {
		t.Fatalf("Tags[env] = %q, want prod", decoded.Tags["env"])
	}
	if decoded.Tags["api_token"] == "" || decoded.Tags["api_token"] == "RAW_SECRET_TOKEN_VALUE" {
		t.Fatalf("Tags[api_token] = %q, want redacted fingerprint", decoded.Tags["api_token"])
	}

	namedOnly, err := factschema.DecodeCloudResource(factschema.Envelope{
		FactKind:      env.FactKind,
		SchemaVersion: env.SchemaVersion,
		Payload:       env.Payload,
	}, factschema.WithoutAttributesRemainder())
	if err != nil {
		t.Fatalf("DecodeCloudResource(WithoutAttributesRemainder) error = %v", err)
	}
	if namedOnly.Attributes != nil {
		t.Fatalf("WithoutAttributesRemainder Attributes = %v, want nil", namedOnly.Attributes)
	}

	// GCS bucket with placeholder "_" project segment falls back to project number,
	// and without ancestors falls back to boundary ParentScopeID.
	bucketObs := ResourceObservation{
		Name:      "//storage.googleapis.com/projects/_/buckets/demo-bucket",
		AssetType: "storage.googleapis.com/Bucket",
		Ancestors: []string{"projects/424242"},
	}
	bucketEnv, err := NewCanonicalCloudResourceEnvelope(boundary, bucketObs, key)
	if err != nil {
		t.Fatalf("bucket NewCanonicalCloudResourceEnvelope() error = %v", err)
	}
	bucketDecoded, err := factschema.DecodeCloudResource(factschema.Envelope{
		FactKind:      bucketEnv.FactKind,
		SchemaVersion: bucketEnv.SchemaVersion,
		Payload:       bucketEnv.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeCloudResource(bucket) error = %v", err)
	}
	if bucketDecoded.AccountID != "424242" {
		t.Fatalf("bucket AccountID = %q, want 424242", bucketDecoded.AccountID)
	}

	noAncestorBucket := ResourceObservation{
		Name:      "//storage.googleapis.com/projects/_/buckets/demo-bucket",
		AssetType: "storage.googleapis.com/Bucket",
	}
	fallbackEnv, err := NewCanonicalCloudResourceEnvelope(boundary, noAncestorBucket, key)
	if err != nil {
		t.Fatalf("fallback NewCanonicalCloudResourceEnvelope() error = %v", err)
	}
	fallbackDecoded, err := factschema.DecodeCloudResource(factschema.Envelope{
		FactKind:      fallbackEnv.FactKind,
		SchemaVersion: fallbackEnv.SchemaVersion,
		Payload:       fallbackEnv.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeCloudResource(fallback) error = %v", err)
	}
	if fallbackDecoded.AccountID != boundary.ParentScopeID {
		t.Fatalf("fallback AccountID = %q, want %q", fallbackDecoded.AccountID, boundary.ParentScopeID)
	}

	// Deterministic stable key on repeat construction, distinct from legacy key.
	repeat, err := NewCanonicalCloudResourceEnvelope(boundary, obs, key)
	if err != nil {
		t.Fatalf("repeat NewCanonicalCloudResourceEnvelope() error = %v", err)
	}
	if repeat.StableFactKey != env.StableFactKey {
		t.Fatalf("stable keys differed: %q vs %q", env.StableFactKey, repeat.StableFactKey)
	}
	legacy, err := NewCloudResourceEnvelope(boundary, obs, key)
	if err != nil {
		t.Fatalf("NewCloudResourceEnvelope() error = %v", err)
	}
	if legacy.StableFactKey == env.StableFactKey {
		t.Fatalf("canonical and legacy stable keys collided: %q", env.StableFactKey)
	}
}

func TestCanonicalCloudRelationshipEnvelopeRoundTrip(t *testing.T) {
	t.Parallel()

	boundary := testGenerationBoundary()
	obs := RelationshipObservation{
		Boundary:               boundary,
		SourceFullResourceName: "//compute.googleapis.com/projects/demo-proj/zones/us-central1-a/instances/web-1",
		SourceAssetType:        "compute.googleapis.com/Instance",
		RelationshipType:       "USES",
		TargetFullResourceName: "//storage.googleapis.com/projects/_/buckets/demo-bucket",
		TargetAssetType:        "storage.googleapis.com/Bucket",
		SupportState:           RelationshipSupportSupported,
		SourceURI:              "cai://assets.list/demo-proj",
	}
	env, err := NewCanonicalCloudRelationshipEnvelope(obs)
	if err != nil {
		t.Fatalf("NewCanonicalCloudRelationshipEnvelope() error = %v", err)
	}
	decoded, err := factschema.DecodeCloudRelationship(factschema.Envelope{
		FactKind:      env.FactKind,
		SchemaVersion: env.SchemaVersion,
		Payload:       env.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeCloudRelationship() error = %v", err)
	}
	if decoded.Provider != "gcp" || decoded.RelationshipType != "USES" ||
		decoded.SourceResourceID != obs.SourceFullResourceName ||
		decoded.TargetResourceID != obs.TargetFullResourceName {
		t.Fatalf("decoded relationship = %#v", decoded)
	}
	if decoded.AccountID == nil || *decoded.AccountID != "demo-proj" {
		t.Fatalf("AccountID = %v, want demo-proj", decoded.AccountID)
	}
	if decoded.SupportState == nil || *decoded.SupportState != RelationshipSupportSupported {
		t.Fatalf("SupportState = %v, want supported", decoded.SupportState)
	}
	if _, err := factschema.DecodeCloudRelationship(factschema.Envelope{
		FactKind:      env.FactKind,
		SchemaVersion: env.SchemaVersion,
		Payload:       env.Payload,
	}, factschema.WithoutAttributesRemainder()); err != nil {
		t.Fatalf("DecodeCloudRelationship(WithoutAttributesRemainder) error = %v", err)
	}
}

func TestCanonicalCloudDNSRecordEnvelopeRoundTripAndRedaction(t *testing.T) {
	t.Parallel()

	key := testRedactionKey(t)
	boundary := testGenerationBoundary()

	aRecord, err := NewCanonicalCloudDNSRecordEnvelope(DNSRecordObservation{
		Boundary:                    boundary,
		ManagedZoneFullResourceName: "//dns.googleapis.com/projects/demo-proj/managedZones/prod-zone",
		RecordType:                  "a",
		RecordName:                  "API.Example.Test.",
		Targets:                     []string{"203.0.113.10"},
		TTLSeconds:                  300,
		UpdateTime:                  time.Date(2026, time.June, 9, 11, 50, 0, 0, time.UTC),
		SourceURI:                   "cai://assets.list/demo-proj",
	}, key)
	if err != nil {
		t.Fatalf("NewCanonicalCloudDNSRecordEnvelope(A) error = %v", err)
	}
	decodedA, err := factschema.DecodeCloudDNSRecord(factschema.Envelope{
		FactKind:      aRecord.FactKind,
		SchemaVersion: aRecord.SchemaVersion,
		Payload:       aRecord.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeCloudDNSRecord(A) error = %v", err)
	}
	if decodedA.Provider != "gcp" || decodedA.RecordType != "A" || decodedA.ZoneName == nil || *decodedA.ZoneName != "prod-zone" {
		t.Fatalf("decoded A record = %#v", decodedA)
	}
	if decodedA.NormalizedRecordName == nil || *decodedA.NormalizedRecordName != "api.example.test" {
		t.Fatalf("NormalizedRecordName = %v, want api.example.test", decodedA.NormalizedRecordName)
	}
	if decodedA.TargetRedacted == nil || *decodedA.TargetRedacted {
		t.Fatalf("TargetRedacted = %v, want false", decodedA.TargetRedacted)
	}

	// TXT records must suppress plaintext record_name, normalized_record_name,
	// and targets, emitting fingerprints only.
	txtRecord, err := NewCanonicalCloudDNSRecordEnvelope(DNSRecordObservation{
		Boundary:                    boundary,
		ManagedZoneFullResourceName: "//dns.googleapis.com/projects/demo-proj/managedZones/prod-zone",
		RecordType:                  "TXT",
		RecordName:                  "_verify.example.test.",
		Targets:                     []string{"google-site-verification=SECRET_TOKEN_123"},
		TTLSeconds:                  60,
	}, key)
	if err != nil {
		t.Fatalf("NewCanonicalCloudDNSRecordEnvelope(TXT) error = %v", err)
	}
	rawTXT, err := json.Marshal(txtRecord.Payload)
	if err != nil {
		t.Fatalf("json.Marshal(TXT) error = %v", err)
	}
	for _, forbidden := range []string{"_verify.example.test", "SECRET_TOKEN_123"} {
		if strings.Contains(string(rawTXT), forbidden) {
			t.Fatalf("TXT cloud.dns_record leaked %q: %s", forbidden, rawTXT)
		}
	}
	decodedTXT, err := factschema.DecodeCloudDNSRecord(factschema.Envelope{
		FactKind:      txtRecord.FactKind,
		SchemaVersion: txtRecord.SchemaVersion,
		Payload:       txtRecord.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeCloudDNSRecord(TXT) error = %v", err)
	}
	if decodedTXT.RecordName != nil || decodedTXT.NormalizedRecordName != nil || len(decodedTXT.Targets) != 0 {
		t.Fatalf("TXT record retained plaintext: %#v", decodedTXT)
	}
	if decodedTXT.RecordNameFingerprint == nil || *decodedTXT.RecordNameFingerprint == "" {
		t.Fatalf("TXT record missing RecordNameFingerprint")
	}
	if decodedTXT.TargetRedacted == nil || !*decodedTXT.TargetRedacted {
		t.Fatalf("TXT TargetRedacted = %v, want true", decodedTXT.TargetRedacted)
	}
}

func TestCanonicalCloudTagObservationEnvelopeRedactionOnly(t *testing.T) {
	t.Parallel()

	key := testRedactionKey(t)
	boundary := testGenerationBoundary()
	env, err := NewCanonicalCloudTagObservationEnvelope(TagObservation{
		Boundary:         boundary,
		FullResourceName: "//compute.googleapis.com/projects/demo-proj/zones/us-central1-a/instances/web-1",
		AssetType:        "compute.googleapis.com/Instance",
		Tags:             map[string]string{"env": "RAW_ENV_VALUE", "cost": "RAW_COST_42"},
		SourceKind:       catalog.TagSourceKindEffective,
		InheritanceState: map[string]string{"env": "direct", "cost": "inherited"},
		SourceURI:        "resourcemanager://effectiveTags.list",
	}, key)
	if err != nil {
		t.Fatalf("NewCanonicalCloudTagObservationEnvelope() error = %v", err)
	}
	raw, err := json.Marshal(env.Payload)
	if err != nil {
		t.Fatalf("json.Marshal(tag) error = %v", err)
	}
	for _, forbidden := range []string{"RAW_ENV_VALUE", "RAW_COST_42"} {
		if strings.Contains(string(raw), forbidden) {
			t.Fatalf("cloud.tag_observation leaked raw tag value %q: %s", forbidden, raw)
		}
	}
	decoded, err := factschema.DecodeCloudTagObservation(factschema.Envelope{
		FactKind:      env.FactKind,
		SchemaVersion: env.SchemaVersion,
		Payload:       env.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeCloudTagObservation() error = %v", err)
	}
	if decoded.Provider != "gcp" || len(decoded.TagValueFingerprints) != 2 {
		t.Fatalf("decoded tag observation = %#v", decoded)
	}
	if decoded.TagCount == nil || *decoded.TagCount != 2 {
		t.Fatalf("TagCount = %v, want 2", decoded.TagCount)
	}
	if decoded.TagInheritanceState["env"] != "direct" || decoded.TagInheritanceState["cost"] != "inherited" {
		t.Fatalf("TagInheritanceState = %v", decoded.TagInheritanceState)
	}
}

func TestCanonicalCloudWarningEnvelopeRoundTrip(t *testing.T) {
	t.Parallel()

	boundary := testGenerationBoundary()
	env, err := NewCanonicalCloudWarningEnvelope(WarningObservation{
		Boundary:       boundary,
		WarningKind:    catalog.WarningKindPartialPermission,
		Outcome:        catalog.OutcomePartial,
		Reason:         "missing roles/resourcemanager.tagViewer",
		Retryable:      false,
		HiddenCount:    3,
		SourceURI:      catalog.EffectiveTagsSourceURI,
		SourceRecordID: "tags:effective:partial_permission:partial",
	})
	if err != nil {
		t.Fatalf("NewCanonicalCloudWarningEnvelope() error = %v", err)
	}
	decoded, err := factschema.DecodeCloudWarning(factschema.Envelope{
		FactKind:      env.FactKind,
		SchemaVersion: env.SchemaVersion,
		Payload:       env.Payload,
	})
	if err != nil {
		t.Fatalf("DecodeCloudWarning() error = %v", err)
	}
	if decoded.Provider != "gcp" || decoded.WarningKind != catalog.WarningKindPartialPermission || decoded.Outcome != catalog.OutcomePartial {
		t.Fatalf("decoded warning = %#v", decoded)
	}
	if decoded.HiddenCount == nil || *decoded.HiddenCount != 3 {
		t.Fatalf("HiddenCount = %v, want 3", decoded.HiddenCount)
	}
	if decoded.Endpoint == nil || *decoded.Endpoint != catalog.EffectiveTagsSourceURI {
		t.Fatalf("Endpoint = %v, want %q", decoded.Endpoint, catalog.EffectiveTagsSourceURI)
	}
}

func TestCanonicalCloudBuildersFailClosed(t *testing.T) {
	t.Parallel()

	key := testRedactionKey(t)
	boundary := testGenerationBoundary()
	badBoundary := Boundary{}

	if _, err := NewCanonicalCloudResourceEnvelope(badBoundary, ResourceObservation{Name: "n", AssetType: "t"}, key); err == nil {
		t.Fatal("expected error on invalid boundary for resource")
	}
	if _, err := NewCanonicalCloudResourceEnvelope(boundary, ResourceObservation{AssetType: "t"}, key); err == nil {
		t.Fatal("expected error on missing resource name")
	}
	if _, err := NewCanonicalCloudResourceEnvelope(boundary, ResourceObservation{Name: "n"}, key); err == nil {
		t.Fatal("expected error on missing asset type")
	}
	if _, err := NewCanonicalCloudRelationshipEnvelope(RelationshipObservation{Boundary: badBoundary}); err == nil {
		t.Fatal("expected error on invalid boundary for relationship")
	}
	if _, err := NewCanonicalCloudRelationshipEnvelope(RelationshipObservation{Boundary: boundary, TargetFullResourceName: "t", RelationshipType: "USES"}); err == nil {
		t.Fatal("expected error on missing source resource")
	}
	if _, err := NewCanonicalCloudRelationshipEnvelope(RelationshipObservation{Boundary: boundary, SourceFullResourceName: "s", RelationshipType: "USES"}); err == nil {
		t.Fatal("expected error on missing target resource")
	}
	if _, err := NewCanonicalCloudRelationshipEnvelope(RelationshipObservation{Boundary: boundary, SourceFullResourceName: "s", TargetFullResourceName: "t"}); err == nil {
		t.Fatal("expected error on missing relationship type")
	}
	if _, err := NewCanonicalCloudRelationshipEnvelope(RelationshipObservation{Boundary: boundary, SourceFullResourceName: "s", TargetFullResourceName: "t", RelationshipType: "USES", SupportState: "bogus"}); err == nil {
		t.Fatal("expected error on unknown support state")
	}
	if _, err := NewCanonicalCloudDNSRecordEnvelope(DNSRecordObservation{Boundary: badBoundary}, key); err == nil {
		t.Fatal("expected error on invalid boundary for dns")
	}
	if _, err := NewCanonicalCloudDNSRecordEnvelope(DNSRecordObservation{Boundary: boundary, ManagedZoneFullResourceName: "z", RecordType: "A", RecordName: "a.test."}, redact.Key{}); err == nil {
		t.Fatal("expected error on zero key for dns")
	}
	if _, err := NewCanonicalCloudDNSRecordEnvelope(DNSRecordObservation{Boundary: boundary, RecordType: "A", RecordName: "a.test."}, key); err == nil {
		t.Fatal("expected error on missing zone")
	}
	if _, err := NewCanonicalCloudDNSRecordEnvelope(DNSRecordObservation{Boundary: boundary, ManagedZoneFullResourceName: "z", RecordName: "a.test."}, key); err == nil {
		t.Fatal("expected error on missing record type")
	}
	if _, err := NewCanonicalCloudDNSRecordEnvelope(DNSRecordObservation{Boundary: boundary, ManagedZoneFullResourceName: "z", RecordType: "A"}, key); err == nil {
		t.Fatal("expected error on missing record name")
	}
	if _, err := NewCanonicalCloudTagObservationEnvelope(TagObservation{Boundary: badBoundary}, key); err == nil {
		t.Fatal("expected error on invalid boundary for tag")
	}
	if _, err := NewCanonicalCloudTagObservationEnvelope(TagObservation{Boundary: boundary, FullResourceName: "r", AssetType: "t", Tags: map[string]string{"k": "v"}}, redact.Key{}); err == nil {
		t.Fatal("expected error on zero key for tag")
	}
	if _, err := NewCanonicalCloudTagObservationEnvelope(TagObservation{Boundary: boundary, AssetType: "t", Tags: map[string]string{"k": "v"}}, key); err == nil {
		t.Fatal("expected error on missing resource name for tag")
	}
	if _, err := NewCanonicalCloudTagObservationEnvelope(TagObservation{Boundary: boundary, FullResourceName: "r", Tags: map[string]string{"k": "v"}}, key); err == nil {
		t.Fatal("expected error on missing asset type for tag")
	}
	if _, err := NewCanonicalCloudTagObservationEnvelope(TagObservation{Boundary: boundary, FullResourceName: "r", AssetType: "t"}, key); err == nil {
		t.Fatal("expected error on empty tags")
	}
	if _, err := NewCanonicalCloudWarningEnvelope(WarningObservation{Boundary: badBoundary}); err == nil {
		t.Fatal("expected error on invalid boundary for warning")
	}
	if _, err := NewCanonicalCloudWarningEnvelope(WarningObservation{Boundary: boundary, WarningKind: "bogus", Outcome: catalog.OutcomePartial}); err == nil {
		t.Fatal("expected error on invalid warning kind")
	}
	if _, err := NewCanonicalCloudWarningEnvelope(WarningObservation{Boundary: boundary, WarningKind: catalog.WarningKindQuota, Outcome: "bogus"}); err == nil {
		t.Fatal("expected error on invalid outcome")
	}
	if got := canonicalRelationshipAccountID("_", "proj-target", boundary); got != "proj-target" {
		t.Fatalf("canonicalRelationshipAccountID target fallback = %q, want proj-target", got)
	}
	if got := canonicalRelationshipAccountID("_", "_", boundary); got != boundary.ParentScopeID {
		t.Fatalf("canonicalRelationshipAccountID parent fallback = %q, want %q", got, boundary.ParentScopeID)
	}
	if got := canonicalServiceKind("badtype", "mixed"); got != "mixed" {
		t.Fatalf("canonicalServiceKind fallback = %q, want mixed", got)
	}
	if got := managedZoneNameFromFullName("//dns.googleapis.com/projects/p/nozone"); got != "" {
		t.Fatalf("managedZoneNameFromFullName missing = %q, want empty", got)
	}
}
