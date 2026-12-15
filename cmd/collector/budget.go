// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// fitSnapshotToBudgets trims a snapshot until its real marshalled SDK
// result fits MaxPageBytes and MaxRecordsPerClaim. Truncation marks the
// snapshot partial and guarantees a gcp_collection_warning fact survives,
// with room reserved for it, so WarningCount is never zero on a partial.
func fitSnapshotToBudgets(claim sdk.Claim, snapshot gcpruntime.CollectedSnapshot, limits ResourceUse) (gcpruntime.CollectedSnapshot, error) {
	overRecords := limits.MaxRecordsPerClaim > 0 && len(snapshot.Envelopes) > limits.MaxRecordsPerClaim
	overBytes, err := snapshotResultOverBytes(claim, snapshot, limits)
	if err != nil {
		return gcpruntime.CollectedSnapshot{}, err
	}
	if !snapshot.Partial && !overRecords && !overBytes {
		return snapshot, nil
	}
	snapshot.Partial = true
	if !gcpruntime.HasWarningEnvelope(snapshot.Envelopes) {
		warning, err := gcpruntime.TruncationWarningEnvelope(snapshot, claimFencingToken(claim))
		if err != nil {
			return gcpruntime.CollectedSnapshot{}, err
		}
		snapshot.Envelopes = append(snapshot.Envelopes, warning)
	}
	for {
		overRecords = limits.MaxRecordsPerClaim > 0 && len(snapshot.Envelopes) > limits.MaxRecordsPerClaim
		overBytes, err = snapshotResultOverBytes(claim, snapshot, limits)
		if err != nil {
			return gcpruntime.CollectedSnapshot{}, err
		}
		if !overRecords && !overBytes {
			return snapshot, nil
		}
		before := len(snapshot.Envelopes)
		snapshot.Envelopes = dropLastNonWarning(snapshot.Envelopes)
		if len(snapshot.Envelopes) == before {
			return snapshot, nil
		}
	}
}

func snapshotResultOverBytes(claim sdk.Claim, snapshot gcpruntime.CollectedSnapshot, limits ResourceUse) (bool, error) {
	if limits.MaxPageBytes <= 0 {
		return false, nil
	}
	result, err := gcpruntime.ToSDKResult(claim, snapshot)
	if err != nil {
		return false, err
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return false, fmt.Errorf("encode result: %w", err)
	}
	return len(encoded) > limits.MaxPageBytes, nil
}

func dropLastNonWarning(envelopes []gcpcloud.Envelope) []gcpcloud.Envelope {
	for i := len(envelopes) - 1; i >= 0; i-- {
		if envelopes[i].FactKind != gcpcloud.GCPCollectionWarningFactKind {
			return append(envelopes[:i:i], envelopes[i+1:]...)
		}
	}
	return envelopes
}

func claimFencingToken(claim sdk.Claim) int64 {
	token, err := strconv.ParseInt(strings.TrimSpace(string(claim.FencingToken)), 10, 64)
	if err != nil || token <= 0 {
		return 1
	}
	return token
}
