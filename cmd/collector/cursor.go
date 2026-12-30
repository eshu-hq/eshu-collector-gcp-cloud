// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/scopecursor"
)

// The host-owned scope cursor (eshu-hq/eshu#13386) is a Class D canonical
// content-digest cursor here: every claim still performs the full bounded
// collection, and the cursor value is the same gcpruntime.ContentDigest the
// unchanged check and the SDK FreshnessHint already use. A matching cursor
// lets a clean complete claim report unchanged with zero facts instead of
// re-emitting the whole snapshot. There is no delta-hint consumer and no
// partial-slice complete: the host treats a non-Git complete as a full
// snapshot, so only a full, clean collection may confirm or advance to a
// content digest.
//
// Any committed partial or degraded complete result overwrites the host's
// active generation, so holding the prior clean digest would let the next
// clean claim falsely match as unchanged and strand the graph on degraded
// evidence. Degraded and partial results therefore clear
// generation.freshness_hint and advance the cursor to
// cursorUnconfirmedSentinel (hold=false, empty metadata), forcing the next
// clean claim to miss and emit in full.

const (
	// cursorDigestVersion names the digest algorithm the cursor value was
	// computed with. Bump it whenever ContentDigest or the emitted fact
	// shape changes, so every stored cursor misses and forces a full emit.
	cursorDigestVersion = "gcp-cloud-cursor-v1"
	// cursorUnconfirmedSentinel is emitted as cursor_value (hold=false,
	// empty metadata) on any committed partial or degraded complete result
	// so any prior clean digest in collector_scope_cursors is overwritten
	// and cannot falsely confirm a later claim as unchanged.
	cursorUnconfirmedSentinel = "gcp-cloud-unconfirmed"
	// cursorReasonUnconfirmed labels the sentinel advance on stderr so
	// operators can distinguish degraded sentinel advances from clean ones.
	cursorReasonUnconfirmed = "unconfirmed_degraded"
	// cursorReasonUnconfirmedSentinel labels a clean claim that missed
	// because the stored cursor held cursorUnconfirmedSentinel.
	cursorReasonUnconfirmedSentinel = "unconfirmed_sentinel"
	// cursorBackstopMaxAge forces a full emit once the last full emission
	// recorded in full_at is at least this old, whatever the digest says.
	cursorBackstopMaxAge = 24 * time.Hour
)

// hostCursor is the host-injected cursor state for one claim, extracted
// from Request.Config before any config parsing. A malformed or oversized
// injection fails open: found is false and invalidReason names why, so the
// claim runs a full scan instead of failing terminal.
type hostCursor struct {
	state         scopecursor.State
	found         bool
	invalidReason string
}

// extractHostCursor strips host_scope_cursor from the request config and
// returns the remaining config for the normal parsers. The caller's map is
// never mutated.
func extractHostCursor(config map[string]any) (hostCursor, map[string]any) {
	state, found, stripped, invalidReason := scopecursor.ExtractFromConfig(config)
	return hostCursor{state: state, found: found, invalidReason: invalidReason}, stripped
}

// fingerprintScope is the non-secret effective shape of one scope. It
// carries no credential reference, generation, or fencing token: those
// either are secret-adjacent or change on every claim.
type fingerprintScope struct {
	ParentScopeKind      string   `json:"parent_scope_kind"`
	ParentScopeID        string   `json:"parent_scope_id"`
	AssetTypeFamily      string   `json:"asset_type_family"`
	ContentFamily        string   `json:"content_family"`
	ContentFamilies      []string `json:"content_families"`
	LocationBucket       string   `json:"location_bucket"`
	DirectTagsEnabled    bool     `json:"direct_tags_enabled"`
	EffectiveTagsEnabled bool     `json:"effective_tags_enabled"`
	QuotaProjectID       string   `json:"quota_project_id"`
}

// fingerprintInput is the fixed, ordered struct hashed into
// config_fingerprint. The source URI is included because the content digest
// does not cover fact source references.
type fingerprintInput struct {
	Mode                string             `json:"mode"`
	CollectorInstanceID string             `json:"collector_instance_id"`
	InputPath           string             `json:"input_path"`
	SourceURI           string             `json:"source_uri"`
	Scopes              []fingerprintScope `json:"scopes"`
	MaxRecordsPerClaim  int                `json:"max_records_per_claim"`
	MaxPayloadBytes     int                `json:"max_payload_bytes"`
	MaxPageBytes        int                `json:"max_page_bytes"`
}

// cursorConfigFingerprint hashes the effective non-secret configuration
// that shapes one claim's emission. File-mode plans take their parent scope
// from the command flags; live plans take it from the activation scopes.
func cursorConfigFingerprint(plan stdioPlan, parentScopeKind, parentScopeID string) string {
	input := fingerprintInput{
		SourceURI:          strings.TrimSpace(plan.sourceURI),
		MaxRecordsPerClaim: plan.limits.MaxRecordsPerClaim,
		MaxPayloadBytes:    plan.limits.MaxPayloadBytes,
		MaxPageBytes:       plan.limits.MaxPageBytes,
	}
	if plan.liveMode {
		input.Mode = "live"
		input.CollectorInstanceID = plan.live.CollectorInstanceID
		for _, scope := range plan.live.Scopes {
			families := slices.Clone(scope.ContentFamilies)
			slices.Sort(families)
			input.Scopes = append(input.Scopes, fingerprintScope{
				ParentScopeKind:      string(scope.ParentScopeKind),
				ParentScopeID:        scope.ParentScopeID,
				AssetTypeFamily:      scope.AssetTypeFamily,
				ContentFamily:        scope.ContentFamily,
				ContentFamilies:      families,
				LocationBucket:       scope.LocationBucket,
				DirectTagsEnabled:    scope.DirectTagsEnabled,
				EffectiveTagsEnabled: scope.EffectiveTagsEnabled,
				QuotaProjectID:       scope.QuotaProjectID,
			})
		}
	} else {
		input.Mode = "file"
		input.InputPath = plan.inputPath
		input.Scopes = []fingerprintScope{{
			ParentScopeKind: strings.TrimSpace(parentScopeKind),
			ParentScopeID:   strings.TrimSpace(parentScopeID),
		}}
	}
	// A fixed struct of strings, ints, bools, and string slices always
	// marshals; the error branch only guards against a future field type.
	encoded, err := json.Marshal(input)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// applyHostCursor decides the cursor for one emitted result and, when a
// valid matching cursor confirms a clean complete collection, replaces the
// result with an unchanged outcome. It writes one cursor_decision line per
// claim (plus one ignored_invalid line for a malformed injection) to
// stderr, before the health line.
//
//   - retryable and terminal results never carry a cursor.
//   - partial or degraded complete results keep every fact, clear
//     generation.freshness_hint, and emit an explicit unconfirmed sentinel
//     advance (cursor_value="gcp-cloud-unconfirmed", hold=false, empty
//     metadata) so no prior clean digest remains stored against a degraded
//     active generation.
//   - a stored unconfirmed sentinel never matches as unchanged; the next
//     clean complete claim always misses and emits in full.
//   - a clean complete result whose digest equals a guard-matching cursor
//     younger than the backstop becomes unchanged with the cursor preserved.
//   - any other clean complete result emits in full and advances the
//     cursor to its digest with fresh guard metadata.
func applyHostCursor(ctx context.Context, result sdk.Result, outcomeDigest string, cursor hostCursor, configFingerprint string, now time.Time, logger *slog.Logger) (sdk.Result, *scopecursor.Update) {
	if cursor.invalidReason != "" {
		scopecursor.LogDecisionContext(ctx, logger, scopecursor.DecisionIgnoredInvalid, cursor.invalidReason)
	}
	switch result.State {
	case sdk.ResultRetryable, sdk.ResultTerminal:
		return result, nil
	case sdk.ResultUnchanged:
		// Only the legacy freshness.previousDigest path reaches here, and
		// only without a valid host cursor: it confirms nothing about the
		// cursor, so the host's stored state is left as it is.
		scopecursor.LogDecisionContext(ctx, logger, scopecursor.DecisionUnchanged, "previous_digest")
		return result, nil
	}
	if degradedResult(result) || outcomeDigest == "" {
		result.Generation.FreshnessHint = ""
		scopecursor.LogDecisionContext(ctx, logger, scopecursor.DecisionAdvanced, cursorReasonUnconfirmed)
		return result, &scopecursor.Update{CursorValue: cursorUnconfirmedSentinel}
	}
	decision, reason := scopecursor.DecisionAdvanced, ""
	switch {
	case !cursor.found:
		decision = scopecursor.DecisionMiss
	case cursor.state.CursorValue == cursorUnconfirmedSentinel:
		decision, reason = scopecursor.DecisionMiss, cursorReasonUnconfirmedSentinel
	case !scopecursor.GuardMatch(cursor.state, configFingerprint, cursorDigestVersion):
		decision, reason = scopecursor.DecisionMiss, "guard_mismatch"
	case scopecursor.BackstopDue(cursor.state, now, cursorBackstopMaxAge):
		decision = scopecursor.DecisionBackstopForced
	case cursor.state.CursorValue == outcomeDigest:
		unchanged, _ := unchangedOutcome(result.Claim, cursor.state.CursorValue, outcomeDigest)
		unchanged.Statuses = []sdk.Status{{Class: sdk.StatusProgress, FactCount: 0}}
		scopecursor.LogDecisionContext(ctx, logger, scopecursor.DecisionUnchanged, "")
		return unchanged, &scopecursor.Update{
			CursorValue: cursor.state.CursorValue,
			Metadata:    maps.Clone(cursor.state.Metadata),
		}
	}
	scopecursor.LogDecisionContext(ctx, logger, decision, reason)
	return result, &scopecursor.Update{
		CursorValue: outcomeDigest,
		Metadata:    scopecursor.NewMetadata(configFingerprint, cursorDigestVersion, now, nil),
	}
}

// degradedResult reports whether a result is anything short of a clean,
// full complete collection: a non-complete state, any warning or failure
// status, any partial flag or warning count, or any in-band
// gcp_collection_warning fact (forbidden service, expired page token,
// quota, stale generation, or budget truncation).
func degradedResult(result sdk.Result) bool {
	if result.State != sdk.ResultComplete {
		return true
	}
	for _, status := range result.Statuses {
		if status.Class == sdk.StatusWarning || status.Class == sdk.StatusFailure || status.Partial || status.WarningCount > 0 {
			return true
		}
	}
	for _, fact := range result.Facts {
		if fact.Kind == gcpcloud.GCPCollectionWarningFactKind {
			return true
		}
	}
	return false
}
