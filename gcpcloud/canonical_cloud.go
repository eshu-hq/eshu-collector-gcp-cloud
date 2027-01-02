// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpcloud

import (
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/redact"
	"github.com/eshu-hq/eshu-sdk/factschema"
	cloudv1 "github.com/eshu-hq/eshu-sdk/factschema/cloud/v1"
)

// NewCanonicalCloudResourceEnvelope builds the canonical provider-neutral
// cloud.resource fact alongside gcp_cloud_resource for one CAI resource
// observation. It sets provider="gcp", derives a non-blank account_id from the
// resource project/ancestry/parent boundary, preserves redaction-safe labels
// and typed-depth attributes, and uses a deterministic canonical stable key.
func NewCanonicalCloudResourceEnvelope(boundary Boundary, obs ResourceObservation, key redact.Key) (Envelope, error) {
	if err := validateBoundary(boundary); err != nil {
		return Envelope{}, err
	}
	fullName := strings.TrimSpace(obs.Name)
	if fullName == "" {
		return Envelope{}, fmt.Errorf("gcp resource observation requires full_resource_name")
	}
	assetType := strings.TrimSpace(obs.AssetType)
	if assetType == "" {
		return Envelope{}, fmt.Errorf("gcp resource observation requires asset_type")
	}

	ancestry := NormalizeAncestry(obs.Ancestors)
	projectID := strings.TrimSpace(ProjectIDFromFullName(fullName))
	accountID := canonicalAccountID(projectID, ancestry.ProjectNumber, boundary.ParentScopeID)
	updateTime := obs.UpdateTime.UTC()

	stableKey := stableID(CloudResourceFactKind, map[string]any{
		"provider":       catalog.CollectorKind,
		"resource_type":  assetType,
		"content_family": boundary.ContentFamily,
		"resource_id":    fullName,
		"update_time":    stableTimeKey(updateTime),
	})

	labels := FingerprintLabelValues(obs.Labels, fingerprintKeys(obs.LabelFingerprint), key)
	attributes := map[string]any{
		"parent_scope_kind":        string(boundary.ParentScopeKind),
		"parent_scope_id":          boundary.ParentScopeID,
		"asset_type_family":        boundary.AssetTypeFamily,
		"content_family":           boundary.ContentFamily,
		"location_bucket":          boundary.LocationBucket,
		"project_id":               projectID,
		"project_number":           ancestry.ProjectNumber,
		"folder_numbers":           ancestry.FolderNumbers,
		"organization_number":      ancestry.OrganizationNumber,
		"ancestors":                ancestry.Chain,
		"read_time":                timeOrNil(boundary.ReadTime),
		"update_time":              timeOrNil(updateTime),
		"update_time_present":      !updateTime.IsZero(),
		"redaction_policy_version": catalog.RedactionPolicyVersion,
		"extension":                extensionObject(obs),
	}
	if extracted := cloneAnyMap(obs.Attributes); len(extracted) > 0 {
		attributes["attributes"] = extracted
	}

	payload, err := factschema.EncodeCloudResource(cloudv1.Resource{
		Provider:             catalog.CollectorKind,
		AccountID:            accountID,
		ResourceID:           fullName,
		ResourceType:         assetType,
		Region:               optionalStringPtr(obs.Location),
		NormalizedResourceID: stringPtr(fullName),
		Name:                 optionalStringPtr(obs.DisplayName),
		State:                optionalStringPtr(obs.State),
		ServiceKind:          optionalStringPtr(canonicalServiceKind(assetType, boundary.AssetTypeFamily)),
		Tags:                 labels,
		CorrelationAnchors:   cloneStrings(obs.CorrelationAnchors),
		CollectorInstanceID:  optionalStringPtr(boundary.CollectorInstanceID),
		ProviderTime:         optionalTimeRFC3339Ptr(updateTime),
		Attributes:           attributes,
	})
	if err != nil {
		return Envelope{}, fmt.Errorf("encode cloud.resource payload: %w", err)
	}

	return newEnvelope(
		boundary,
		CloudResourceFactKind,
		CloudSchemaVersionV1,
		stableKey,
		sourceRecordID(obs.SourceRecordID, fullName),
		obs.SourceURI,
		payload,
	), nil
}

// NewCanonicalCloudRelationshipEnvelope builds the canonical provider-neutral
// cloud.relationship fact alongside gcp_cloud_relationship for one observed
// provider relationship.
func NewCanonicalCloudRelationshipEnvelope(obs RelationshipObservation) (Envelope, error) {
	if err := validateBoundary(obs.Boundary); err != nil {
		return Envelope{}, err
	}
	sourceName := strings.TrimSpace(obs.SourceFullResourceName)
	if sourceName == "" {
		return Envelope{}, fmt.Errorf("gcp relationship observation requires source full_resource_name")
	}
	targetName := strings.TrimSpace(obs.TargetFullResourceName)
	if targetName == "" {
		return Envelope{}, fmt.Errorf("gcp relationship observation requires target full_resource_name")
	}
	relationshipType := strings.TrimSpace(obs.RelationshipType)
	if relationshipType == "" {
		return Envelope{}, fmt.Errorf("gcp relationship observation requires relationship_type")
	}
	supportState, err := normalizeRelationshipSupportState(obs.SupportState)
	if err != nil {
		return Envelope{}, err
	}

	stableKey := stableID(CloudRelationshipFactKind, map[string]any{
		"provider":           catalog.CollectorKind,
		"source_resource_id": sourceName,
		"target_resource_id": targetName,
		"relationship_type":  relationshipType,
		"content_family":     obs.Boundary.ContentFamily,
	})

	sourceAssetType := strings.TrimSpace(obs.SourceAssetType)
	targetAssetType := strings.TrimSpace(obs.TargetAssetType)
	sourceProjectID := strings.TrimSpace(ProjectIDFromFullName(sourceName))
	targetProjectID := strings.TrimSpace(ProjectIDFromFullName(targetName))

	attributes := map[string]any{
		"parent_scope_kind":        string(obs.Boundary.ParentScopeKind),
		"parent_scope_id":          obs.Boundary.ParentScopeID,
		"asset_type_family":        obs.Boundary.AssetTypeFamily,
		"content_family":           obs.Boundary.ContentFamily,
		"location_bucket":          obs.Boundary.LocationBucket,
		"source_project_id":        sourceProjectID,
		"target_project_id":        targetProjectID,
		"read_time":                timeOrNil(obs.Boundary.ReadTime),
		"update_time":              timeOrNil(obs.UpdateTime.UTC()),
		"redaction_policy_version": catalog.RedactionPolicyVersion,
	}

	payload, err := factschema.EncodeCloudRelationship(cloudv1.Relationship{
		Provider:                   catalog.CollectorKind,
		RelationshipType:           relationshipType,
		SourceResourceID:           sourceName,
		TargetResourceID:           targetName,
		AccountID:                  optionalStringPtr(canonicalRelationshipAccountID(sourceProjectID, targetProjectID, obs.Boundary)),
		Region:                     optionalStringPtr(obs.Boundary.LocationBucket),
		ServiceKind:                optionalStringPtr(canonicalServiceKind(sourceAssetType, obs.Boundary.AssetTypeFamily)),
		SourceNormalizedResourceID: stringPtr(sourceName),
		TargetNormalizedResourceID: stringPtr(targetName),
		SourceResourceType:         optionalStringPtr(sourceAssetType),
		TargetResourceType:         optionalStringPtr(targetAssetType),
		SupportState:               stringPtr(supportState),
		CollectorInstanceID:        optionalStringPtr(obs.Boundary.CollectorInstanceID),
		Attributes:                 attributes,
	})
	if err != nil {
		return Envelope{}, fmt.Errorf("encode cloud.relationship payload: %w", err)
	}

	return newEnvelope(
		obs.Boundary,
		CloudRelationshipFactKind,
		CloudSchemaVersionV1,
		stableKey,
		sourceRecordID(obs.SourceRecordID, sourceName+"|"+relationshipType+"|"+targetName),
		obs.SourceURI,
		payload,
	), nil
}

// NewCanonicalCloudDNSRecordEnvelope builds the canonical provider-neutral
// cloud.dns_record fact alongside gcp_dns_record for one Cloud DNS record.
// Record name and target fingerprints are always emitted; plaintext fields
// follow the same fail-closed redaction policy as gcp_dns_record.
func NewCanonicalCloudDNSRecordEnvelope(obs DNSRecordObservation, key redact.Key) (Envelope, error) {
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
	targetFingerprints := fingerprintSortedDNSTargets(sortedRawTargets, recordType, key)
	plaintextTargets := plaintextDNSTargets(recordType, sortedRawTargets)
	recordNameFingerprint := dnsRecordNameFingerprint(recordName, recordType, key)
	plaintextName := plaintextDNSRecordName(recordType, recordName)

	var normalizedRecordName *string
	if plaintextName != nil {
		normalizedRecordName = optionalStringPtr(normalizeDNSRecordName(*plaintextName))
	}

	stableKey := stableID(CloudDNSRecordFactKind, map[string]any{
		"provider":       catalog.CollectorKind,
		"zone_id":        zoneName,
		"record_type":    recordType,
		"record_name":    recordName,
		"content_family": obs.Boundary.ContentFamily,
	})

	projectID := strings.TrimSpace(ProjectIDFromFullName(zoneName))
	targetCount := int64(len(targetFingerprints))
	targetRedacted := len(sortedRawTargets) > 0 && len(plaintextTargets) == 0
	ttl := obs.TTLSeconds

	payload, err := factschema.EncodeCloudDNSRecord(cloudv1.DNSRecord{
		Provider:               catalog.CollectorKind,
		ZoneID:                 zoneName,
		RecordType:             recordType,
		AccountID:              optionalStringPtr(canonicalAccountID(projectID, "", obs.Boundary.ParentScopeID)),
		Region:                 optionalStringPtr(obs.Boundary.LocationBucket),
		ZoneName:               optionalStringPtr(managedZoneNameFromFullName(zoneName)),
		ZoneNormalizedID:       stringPtr(zoneName),
		RecordName:             plaintextName,
		NormalizedRecordName:   normalizedRecordName,
		RecordNameFingerprint:  stringPtr(recordNameFingerprint),
		Targets:                plaintextTargets,
		TargetFingerprints:     targetFingerprints,
		TargetCount:            &targetCount,
		TargetTruncated:        &targetsTruncated,
		TargetRedacted:         &targetRedacted,
		TTLSeconds:             &ttl,
		ProviderTime:           optionalTimeRFC3339Ptr(obs.UpdateTime.UTC()),
		RedactionPolicyVersion: stringPtr(catalog.RedactionPolicyVersion),
		CollectorInstanceID:    optionalStringPtr(obs.Boundary.CollectorInstanceID),
	})
	if err != nil {
		return Envelope{}, fmt.Errorf("encode cloud.dns_record payload: %w", err)
	}

	return newEnvelope(
		obs.Boundary,
		CloudDNSRecordFactKind,
		CloudSchemaVersionV1,
		stableKey,
		sourceRecordID(obs.SourceRecordID, zoneName+"|"+recordType+"|"+recordNameFingerprint),
		obs.SourceURI,
		payload,
	), nil
}

// NewCanonicalCloudTagObservationEnvelope builds the canonical provider-neutral
// cloud.tag_observation fact alongside gcp_tag_observation. Tag values are
// strictly HMAC-fingerprinted and never emitted raw.
func NewCanonicalCloudTagObservationEnvelope(obs TagObservation, key redact.Key) (Envelope, error) {
	if err := validateBoundary(obs.Boundary); err != nil {
		return Envelope{}, err
	}
	if key.IsZero() {
		return Envelope{}, fmt.Errorf("gcp tag observation requires a redaction key")
	}
	fullName := strings.TrimSpace(obs.FullResourceName)
	if fullName == "" {
		return Envelope{}, fmt.Errorf("gcp tag observation requires full_resource_name")
	}
	assetType := strings.TrimSpace(obs.AssetType)
	if assetType == "" {
		return Envelope{}, fmt.Errorf("gcp tag observation requires asset_type")
	}
	fingerprints, tagKeys := fingerprintTagValues(obs.Tags, key)
	if len(fingerprints) == 0 {
		return Envelope{}, fmt.Errorf("gcp tag observation requires at least one tag")
	}

	sourceKind := strings.TrimSpace(obs.SourceKind)
	stableKey := stableID(CloudTagObservationFactKind, map[string]any{
		"provider":       catalog.CollectorKind,
		"resource_id":    fullName,
		"resource_type":  assetType,
		"content_family": obs.Boundary.ContentFamily,
		"source_kind":    sourceKind,
	})

	projectID := strings.TrimSpace(ProjectIDFromFullName(fullName))
	ancestry := NormalizeAncestry(obs.Ancestors)
	tagCount := int64(len(fingerprints))
	payload, err := factschema.EncodeCloudTagObservation(cloudv1.TagObservation{
		Provider:               catalog.CollectorKind,
		ResourceID:             fullName,
		ResourceType:           assetType,
		TagValueFingerprints:   fingerprints,
		AccountID:              optionalStringPtr(canonicalAccountID(projectID, ancestry.ProjectNumber, obs.Boundary.ParentScopeID)),
		Region:                 optionalStringPtr(obs.Boundary.LocationBucket),
		NormalizedResourceID:   stringPtr(fullName),
		ServiceKind:            optionalStringPtr(canonicalServiceKind(assetType, obs.Boundary.AssetTypeFamily)),
		TagKeys:                tagKeys,
		TagCount:               &tagCount,
		SourceKind:             optionalStringPtr(sourceKind),
		TagInheritanceState:    cleanInheritanceState(obs.InheritanceState, fingerprints),
		ProviderTime:           optionalTimeRFC3339Ptr(obs.UpdateTime.UTC()),
		RedactionPolicyVersion: stringPtr(catalog.RedactionPolicyVersion),
	})
	if err != nil {
		return Envelope{}, fmt.Errorf("encode cloud.tag_observation payload: %w", err)
	}

	return newEnvelope(
		obs.Boundary,
		CloudTagObservationFactKind,
		CloudSchemaVersionV1,
		stableKey,
		sourceRecordID(obs.SourceRecordID, fullName),
		obs.SourceURI,
		payload,
	), nil
}

// NewCanonicalCloudWarningEnvelope builds the canonical provider-neutral
// cloud.warning fact alongside gcp_collection_warning for one explicit
// collection coverage outcome.
func NewCanonicalCloudWarningEnvelope(obs WarningObservation) (Envelope, error) {
	if err := validateBoundary(obs.Boundary); err != nil {
		return Envelope{}, err
	}
	if !ValidWarningKind(obs.WarningKind) {
		return Envelope{}, fmt.Errorf("gcp warning observation has invalid warning_kind %q", obs.WarningKind)
	}
	if !ValidOutcome(obs.Outcome) {
		return Envelope{}, fmt.Errorf("gcp warning observation has invalid outcome %q", obs.Outcome)
	}

	keyFields := map[string]any{
		"provider":          catalog.CollectorKind,
		"asset_type_family": obs.Boundary.AssetTypeFamily,
		"content_family":    obs.Boundary.ContentFamily,
		"generation_id":     obs.Boundary.GenerationID,
		"outcome":           obs.Outcome,
		"parent_scope_id":   obs.Boundary.ParentScopeID,
		"warning_kind":      obs.WarningKind,
	}
	if recordID := strings.TrimSpace(obs.SourceRecordID); recordID != "" {
		keyFields["source_record_id"] = recordID
	}
	stableKey := stableID(CloudWarningFactKind, keyFields)

	hiddenCount := int64(obs.HiddenCount)
	retryable := obs.Retryable
	payload, err := factschema.EncodeCloudWarning(cloudv1.Warning{
		Provider:            catalog.CollectorKind,
		WarningKind:         obs.WarningKind,
		Outcome:             obs.Outcome,
		AccountID:           optionalStringPtr(obs.Boundary.ParentScopeID),
		Region:              optionalStringPtr(obs.Boundary.LocationBucket),
		ServiceKind:         optionalStringPtr(obs.Boundary.AssetTypeFamily),
		Endpoint:            optionalStringPtr(obs.SourceURI),
		Message:             optionalStringPtr(obs.Reason),
		Retryable:           &retryable,
		HiddenCount:         &hiddenCount,
		CollectorInstanceID: optionalStringPtr(obs.Boundary.CollectorInstanceID),
		Attributes: map[string]any{
			"parent_scope_kind": string(obs.Boundary.ParentScopeKind),
			"parent_scope_id":   obs.Boundary.ParentScopeID,
			"asset_type_family": obs.Boundary.AssetTypeFamily,
			"content_family":    obs.Boundary.ContentFamily,
			"location_bucket":   obs.Boundary.LocationBucket,
		},
	})
	if err != nil {
		return Envelope{}, fmt.Errorf("encode cloud.warning payload: %w", err)
	}

	return newEnvelope(
		obs.Boundary,
		CloudWarningFactKind,
		CloudSchemaVersionV1,
		stableKey,
		sourceRecordID(obs.SourceRecordID, obs.WarningKind+":"+obs.Outcome),
		obs.SourceURI,
		payload,
	), nil
}

func canonicalAccountID(projectID, projectNumber, parentScopeID string) string {
	if trimmed := strings.TrimSpace(projectID); trimmed != "" && trimmed != "_" {
		return trimmed
	}
	if trimmed := strings.TrimSpace(projectNumber); trimmed != "" {
		return trimmed
	}
	return strings.TrimSpace(parentScopeID)
}

func canonicalRelationshipAccountID(sourceProjectID, targetProjectID string, boundary Boundary) string {
	if trimmed := strings.TrimSpace(sourceProjectID); trimmed != "" && trimmed != "_" {
		return trimmed
	}
	if trimmed := strings.TrimSpace(targetProjectID); trimmed != "" && trimmed != "_" {
		return trimmed
	}
	return strings.TrimSpace(boundary.ParentScopeID)
}

func canonicalServiceKind(assetType, fallbackFamily string) string {
	if family := AssetTypeFamily(assetType); family != "" && family != catalog.UnknownLabel {
		return family
	}
	return strings.TrimSpace(fallbackFamily)
}

func managedZoneNameFromFullName(zoneFullName string) string {
	segments := strings.Split(strings.TrimSpace(zoneFullName), "/")
	for i := 0; i < len(segments)-1; i++ {
		if segments[i] == "managedZones" {
			return strings.TrimSpace(segments[i+1])
		}
	}
	return ""
}

func normalizeDNSRecordName(name string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(name), "."))
}

func optionalStringPtr(value string) *string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func optionalTimeRFC3339Ptr(t time.Time) *string {
	if t.IsZero() {
		return nil
	}
	formatted := t.UTC().Format(time.RFC3339Nano)
	return &formatted
}
