// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpcloud

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/redact"
	"github.com/eshu-hq/eshu-sdk/factschema"
	gcpv1 "github.com/eshu-hq/eshu-sdk/factschema/gcp/v1"
)

// The DNS observation bounds and redaction reasons live in the catalog leaf
// (#6696, slice L).

// DNSRecordObservation is one observed Cloud DNS record. DNS names are sensitive,
// so the collector fingerprints the record name and every target with the
// redaction key; it keeps the bounded record type and TTL as evidence.
type DNSRecordObservation struct {
	// Boundary carries the scope and generation contract fields.
	Boundary Boundary
	// ManagedZoneFullResourceName is the CAI full resource name of the zone.
	ManagedZoneFullResourceName string
	// RecordType is the bounded DNS record type (A, AAAA, CNAME, ...).
	RecordType string
	// RecordName is the raw record name; it is fingerprinted, never stored raw.
	RecordName string
	// Targets are the raw record target values; each is fingerprinted.
	Targets []string
	// TTLSeconds is the record TTL in seconds.
	TTLSeconds int64
	// UpdateTime is the read/update time.
	UpdateTime time.Time
	// SourceRecordID overrides the default record id.
	SourceRecordID string
	// SourceURI is the bounded source URI.
	SourceURI string
}

// NewDNSRecordEnvelope builds the durable gcp_dns_record fact for one Cloud DNS
// record. The record name and every target are always fingerprinted with the
// redaction key. Plaintext record_name and targets are added only for
// structural record types with non-sensitive values; TXT and SPF records and
// sensitive-looking names or targets stay fingerprint-only. The record type
// and TTL stay as bounded evidence. The stable fact key is derived from the
// zone identity, record type, and raw record name (hashed by stableID, never
// exposed).
//
// It fails closed on a missing zone, a missing record type, a missing record
// name, or a zero redaction key.
func NewDNSRecordEnvelope(obs DNSRecordObservation, key redact.Key) (Envelope, error) {
	if err := validateBoundary(obs.Boundary); err != nil {
		return Envelope{}, err
	}
	if key.IsZero() {
		return Envelope{}, fmt.Errorf("gcp dns record observation requires a redaction key")
	}
	zoneName := strings.TrimSpace(obs.ManagedZoneFullResourceName)
	if zoneName == "" {
		return Envelope{}, fmt.Errorf("gcp dns record observation requires managed_zone full_resource_name")
	}
	recordType := strings.ToUpper(strings.TrimSpace(obs.RecordType))
	if recordType == "" {
		return Envelope{}, fmt.Errorf("gcp dns record observation requires record_type")
	}
	recordName := strings.TrimSpace(obs.RecordName)
	if recordName == "" {
		return Envelope{}, fmt.Errorf("gcp dns record observation requires record_name")
	}
	sortedRawTargets, targetsTruncated := sortedDNSTargets(obs.Targets)
	targets := fingerprintSortedDNSTargets(sortedRawTargets, recordType, key)
	plaintextTargets := plaintextDNSTargets(recordType, sortedRawTargets)
	recordNameFingerprint := dnsRecordNameFingerprint(recordName, recordType, key)

	stableKey := stableID(GCPDNSRecordFactKind, map[string]any{
		"managed_zone_full_resource_name": zoneName,
		"record_type":                     recordType,
		"record_name":                     recordName,
		"content_family":                  obs.Boundary.ContentFamily,
	})

	projectID := strings.TrimSpace(ProjectIDFromFullName(zoneName))
	// sortedDNSTargets caps targets at catalog.MaxDNSRecordTargets before
	// this widening conversion, so the count always fits.
	targetCount := int64(len(targets))
	payload, err := factschema.EncodeGCPDNSRecord(gcpv1.DNSRecord{
		ManagedZoneFullResourceName: zoneName,
		RecordType:                  recordType,
		RecordNameFingerprint:       recordNameFingerprint,
		ManagedZoneProjectID:        &projectID,
		TargetFingerprints:          targets,
		TargetCount:                 &targetCount,
		TargetTruncated:             &targetsTruncated,
		TTLSeconds:                  &obs.TTLSeconds,
		RecordName:                  plaintextDNSRecordName(recordType, recordName),
		Targets:                     plaintextTargets,
	})
	if err != nil {
		return Envelope{}, fmt.Errorf("encode gcp_dns_record payload: %w", err)
	}
	addGCPBoundaryPayload(payload, obs.Boundary)
	payload["read_time"] = timeOrNil(obs.Boundary.ReadTime)
	payload["update_time"] = timeOrNil(obs.UpdateTime.UTC())
	payload["redaction_policy_version"] = catalog.RedactionPolicyVersion

	return newEnvelope(
		obs.Boundary,
		GCPDNSRecordFactKind,
		GCPDNSRecordSchemaVersion,
		stableKey,
		sourceRecordID(obs.SourceRecordID, zoneName+"|"+recordType+"|"+recordNameFingerprint),
		obs.SourceURI,
		payload,
	), nil
}

func dnsRecordNameFingerprint(recordName, recordType string, key redact.Key) string {
	return redact.String(recordName, catalog.RedactionReasonDNSRecordName, catalog.RedactionReasonDNSRecordName+":"+recordType, key).Marker
}

func sortedDNSTargets(targets []string) ([]string, bool) {
	seen := make(map[string]struct{}, len(targets))
	for _, t := range targets {
		if trimmed := strings.TrimSpace(t); trimmed != "" {
			seen[trimmed] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return nil, false
	}
	raw := make([]string, 0, len(seen))
	for t := range seen {
		raw = append(raw, t)
	}
	sort.Strings(raw)
	truncated := false
	if len(raw) > catalog.MaxDNSRecordTargets {
		raw = raw[:catalog.MaxDNSRecordTargets]
		truncated = true
	}
	return raw, truncated
}

func fingerprintSortedDNSTargets(sortedRaw []string, recordType string, key redact.Key) []string {
	if len(sortedRaw) == 0 {
		return nil
	}
	out := make([]string, 0, len(sortedRaw))
	for _, t := range sortedRaw {
		out = append(out, redact.String(t, catalog.RedactionReasonDNSTarget, catalog.RedactionReasonDNSTarget+":"+recordType, key).Marker)
	}
	return out
}
