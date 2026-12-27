// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// digestEvidence computes the opaque evidence digest for one emission. It
// delegates to gcpruntime.ContentDigest, the single digest implementation,
// so the unchanged check and the SDK FreshnessHint always agree and both
// exclude volatile per-poll timestamps such as read_time. An empty
// envelope set yields no digest, so an empty scan never reads as unchanged
// evidence and never advances the freshness signal.
func digestEvidence(envelopes []gcpcloud.Envelope) string {
	return gcpruntime.ContentDigest(envelopes)
}

// healthDigest selects the digest the health monitor records for one
// emitted result: the evidence digest the collection computed, covering
// exactly the facts the host admits. Terminal and unchanged outcomes record
// nothing, and an empty digest records nothing.
func healthDigest(outcomeDigest string, result sdk.Result) string {
	if result.State == sdk.ResultTerminal || result.State == sdk.ResultUnchanged {
		return ""
	}
	return outcomeDigest
}

// unchangedOutcome short-circuits a claim whose evidence has not moved since
// the previous digest the host recorded. It reports the unchanged shape
// with no facts, leaving the host's digest alone. An empty previous or
// outcome digest never matches: the first claim after a fresh scan always
// performs a full collection.
func unchangedOutcome(claim sdk.Claim, previousDigest, outcomeDigest string) (sdk.Result, bool) {
	if previousDigest == "" || outcomeDigest == "" ||
		previousDigest == cursorUnconfirmedSentinel || outcomeDigest == cursorUnconfirmedSentinel ||
		previousDigest != outcomeDigest {
		return sdk.Result{}, false
	}
	now := time.Now().UTC()
	return sdk.Result{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		State:           sdk.ResultUnchanged,
		Claim:           claim,
		Generation:      sdk.Generation{ID: claim.GenerationID, ObservedAt: now, FreshnessHint: "unchanged-digest"},
	}, true
}
