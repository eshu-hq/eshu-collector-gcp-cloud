// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/scopecursor"
)

// attachTelemetryWithinBudget attaches the telemetry delta only while the
// marshaled stdout document (result plus cursor plus trailing newline)
// stays within MaxPageBytes. Budget fitting runs before telemetry exists,
// so without this guard the delta could push an in-budget result over the
// host page bound; dropping the delta keeps the facts and loses only the
// replayable metrics, which a bounded WARN on stderr records.
func attachTelemetryWithinBudget(tel *claimTelemetry, result *sdk.Result, cursorUpdate *scopecursor.Update, limits ResourceUse) {
	tel.attach(result)
	if result == nil || result.Telemetry == nil || limits.MaxPageBytes <= 0 {
		return
	}
	payload, err := scopecursor.MarshalResult(*result, cursorUpdate)
	if err != nil {
		// Encode surfaces the same failure; never mask it here.
		return
	}
	if len(payload)+1 <= limits.MaxPageBytes {
		return
	}
	result.Telemetry = nil
	if logger := tel.logger(); logger != nil {
		logger.WarnContext(tel.context(), "gcp collector telemetry dropped to fit page budget",
			slog.String("reason", "page_budget_exceeded"),
			slog.Int("max_page_bytes", limits.MaxPageBytes),
			slog.Int("payload_bytes", len(payload)+1),
		)
	}
}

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
		warnings, err := gcpruntime.TruncationWarningEnvelopes(snapshot, claimFencingToken(claim))
		if err != nil {
			return gcpruntime.CollectedSnapshot{}, err
		}
		snapshot.Envelopes = append(snapshot.Envelopes, warnings...)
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
			// Under tight budgets (e.g. maxRecordsPerClaim == 1 or a page cap
			// that fits one warning fact but not two), drop the paired canonical
			// cloud.warning while retaining the legacy gcp_collection_warning so
			// partial coverage still fits within budget.
			snapshot.Envelopes = dropLastCanonicalWarning(snapshot.Envelopes)
			if len(snapshot.Envelopes) == before {
				return snapshot, nil
			}
		}
	}
}

func dropLastCanonicalWarning(envelopes []gcpcloud.Envelope) []gcpcloud.Envelope {
	hasLegacy := false
	for _, env := range envelopes {
		if env.FactKind == gcpcloud.GCPCollectionWarningFactKind {
			hasLegacy = true
			break
		}
	}
	if !hasLegacy {
		return envelopes
	}
	for i := len(envelopes) - 1; i >= 0; i-- {
		if envelopes[i].FactKind == gcpcloud.CloudWarningFactKind {
			return append(envelopes[:i:i], envelopes[i+1:]...)
		}
	}
	return envelopes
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
		if !gcpcloud.IsWarningFactKind(envelopes[i].FactKind) {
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
