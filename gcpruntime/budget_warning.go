// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"fmt"
	"strings"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
)

// TruncationWarningEnvelope builds the legacy gcp_collection_warning fact that
// marks claim-level record or byte truncation. A partial result must carry
// warning evidence so WarningCount is never zero on a truncated claim. The
// boundary is rebuilt from the snapshot scope identity, so the warning joins
// the same generation as the facts it truncates.
func TruncationWarningEnvelope(snap CollectedSnapshot, fencingToken int64) (gcpcloud.Envelope, error) {
	obs := truncationWarningObservation(snap, fencingToken)
	envelope, err := gcpcloud.NewCollectionWarningEnvelope(obs)
	if err != nil {
		return gcpcloud.Envelope{}, fmt.Errorf("build truncation warning: %w", err)
	}
	return envelope, nil
}

// TruncationWarningEnvelopes builds both the legacy gcp_collection_warning and
// canonical cloud.warning facts that mark claim-level record or byte
// truncation.
func TruncationWarningEnvelopes(snap CollectedSnapshot, fencingToken int64) ([]gcpcloud.Envelope, error) {
	obs := truncationWarningObservation(snap, fencingToken)
	legacy, err := gcpcloud.NewCollectionWarningEnvelope(obs)
	if err != nil {
		return nil, fmt.Errorf("build truncation warning: %w", err)
	}
	canonical, err := gcpcloud.NewCanonicalCloudWarningEnvelope(obs)
	if err != nil {
		return nil, fmt.Errorf("build canonical truncation warning: %w", err)
	}
	return []gcpcloud.Envelope{legacy, canonical}, nil
}

func truncationWarningObservation(snap CollectedSnapshot, fencingToken int64) gcpcloud.WarningObservation {
	if fencingToken <= 0 {
		fencingToken = 1
	}
	boundary := gcpcloud.Boundary{
		CollectorInstanceID: snap.Scope.Metadata["collector_instance_id"],
		ParentScopeKind:     gcpcloud.ParentScopeKind(snap.Scope.Metadata["parent_scope_kind"]),
		ParentScopeID:       parentScopeIDFromScopeID(snap.Scope.ScopeID),
		AssetTypeFamily:     snap.Scope.Metadata["asset_type_family"],
		ContentFamily:       snap.Scope.Metadata["content_family"],
		LocationBucket:      snap.Scope.Metadata["location_bucket"],
		ScopeID:             snap.Scope.ScopeID,
		GenerationID:        snap.Generation.GenerationID,
		FencingToken:        fencingToken,
		ObservedAt:          snap.Generation.ObservedAt,
	}
	return gcpcloud.WarningObservation{
		Boundary:    boundary,
		WarningKind: catalog.WarningKindQuota,
		Outcome:     catalog.OutcomePartial,
		Reason:      "claim budget exceeded; facts truncated to fit page budget",
		Retryable:   true,
		SourceURI:   "cai://assets.list",
	}
}

// HasWarningEnvelope reports whether envelopes already carry a
// gcp_collection_warning or cloud.warning fact.
func HasWarningEnvelope(envelopes []gcpcloud.Envelope) bool {
	for _, envelope := range envelopes {
		if gcpcloud.IsWarningFactKind(envelope.FactKind) {
			return true
		}
	}
	return false
}

// parentScopeIDFromScopeID extracts the parent id segment from a derived
// scope id of the form gcp:<kind>:<parent_id>:<asset>:<content>:<location>.
func parentScopeIDFromScopeID(scopeID string) string {
	parts := strings.Split(strings.TrimSpace(scopeID), ":")
	if len(parts) < 3 {
		return ""
	}
	return parts[2]
}
