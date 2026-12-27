// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/internal/scopecursor"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// matchingCursor builds an injected cursor that passes every guard for the
// given config and digest, so only the result's own shape decides.
func matchingCursor(t *testing.T, config map[string]any, digest string) map[string]any {
	t.Helper()
	var stdin bytes.Buffer
	request := sdkRequest{ProtocolVersion: sdk.ProtocolVersionV1Alpha1, Claim: cursorClaim(0), Config: config}
	if err := json.NewEncoder(&stdin).Encode(request); err != nil {
		t.Fatalf("json.Encode(request) error = %v", err)
	}
	plan, err := parseSDKStdio(&stdin)
	if err != nil {
		t.Fatalf("parseSDKStdio error = %v", err)
	}
	// The flag defaults are the file-mode parent scope run() passes.
	fingerprint := cursorConfigFingerprint(plan, "project", "my-project")
	return hostCursorFrom(&scopecursor.Update{
		CursorValue: digest,
		Metadata:    scopecursor.NewMetadata(fingerprint, cursorDigestVersion, time.Now().UTC().Add(-time.Hour), nil),
	})
}

// TestHostCursorPartialClaimHolds proves a budget-truncated partial claim
// never reports unchanged, even when a guard-matching cursor equals its
// digest: it keeps every surviving fact and emits an explicit hold.
func TestHostCursorPartialClaimHolds(t *testing.T) {
	t.Parallel()

	partialConfig := func() map[string]any {
		return map[string]any{
			"source": map[string]any{"input": "../../testdata/complete.json"},
			"limits": map[string]any{"claimTimeoutSeconds": 60.0, "maxPageBytes": 4500.0},
		}
	}
	first := runCursorClaim(t, cursorClaim(0), partialConfig())
	if first.result.State != sdk.ResultPartial {
		t.Fatalf("state = %q, want partial under the page budget", first.result.State)
	}
	config := partialConfig()
	config[scopecursor.HostConfigKey] = matchingCursor(t, partialConfig(), first.result.Generation.FreshnessHint)
	second := runCursorClaim(t, cursorClaim(1), config)
	if second.result.State != sdk.ResultPartial || len(second.result.Facts) == 0 {
		t.Fatalf("state = %q facts = %d, want partial with facts (never unchanged)", second.result.State, len(second.result.Facts))
	}
	if got := string(second.keys["cursor"]); got != `{"hold":true}` {
		t.Fatalf("cursor = %s, want {\"hold\":true}", got)
	}
	if !strings.Contains(second.stderr, decisionLine(scopecursor.DecisionHeld)) {
		t.Fatalf("stderr missing held decision: %q", second.stderr)
	}
}

// TestHostCursorDegradedCompleteHolds proves a complete-state result that
// still carries degradation (an in-band warning fact for a forbidden
// service, a warning status, or a failure status) holds instead of
// confirming or advancing a matching cursor.
func TestHostCursorDegradedCompleteHolds(t *testing.T) {
	t.Parallel()

	digest := "gcp:" + strings.Repeat("a", 64)
	cursor := hostCursor{found: true, state: scopecursor.State{
		CursorValue: digest,
		Metadata:    scopecursor.NewMetadata("fp", cursorDigestVersion, time.Now().UTC(), nil),
	}}
	resource := sdk.Fact{Kind: gcpcloud.GCPCloudResourceFactKind, StableKey: "r1"}
	cases := map[string]sdk.Result{
		"failed service warning fact": {State: sdk.ResultComplete, Facts: []sdk.Fact{resource, {Kind: gcpcloud.GCPCollectionWarningFactKind, StableKey: "w1"}}},
		"warning status":              {State: sdk.ResultComplete, Facts: []sdk.Fact{resource}, Statuses: []sdk.Status{{Class: sdk.StatusWarning, WarningCount: 1}}},
		"failure status":              {State: sdk.ResultComplete, Facts: []sdk.Fact{resource}, Statuses: []sdk.Status{{Class: sdk.StatusFailure, FailureClass: "service-forbidden"}}},
		"partial flag":                {State: sdk.ResultComplete, Facts: []sdk.Fact{resource}, Statuses: []sdk.Status{{Class: sdk.StatusProgress, Partial: true}}},
		"partial state":               {State: sdk.ResultPartial, Facts: []sdk.Fact{resource}, Statuses: []sdk.Status{{Class: sdk.StatusWarning, Partial: true}}},
		"empty digest":                {State: sdk.ResultComplete},
	}
	for name, result := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			outcome := digest
			if name == "empty digest" {
				outcome = ""
			}
			got, update := applyHostCursor(result, outcome, cursor, "fp", time.Now().UTC(), io.Discard)
			if got.State != result.State || len(got.Facts) != len(result.Facts) {
				t.Fatalf("result = %q/%d facts, want the full %q/%d unchanged", got.State, len(got.Facts), result.State, len(result.Facts))
			}
			if update == nil || !update.Hold || update.CursorValue != "" {
				t.Fatalf("update = %+v, want hold only", update)
			}
			if err := scopecursor.ValidateUpdate(update); err != nil {
				t.Fatalf("hold update invalid: %v", err)
			}
		})
	}
}

// TestHostCursorNeverOnRetryableOrTerminal proves retryable and terminal
// results carry no cursor, both at the decision and end to end where the
// collection itself turns terminal under a valid cursor.
func TestHostCursorNeverOnRetryableOrTerminal(t *testing.T) {
	t.Parallel()

	cursor := hostCursor{found: true, state: scopecursor.State{CursorValue: "gcp:x", Metadata: scopecursor.NewMetadata("fp", cursorDigestVersion, time.Now().UTC(), nil)}}
	for _, state := range []sdk.ResultState{sdk.ResultRetryable, sdk.ResultTerminal} {
		if _, update := applyHostCursor(sdk.Result{State: state}, "gcp:x", cursor, "fp", time.Now().UTC(), io.Discard); update != nil {
			t.Fatalf("%s update = %+v, want nil", state, update)
		}
	}
	for name, limits := range map[string]map[string]any{
		"record budget":  {"claimTimeoutSeconds": 60.0, "maxRecordsPerClaim": 1.0},
		"payload budget": {"claimTimeoutSeconds": 60.0, "maxPayloadBytes": 10.0},
	} {
		config := map[string]any{"source": map[string]any{"input": "../../testdata/complete.json"}, "limits": limits}
		config[scopecursor.HostConfigKey] = matchingCursor(t, config, "gcp:x")
		wire := runCursorClaim(t, cursorClaim(1), config)
		if wire.result.State != sdk.ResultTerminal {
			t.Fatalf("%s state = %q, want terminal", name, wire.result.State)
		}
		if _, present := wire.keys["cursor"]; present {
			t.Fatalf("%s terminal result carried a cursor", name)
		}
	}
}

// TestPreviousDigestStillWorksWithoutCursor proves the legacy
// freshness.previousDigest path is unchanged when no host cursor is
// injected: a matching digest reports unchanged, with no cursor emitted.
func TestPreviousDigestStillWorksWithoutCursor(t *testing.T) {
	t.Parallel()

	first := runCursorClaim(t, cursorClaim(0), cursorConfig("../../testdata/complete.json", nil))
	config := cursorConfig("../../testdata/complete.json", map[string]any{
		"freshness": map[string]any{"previousDigest": first.result.Generation.FreshnessHint},
	})
	wire := runCursorClaim(t, cursorClaim(1), config)
	if wire.result.State != sdk.ResultUnchanged || len(wire.result.Facts) != 0 || len(wire.result.Statuses) != 0 {
		t.Fatalf("result = %+v, want the legacy unchanged shape", wire.result)
	}
	if wire.result.Generation.FreshnessHint != "unchanged-digest" {
		t.Fatalf("freshness_hint = %q, want the legacy unchanged-digest", wire.result.Generation.FreshnessHint)
	}
	if _, present := wire.keys["cursor"]; present {
		t.Fatal("legacy unchanged emitted a cursor")
	}
}

// TestValidCursorOverridesPreviousDigest proves a valid host cursor
// governs unchanged detection in both file and live config parsing: a matching
// previousDigest cannot skip the cursor's 24h full-emit backstop, whereas a
// malformed host cursor fails open and preserves freshness.previousDigest.
func TestValidCursorOverridesPreviousDigest(t *testing.T) {
	t.Parallel()

	first := runCursorClaim(t, cursorClaim(0), cursorConfig("../../testdata/complete.json", nil))
	stale := *first.cursor
	stale.Metadata = scopecursor.NewMetadata(first.cursor.Metadata[scopecursor.MetaConfigFingerprint], cursorDigestVersion, time.Now().UTC().Add(-25*time.Hour), nil)
	config := cursorConfig("../../testdata/complete.json", map[string]any{
		"freshness":               map[string]any{"previousDigest": first.result.Generation.FreshnessHint},
		scopecursor.HostConfigKey: hostCursorFrom(&stale),
	})
	wire := runCursorClaim(t, cursorClaim(1), config)
	requireFullEmit(t, wire, scopecursor.DecisionBackstopForced)

	// Malformed cursor fails open and preserves legacy freshness.previousDigest.
	badConfig := cursorConfig("../../testdata/complete.json", map[string]any{
		"freshness":               map[string]any{"previousDigest": first.result.Generation.FreshnessHint},
		scopecursor.HostConfigKey: "not-an-object",
	})
	badWire := runCursorClaim(t, cursorClaim(2), badConfig)
	if badWire.result.State != sdk.ResultUnchanged || len(badWire.result.Facts) != 0 {
		t.Fatalf("malformed cursor + matching previousDigest = %q/%d facts, want legacy unchanged", badWire.result.State, len(badWire.result.Facts))
	}
	if _, present := badWire.keys["cursor"]; present {
		t.Fatal("malformed cursor + legacy unchanged must not emit cursor")
	}

	// Live-mode parseSDKStdio clears live.PreviousDigest when a valid host
	// cursor is present and retains it when the host cursor is malformed.
	parseLive := func(cursorVal any) stdioPlan {
		t.Helper()
		liveCfg := hostActivationConfig()
		liveCfg["freshness"] = map[string]any{"previousDigest": "gcp:legacy-digest"}
		if cursorVal != nil {
			liveCfg[scopecursor.HostConfigKey] = cursorVal
		}
		var stdin bytes.Buffer
		req := sdkRequest{ProtocolVersion: sdk.ProtocolVersionV1Alpha1, Claim: cursorClaim(3), Config: liveCfg}
		if err := json.NewEncoder(&stdin).Encode(req); err != nil {
			t.Fatalf("json.Encode(live req) error = %v", err)
		}
		plan, err := parseSDKStdio(&stdin)
		if err != nil {
			t.Fatalf("parseSDKStdio(live) error = %v", err)
		}
		return plan
	}
	validLive := parseLive(hostCursorFrom(&stale))
	if !validLive.cursor.found || validLive.live.PreviousDigest != "" || validLive.previousDigest != "" {
		t.Fatalf("live valid cursor did not clear previousDigest: found=%v live=%q plan=%q", validLive.cursor.found, validLive.live.PreviousDigest, validLive.previousDigest)
	}
	badLive := parseLive("not-an-object")
	if badLive.cursor.found || badLive.cursor.invalidReason == "" || badLive.live.PreviousDigest != "gcp:legacy-digest" {
		t.Fatalf("live malformed cursor did not retain previousDigest: cursor=%+v live=%q", badLive.cursor, badLive.live.PreviousDigest)
	}
}

// TestCursorConfigFingerprintScope proves the fingerprint tracks the
// effective scope shape but excludes credential references and claim
// identity, and ignores content-family order.
func TestCursorConfigFingerprintScope(t *testing.T) {
	t.Parallel()

	fingerprint := func(mutate func(map[string]any)) string {
		t.Helper()
		config := hostActivationConfig()
		scope := config["scopes"].([]any)[0].(map[string]any)
		scope["content_families"] = []any{"resource", "iam_policy"}
		mutate(scope)
		plan, err := parseLiveConfig(config)
		if err != nil {
			t.Fatalf("parseLiveConfig error = %v", err)
		}
		return cursorConfigFingerprint(stdioPlan{liveMode: true, live: plan, sourceURI: plan.SourceURI, limits: plan.Limits}, "", "")
	}
	base := fingerprint(func(map[string]any) {})
	if got := fingerprint(func(s map[string]any) { s["credential_ref"] = "other-readonly-sa" }); got != base {
		t.Fatal("credential_ref change moved the fingerprint")
	}
	if got := fingerprint(func(s map[string]any) { s["content_families"] = []any{"iam_policy", "resource"} }); got != base {
		t.Fatal("content_families order moved the fingerprint")
	}
	for name, mutate := range map[string]func(map[string]any){
		"parent scope":    func(s map[string]any) { s["parent_scope_id"] = "other-project" },
		"asset family":    func(s map[string]any) { s["asset_type_family"] = "compute" },
		"location bucket": func(s map[string]any) { s["location_bucket"] = "us-central1" },
		"tags enabled":    func(s map[string]any) { s["direct_tags_enabled"] = true },
	} {
		if got := fingerprint(mutate); got == base {
			t.Fatalf("%s change kept the fingerprint", name)
		}
	}
	if strings.Contains(base, "gcp-readonly-sa") {
		t.Fatal("fingerprint leaks the credential reference")
	}
}
