// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpcloud

import "github.com/eshu-hq/eshu-sdk/factschema"

// Provenance: kind and schema-version constants ported from
// go/internal/facts/cloud/gcp.go at core commit 57d11add46. Values are pinned
// byte-exact by the parity proof test against the checked-in fixture pack;
// do not change them without a contract migration.

// GCP fact kinds and schema versions.
const (
	GCPCloudResourceFactKind        = "gcp_cloud_resource"
	GCPCollectionWarningFactKind    = "gcp_collection_warning"
	GCPCloudRelationshipFactKind    = "gcp_cloud_relationship"
	GCPTagObservationFactKind       = "gcp_tag_observation"
	GCPIAMPolicyObservationFactKind = "gcp_iam_policy_observation"
	GCPDNSRecordFactKind            = "gcp_dns_record"
	GCPImageReferenceFactKind       = "gcp_image_reference"

	GCPCloudResourceSchemaVersion        = "1.1.0"
	GCPCollectionWarningSchemaVersion    = "1.0.0"
	GCPCloudRelationshipSchemaVersion    = "1.0.0"
	GCPTagObservationSchemaVersion       = "1.0.0"
	GCPIAMPolicyObservationSchemaVersion = "1.0.0"
	GCPDNSRecordSchemaVersion            = "1.0.0"
	GCPImageReferenceSchemaVersion       = "1.0.0"
)

// Canonical provider-neutral cloud/v1 fact kinds and schema version emitted
// alongside the legacy gcp_* families for additive multi-cloud cutover.
const (
	CloudResourceFactKind       = factschema.FactKindCloudResource
	CloudRelationshipFactKind   = factschema.FactKindCloudRelationship
	CloudDNSRecordFactKind      = factschema.FactKindCloudDNSRecord
	CloudTagObservationFactKind = factschema.FactKindCloudTagObservation
	CloudWarningFactKind        = factschema.FactKindCloudWarning

	CloudSchemaVersionV1 = "1.0.0"
)

// GCPFactKinds lists every gcp_* kind this collector emits.
func GCPFactKinds() []string {
	return []string{
		GCPCloudResourceFactKind,
		GCPCloudRelationshipFactKind,
		GCPTagObservationFactKind,
		GCPIAMPolicyObservationFactKind,
		GCPDNSRecordFactKind,
		GCPImageReferenceFactKind,
		GCPCollectionWarningFactKind,
	}
}

// CanonicalCloudFactKinds lists the five canonical provider-neutral cloud/v1
// fact kinds this collector emits alongside the legacy gcp_* families.
func CanonicalCloudFactKinds() []string {
	return []string{
		CloudResourceFactKind,
		CloudRelationshipFactKind,
		CloudDNSRecordFactKind,
		CloudTagObservationFactKind,
		CloudWarningFactKind,
	}
}

// IsWarningFactKind reports whether kind is either the legacy
// gcp_collection_warning kind or the canonical cloud.warning kind.
func IsWarningFactKind(kind string) bool {
	return kind == GCPCollectionWarningFactKind || kind == CloudWarningFactKind
}

// IsResourceFactKind reports whether kind is either the legacy
// gcp_cloud_resource kind or the canonical cloud.resource kind.
func IsResourceFactKind(kind string) bool {
	return kind == GCPCloudResourceFactKind || kind == CloudResourceFactKind
}

// Secrets/IAM mirror kinds carried by this collector.
const (
	GCPIAMPrincipalFactKind        = "gcp_iam_principal"
	GCPIAMTrustPolicyFactKind      = "gcp_iam_trust_policy"
	GCPIAMPermissionPolicyFactKind = "gcp_iam_permission_policy"

	SecretsIAMSchemaVersionV1 = "1.0.0"
)
