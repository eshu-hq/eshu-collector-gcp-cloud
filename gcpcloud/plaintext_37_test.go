// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpcloud

import (
	"encoding/json"
	"strings"
	"testing"

	collector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/factschema"
)

func mustJSON(payload map[string]any) string {
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func TestPlaintextDNSAndTXTRedactionCanary(t *testing.T) {
	t.Parallel()
	key := testRedactionKey(t)
	boundary := testGenerationBoundary()
	aRecord, err := NewDNSRecordEnvelope(DNSRecordObservation{
		Boundary: boundary, ManagedZoneFullResourceName: "//dns.googleapis.com/projects/p/managedZones/z",
		RecordType: "A", RecordName: "api.example.internal.", Targets: []string{"203.0.113.10"}, TTLSeconds: 60,
	}, key)
	if err != nil {
		t.Fatalf("A record: %v", err)
	}
	if aRecord.Payload["record_name"] != "api.example.internal." {
		t.Fatalf("record_name = %#v", aRecord.Payload["record_name"])
	}
	if got, ok := aRecord.Payload["targets"].([]string); !ok || len(got) != 1 || got[0] != "203.0.113.10" {
		t.Fatalf("targets = %#v", aRecord.Payload["targets"])
	}
	if aRecord.Payload["record_name_fingerprint"] == nil || aRecord.Payload["target_fingerprints"] == nil {
		t.Fatal("fingerprints missing for backwards compatibility")
	}
	if _, err := factschema.DecodeGCPDNSRecord(factschema.Envelope{SchemaVersion: "1.0.0", Payload: aRecord.Payload}); err != nil {
		t.Fatalf("DecodeGCPDNSRecord: %v", err)
	}
	if err := collector.ValidateShareSafeKeys(aRecord.Payload); err != nil {
		t.Fatalf("ValidateShareSafeKeys(A): %v", err)
	}
	txtSecret := "verification-token=SECRET_CANARY_VALUE_37"
	txt, err := NewDNSRecordEnvelope(DNSRecordObservation{
		Boundary: boundary, ManagedZoneFullResourceName: "//dns.googleapis.com/projects/p/managedZones/z",
		RecordType: "TXT", RecordName: "_verify.example.internal.", Targets: []string{txtSecret}, TTLSeconds: 60,
	}, key)
	if err != nil {
		t.Fatalf("TXT record: %v", err)
	}
	if strings.Contains(mustJSON(txt.Payload), "SECRET_CANARY_VALUE_37") {
		t.Fatalf("TXT secret leaked: %s", mustJSON(txt.Payload))
	}
	if _, ok := txt.Payload["targets"]; ok {
		t.Fatalf("TXT targets must be fingerprint-only, got %#v", txt.Payload["targets"])
	}
	if err := collector.ValidateShareSafeKeys(txt.Payload); err != nil {
		t.Fatalf("ValidateShareSafeKeys(TXT): %v", err)
	}
	for _, tc := range []struct{ typ, name, target string }{
		{"AAAA", "v6.example.internal.", "2001:db8::1"},
		{"CNAME", "www.example.internal.", "lb.example.internal."},
		{"MX", "example.internal.", "10 mail.example.internal."},
		{"NS", "example.internal.", "ns1.example.internal."},
		{"SRV", "_sip.example.internal.", "10 5 5060 sip.example.internal."},
		{"PTR", "10.113.0.203.in-addr.arpa.", "api.example.internal."},
		{"CAA", "example.internal.", "0 issue letsencrypt.org"},
	} {
		env, err := NewDNSRecordEnvelope(DNSRecordObservation{
			Boundary: boundary, ManagedZoneFullResourceName: "//dns.googleapis.com/projects/p/managedZones/z",
			RecordType: tc.typ, RecordName: tc.name, Targets: []string{tc.target},
		}, key)
		if err != nil {
			t.Fatalf("%s: %v", tc.typ, err)
		}
		if env.Payload["record_name"] != tc.name {
			t.Fatalf("%s record_name = %#v", tc.typ, env.Payload["record_name"])
		}
	}
}

func TestIAMMemberPrincipalsCanaryRejectsUserAndGroup(t *testing.T) {
	t.Parallel()
	key := testRedactionKey(t)
	env, err := NewIAMPolicyObservationEnvelope(IAMPolicyObservation{
		Boundary: testGenerationBoundary(), FullResourceName: "//storage.googleapis.com/projects/_/buckets/b", AssetType: "storage.googleapis.com/Bucket", Role: "roles/storage.admin",
		Members: []string{
			"user:alice@example.com", "group:eng@example.com",
			"serviceAccount:svc@p.iam.gserviceaccount.com", "principalSet://iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/ci/*",
			"principal://iam.googleapis.com/projects/1/locations/global/workloadIdentityPools/ci/subject/system:serviceaccount:ns:sa",
			"allUsers", "allAuthenticatedUsers", "domain:example.com",
		},
	}, key)
	if err != nil {
		t.Fatalf("IAM: %v", err)
	}
	raw := mustJSON(env.Payload)
	for _, forbidden := range []string{"alice@example.com", "eng@example.com", "user:alice", "group:eng"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("personal principal %q leaked: %s", forbidden, raw)
		}
	}
	principals, ok := env.Payload["member_principals"].([]string)
	if !ok {
		t.Fatalf("member_principals type = %T", env.Payload["member_principals"])
	}
	joined := strings.Join(principals, ",")
	for _, want := range []string{"serviceAccount:svc@", "principalSet://", "principal://iam.googleapis.com/", "allUsers", "domain:example.com"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("member_principals missing %q in %q", want, joined)
		}
	}
	if err := collector.ValidateShareSafeKeys(env.Payload); err != nil {
		t.Fatalf("ValidateShareSafeKeys: %v", err)
	}
	if _, err := factschema.DecodeGCPIAMPolicyObservation(factschema.Envelope{SchemaVersion: "1.0.0", Payload: env.Payload}); err != nil {
		t.Fatalf("DecodeGCPIAMPolicyObservation: %v", err)
	}
}

func TestSensitiveLabelValueFingerprintedAndAligned(t *testing.T) {
	t.Parallel()
	key := testRedactionKey(t)
	labels := FingerprintLabelValues(map[string]string{"env": "prod", "api_token": "CANARY_TOKEN_37", " team ": "core"}, nil, key)
	if labels["env"] != "prod" || labels["team"] != "core" {
		t.Fatalf("labels = %#v", labels)
	}
	if strings.Contains(labels["api_token"], "CANARY") {
		t.Fatalf("sensitive label leaked: %#v", labels)
	}
}

func TestPlaintextPrincipalAndImageBranches(t *testing.T) {
	t.Parallel()
	for _, okMember := range []string{"deleted:serviceAccount:a@p.iam.gserviceaccount.com", "projectOwner:p", "projectEditor:p", "projectViewer:p"} {
		if !IsNonPIIMemberPrincipal(okMember) {
			t.Fatalf("IsNonPIIMemberPrincipal(%q) = false", okMember)
		}
	}
	for _, bad := range []string{
		"", "user:x@y.com", "group:x@y.com", "principal://example.com/x", "serviceAccount:", "domain:", "unknown:thing", "serviceAccount:token-value",
		// Workforce pools and group principal sets name people.
		"principal://iam.googleapis.com/locations/global/workforcePools/acme/subject/alice@example.com",
		"principalSet://iam.googleapis.com/locations/global/workforcePools/acme/group/eng@example.com",
		"deleted:principal://iam.googleapis.com/locations/global/workforcePools/acme/subject/alice@example.com",
		"principalSet://goog/group/eng@example.com",
		"principalSet://goog/group/",
		// Empty suffixes never qualify.
		"principalSet://", "principal://", "projectOwner:", "projectEditor:", "projectViewer:",
		"deleted:serviceAccount:", "serviceAccount:  ",
		// Workload identity requires a numeric project and a pool name.
		"principalSet://iam.googleapis.com/projects/my-project/locations/global/workloadIdentityPools/ci/*",
		"principal://iam.googleapis.com/projects/123/locations/global/workloadIdentityPools/",
		"principal://iam.googleapis.com/projects/123/locations/global/otherPools/ci/subject/x",
		// Case variants of personal members stay rejected.
		"User:alice@example.com", "GROUP:eng@example.com", "DELETED:user:alice@example.com",
		"PrincipalSet://iam.googleapis.com/locations/global/WorkforcePools/acme/subject/alice@example.com",
	} {
		if IsNonPIIMemberPrincipal(bad) {
			t.Fatalf("IsNonPIIMemberPrincipal(%q) = true", bad)
		}
	}
	for _, okMember := range []string{
		"deleted:principalSet://iam.googleapis.com/projects/123/locations/global/workloadIdentityPools/ci/attribute.repository/acme/api",
		"ALLUSERS", "ServiceAccount:svc@p.iam.gserviceaccount.com",
	} {
		if !IsNonPIIMemberPrincipal(okMember) {
			t.Fatalf("IsNonPIIMemberPrincipal(%q) = false", okMember)
		}
	}
	if got := NonPIIMemberPrincipals([]string{"user:a@b.com", ""}); got != nil {
		t.Fatalf("NonPII = %v want nil", got)
	}
	for _, badImage := range []string{
		"", "has space", "https://gcr.io/p/img", "user:pass@gcr.io/p/img", "token-secret-image", strings.Repeat("a", 600),
		// Userinfo before a digest or tag, and bare emails, fail closed.
		"deploy:hunter2@gcr.io/p/app@sha256:" + strings.Repeat("a", 64),
		"ghp_PAT@gcr.io/p/app:v1",
		"alice@example.com",
		"gcr.io/p/app@sha256:not-hex!",
		"gcr.io/p/app@sha512:",
	} {
		if looksLikeImageReference(badImage) {
			t.Fatalf("looksLikeImageReference(%q) = true", badImage)
		}
	}
	if !looksLikeImageReference("gcr.io/p/img@sha256:abc") {
		t.Fatal("digest image rejected")
	}
	if !looksLikeImageReference("gcr.io/p/img@sha512:" + strings.Repeat("b", 128)) {
		t.Fatal("sha512 digest image rejected")
	}
	if plaintextDNSTargets("A", []string{"token-value.example."}) != nil {
		t.Fatal("sensitive A target must suppress plaintext")
	}
	if plaintextDNSTargets("A", nil) != nil {
		t.Fatal("empty targets must be nil")
	}
	env, err := NewDNSRecordEnvelope(DNSRecordObservation{
		Boundary: testGenerationBoundary(), ManagedZoneFullResourceName: "//dns.googleapis.com/projects/p/managedZones/z",
		RecordType: "A", RecordName: "a.example.", Targets: []string{"secret-token-target"},
	}, testRedactionKey(t))
	if err != nil {
		t.Fatalf("sensitive A: %v", err)
	}
	if _, ok := env.Payload["targets"]; ok {
		t.Fatalf("sensitive target leaked as plaintext: %#v", env.Payload["targets"])
	}
}

func TestDNSRecordNameSuppressedForTXTSPFAndSensitiveNames(t *testing.T) {
	t.Parallel()
	key := testRedactionKey(t)
	for _, tc := range []struct{ typ, name, target string }{
		{"TXT", "_verification-token-SECRET_CANARY.example.com.", "v=spf1 -all"},
		{"SPF", "example.com.", "v=spf1 include:_spf.example.com -all"},
		{"A", "api-token-SECRET_CANARY.example.com.", "203.0.113.10"},
	} {
		env, err := NewDNSRecordEnvelope(DNSRecordObservation{
			Boundary: testGenerationBoundary(), ManagedZoneFullResourceName: "//dns.googleapis.com/projects/p/managedZones/z",
			RecordType: tc.typ, RecordName: tc.name, Targets: []string{tc.target}, TTLSeconds: 60,
		}, key)
		if err != nil {
			t.Fatalf("%s: %v", tc.typ, err)
		}
		if _, ok := env.Payload["record_name"]; ok {
			t.Fatalf("%s record_name must be suppressed, got %#v", tc.typ, env.Payload["record_name"])
		}
		if env.Payload["record_name_fingerprint"] == nil || env.Payload["record_name_fingerprint"] == "" {
			t.Fatalf("%s record_name_fingerprint must stay populated", tc.typ)
		}
		if tc.typ == "TXT" || tc.typ == "SPF" {
			if _, ok := env.Payload["targets"]; ok {
				t.Fatalf("%s targets must be suppressed, got %#v", tc.typ, env.Payload["targets"])
			}
		}
		if strings.Contains(mustJSON(env.Payload), "SECRET_CANARY") {
			t.Fatalf("%s payload leaked canary: %s", tc.typ, mustJSON(env.Payload))
		}
	}
}

func TestIAMCanaryRejectsWorkforceAndGroupPrincipalSets(t *testing.T) {
	t.Parallel()
	env, err := NewIAMPolicyObservationEnvelope(IAMPolicyObservation{
		Boundary: testGenerationBoundary(), FullResourceName: "//storage.googleapis.com/projects/_/buckets/b", AssetType: "storage.googleapis.com/Bucket", Role: "roles/storage.admin",
		Members: []string{
			"principal://iam.googleapis.com/locations/global/workforcePools/acme/subject/alice@example.com",
			"principalSet://iam.googleapis.com/locations/global/workforcePools/acme/group/eng",
			"deleted:principal://iam.googleapis.com/locations/global/workforcePools/acme/subject/bob@example.com",
			"principalSet://goog/group/eng@example.com",
			"principalSet://",
			"projectOwner:",
		},
	}, testRedactionKey(t))
	if err != nil {
		t.Fatalf("IAM: %v", err)
	}
	raw := mustJSON(env.Payload)
	for _, forbidden := range []string{"alice@example.com", "bob@example.com", "workforcePools", "goog/group"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("personal principal material %q leaked: %s", forbidden, raw)
		}
	}
	if principals, ok := env.Payload["member_principals"].([]string); ok && len(principals) != 0 {
		t.Fatalf("member_principals = %v, want empty", principals)
	}
}
