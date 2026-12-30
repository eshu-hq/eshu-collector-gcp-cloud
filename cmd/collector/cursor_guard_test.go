// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/scopecursor"
)

func cursorTestLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, nil))
}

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

func requireSentinelUpdate(t *testing.T, update *scopecursor.Update) {
	t.Helper()
	if update == nil || update.Hold || update.CursorValue != cursorUnconfirmedSentinel ||
		update.ETag != "" || update.Serial != "" || update.WatermarkAt != "" || len(update.Metadata) != 0 {
		t.Fatalf("update = %+v, want unconfirmed sentinel %q with hold=false and empty fields", update, cursorUnconfirmedSentinel)
	}
	if err := scopecursor.ValidateUpdate(update); err != nil {
		t.Fatalf("sentinel update invalid: %v", err)
	}
}

func requireSentinelStderr(t *testing.T, stderr string) {
	t.Helper()
	if !strings.Contains(stderr, decisionLine(scopecursor.DecisionAdvanced)) ||
		!strings.Contains(stderr, `"reason":"other"`) {
		t.Fatalf("stderr = %q, want advanced with normalized reason other", stderr)
	}
}

// hostApplyCursor models core Eshu's collector_scope_cursors update:
// hold=true leaves the stored cursor pinned to the prior value, whereas
// hold=false replaces the stored cursor with the emitted update.
func hostApplyCursor(stored map[string]any, update *scopecursor.Update) map[string]any {
	if update == nil || update.Hold {
		return stored
	}
	return hostCursorFrom(update)
}

// TestHostCursorPartialClaimEmitsSentinel proves a budget-truncated partial
// claim never reports unchanged, clears generation.freshness_hint, keeps
// every surviving fact, and emits the explicit unconfirmed sentinel advance.
func TestHostCursorPartialClaimEmitsSentinel(t *testing.T) {
	t.Parallel()

	clean := runCursorClaim(t, cursorClaim(0), cursorConfig("../../testdata/complete.json", nil))
	requireFullEmit(t, clean, scopecursor.DecisionMiss)

	partialConfig := func() map[string]any {
		return map[string]any{
			"source": map[string]any{"input": "../../testdata/complete.json"},
			"limits": map[string]any{"claimTimeoutSeconds": 60.0, "maxPageBytes": 4500.0},
		}
	}
	cfg := partialConfig()
	cfg[scopecursor.HostConfigKey] = matchingCursor(t, partialConfig(), clean.cursor.CursorValue)
	first := runCursorClaim(t, cursorClaim(1), cfg)
	if first.result.State != sdk.ResultPartial || len(first.result.Facts) == 0 {
		t.Fatalf("state = %q facts = %d, want partial with facts (never unchanged)", first.result.State, len(first.result.Facts))
	}
	if first.result.Generation.FreshnessHint != "" {
		t.Fatalf("partial freshness_hint = %q, want empty (never copy stale clean digest)", first.result.Generation.FreshnessHint)
	}
	contract, _ := gcpHostContract(t)
	if _, err := sdk.NewValidator(contract).ValidateResult(first.result); err != nil {
		t.Fatalf("partial result fails SDK validation: %v", err)
	}
	requireSentinelUpdate(t, first.cursor)
	if got := string(first.keys["cursor"]); got != `{"cursor_value":"gcp-cloud-unconfirmed"}` {
		t.Fatalf("cursor = %s, want {\"cursor_value\":\"gcp-cloud-unconfirmed\"}", got)
	}
	requireSentinelStderr(t, first.stderr)

	// A second consecutive partial receiving the stored sentinel stays partial
	// and never reports unchanged.
	repeatCfg := partialConfig()
	repeatCfg[scopecursor.HostConfigKey] = hostApplyCursor(nil, first.cursor)
	repeat := runCursorClaim(t, cursorClaim(2), repeatCfg)
	if repeat.result.State != sdk.ResultPartial || len(repeat.result.Facts) == 0 {
		t.Fatalf("repeat partial state = %q facts = %d, want partial with facts", repeat.result.State, len(repeat.result.Facts))
	}
	if repeat.result.Generation.FreshnessHint != "" {
		t.Fatalf("repeat partial freshness_hint = %q, want empty", repeat.result.Generation.FreshnessHint)
	}
	requireSentinelUpdate(t, repeat.cursor)
	requireSentinelStderr(t, repeat.stderr)
}

// TestHostCursorDegradedCompleteEmitsSentinel proves a complete-state result
// carrying any degradation (in-band warning fact, warning/failure status,
// partial flag, partial state, or empty digest) clears freshness_hint and
// emits the explicit unconfirmed sentinel advance instead of holding.
func TestHostCursorDegradedCompleteEmitsSentinel(t *testing.T) {
	t.Parallel()

	digest := "gcp:" + strings.Repeat("a", 64)
	cursor := hostCursor{found: true, state: scopecursor.State{
		CursorValue: digest,
		Metadata:    scopecursor.NewMetadata("fp", cursorDigestVersion, time.Now().UTC(), nil),
	}}
	resource := sdk.Fact{Kind: gcpcloud.GCPCloudResourceFactKind, StableKey: "r1"}
	gen := sdk.Generation{ID: "gen-2", FreshnessHint: digest}
	cases := map[string]sdk.Result{
		"failed service warning fact": {State: sdk.ResultComplete, Generation: gen, Facts: []sdk.Fact{resource, {Kind: gcpcloud.GCPCollectionWarningFactKind, StableKey: "w1"}}},
		"warning status":              {State: sdk.ResultComplete, Generation: gen, Facts: []sdk.Fact{resource}, Statuses: []sdk.Status{{Class: sdk.StatusWarning, WarningCount: 1}}},
		"failure status":              {State: sdk.ResultComplete, Generation: gen, Facts: []sdk.Fact{resource}, Statuses: []sdk.Status{{Class: sdk.StatusFailure, FailureClass: "service-forbidden"}}},
		"partial flag":                {State: sdk.ResultComplete, Generation: gen, Facts: []sdk.Fact{resource}, Statuses: []sdk.Status{{Class: sdk.StatusProgress, Partial: true}}},
		"partial state":               {State: sdk.ResultPartial, Generation: gen, Facts: []sdk.Fact{resource}, Statuses: []sdk.Status{{Class: sdk.StatusWarning, Partial: true}}},
		"empty digest":                {State: sdk.ResultComplete, Generation: gen},
	}
	for name, result := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			outcome := digest
			if name == "empty digest" {
				outcome = ""
			}
			var stderr bytes.Buffer
			got, update := applyHostCursor(context.Background(), result, outcome, cursor, "fp", time.Now().UTC(), cursorTestLogger(&stderr))
			if got.State != result.State || len(got.Facts) != len(result.Facts) {
				t.Fatalf("result = %q/%d facts, want full %q/%d", got.State, len(got.Facts), result.State, len(result.Facts))
			}
			if got.Generation.FreshnessHint != "" {
				t.Fatalf("freshness_hint = %q, want empty (stale clean digest must not be copied)", got.Generation.FreshnessHint)
			}
			requireSentinelUpdate(t, update)
			raw, err := scopecursor.MarshalResult(got, update)
			if err != nil {
				t.Fatalf("MarshalResult error = %v", err)
			}
			keys := map[string]json.RawMessage{}
			if err := json.Unmarshal(raw, &keys); err != nil {
				t.Fatalf("json.Unmarshal error = %v", err)
			}
			if wire := string(keys["cursor"]); wire != `{"cursor_value":"gcp-cloud-unconfirmed"}` {
				t.Fatalf("wire cursor = %s, want {\"cursor_value\":\"gcp-cloud-unconfirmed\"}", wire)
			}
			requireSentinelStderr(t, stderr.String())
		})
	}
}

// TestHostCursorSentinelNeverMatchesUnchanged proves a stored unconfirmed
// sentinel can never match any subsequent claim as unchanged, even with
// forged guard metadata, a contrived matching digest, or another degraded run.
func TestHostCursorSentinelNeverMatchesUnchanged(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	digest := "gcp:" + strings.Repeat("b", 64)
	resource := sdk.Fact{Kind: gcpcloud.GCPCloudResourceFactKind, StableKey: "r1"}
	clean := sdk.Result{State: sdk.ResultComplete, Claim: cursorClaim(1), Generation: sdk.Generation{ID: "g1", FreshnessHint: digest}, Facts: []sdk.Fact{resource}}
	degraded := sdk.Result{State: sdk.ResultComplete, Claim: cursorClaim(2), Generation: sdk.Generation{ID: "g2", FreshnessHint: digest}, Facts: []sdk.Fact{resource}, Statuses: []sdk.Status{{Class: sdk.StatusWarning, WarningCount: 1}}}

	sentinelStates := map[string]scopecursor.State{
		"empty metadata": {CursorValue: cursorUnconfirmedSentinel},
		"forged guards": {
			CursorValue: cursorUnconfirmedSentinel,
			Metadata:    scopecursor.NewMetadata("fp", cursorDigestVersion, now, nil),
		},
	}
	for name, state := range sentinelStates {
		t.Run("clean after sentinel/"+name, func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer
			got, update := applyHostCursor(context.Background(), clean, digest, hostCursor{found: true, state: state}, "fp", now, cursorTestLogger(&stderr))
			if got.State != sdk.ResultComplete || len(got.Facts) != 1 {
				t.Fatalf("state = %q facts = %d, want full complete", got.State, len(got.Facts))
			}
			if update == nil || update.Hold || update.CursorValue != digest {
				t.Fatalf("update = %+v, want advance to %q", update, digest)
			}
			if !strings.Contains(stderr.String(), decisionLine(scopecursor.DecisionMiss)) ||
				!strings.Contains(stderr.String(), `"reason":"other"`) {
				t.Fatalf("stderr = %q, want miss with normalized reason other", stderr.String())
			}
		})
		t.Run("contrived matching digest/"+name, func(t *testing.T) {
			t.Parallel()
			got, _ := applyHostCursor(context.Background(), clean, cursorUnconfirmedSentinel, hostCursor{found: true, state: state}, "fp", now, nil)
			if got.State == sdk.ResultUnchanged {
				t.Fatal("stored sentinel matched as unchanged on contrived digest")
			}
		})
		t.Run("degraded after sentinel/"+name, func(t *testing.T) {
			t.Parallel()
			got, update := applyHostCursor(context.Background(), degraded, digest, hostCursor{found: true, state: state}, "fp", now, nil)
			if got.State == sdk.ResultUnchanged || got.Generation.FreshnessHint != "" {
				t.Fatalf("degraded after sentinel = %q hint=%q, want degraded with empty hint", got.State, got.Generation.FreshnessHint)
			}
			requireSentinelUpdate(t, update)
		})
	}
	if _, done := unchangedOutcome(cursorClaim(3), cursorUnconfirmedSentinel, cursorUnconfirmedSentinel); done {
		t.Fatal("unchangedOutcome matched the unconfirmed sentinel")
	}
}

// TestHostCursorCleanDegradedCleanRecoveryRegression proves the arbiter
// accuracy invariant: clean(A) -> degraded/partial(B) -> clean(A) must commit
// A in full on Claim 3 and never emit ResultUnchanged (which would strand the
// host's active generation on degraded B when Hold() left digest(A) stored).
func TestHostCursorCleanDegradedCleanRecoveryRegression(t *testing.T) {
	t.Parallel()

	t.Run("clean A -> partial B -> clean A", func(t *testing.T) {
		t.Parallel()
		// Claim 1: clean(A) commits and advances the host cursor to digest(A).
		claim1 := runCursorClaim(t, cursorClaim(0), cursorConfig("../../testdata/complete.json", nil))
		requireFullEmit(t, claim1, scopecursor.DecisionMiss)
		stored := hostApplyCursor(nil, claim1.cursor)

		// Claim 2: partial(B) truncates under a tight page budget, commits B,
		// omits freshness_hint, and overwrites the host cursor with the sentinel.
		partialCfg := map[string]any{
			"source":                  map[string]any{"input": "../../testdata/complete.json"},
			"limits":                  map[string]any{"claimTimeoutSeconds": 60.0, "maxPageBytes": 4500.0},
			scopecursor.HostConfigKey: stored,
		}
		claim2 := runCursorClaim(t, cursorClaim(1), partialCfg)
		if claim2.result.State != sdk.ResultPartial || len(claim2.result.Facts) == 0 {
			t.Fatalf("claim 2 state = %q facts = %d, want partial with facts", claim2.result.State, len(claim2.result.Facts))
		}
		stored = hostApplyCursor(stored, claim2.cursor)

		// Claim 3: clean(A) recovers; it must commit A in full, never unchanged.
		claim3 := runCursorClaim(t, cursorClaim(2), cursorConfig("../../testdata/complete.json", map[string]any{
			scopecursor.HostConfigKey: stored,
		}))
		if claim3.result.State == sdk.ResultUnchanged {
			t.Fatal("claim 3 wrongly emitted ResultUnchanged after partial claim 2 (stale cursor)")
		}
		requireFullEmit(t, claim3, scopecursor.DecisionMiss)
		if len(claim3.result.Facts) != len(claim1.result.Facts) {
			t.Fatalf("claim 3 facts = %d, want full %d", len(claim3.result.Facts), len(claim1.result.Facts))
		}
		if claim3.cursor.CursorValue != claim1.cursor.CursorValue {
			t.Fatalf("claim 3 cursor = %q, want clean digest %q", claim3.cursor.CursorValue, claim1.cursor.CursorValue)
		}
		if !strings.Contains(claim3.stderr, `"reason":"other"`) {
			t.Fatalf("claim 3 stderr = %q, want miss with normalized reason other", claim3.stderr)
		}
		if claim2.result.Generation.FreshnessHint != "" {
			t.Fatalf("claim 2 freshness_hint = %q, want empty", claim2.result.Generation.FreshnessHint)
		}
		requireSentinelUpdate(t, claim2.cursor)
	})

	t.Run("clean A -> degraded complete B -> clean A", func(t *testing.T) {
		t.Parallel()
		now := time.Now().UTC()
		digestA := "gcp:" + strings.Repeat("c", 64)
		resource := sdk.Fact{Kind: gcpcloud.GCPCloudResourceFactKind, StableKey: "r1"}
		cleanA := sdk.Result{
			State:      sdk.ResultComplete,
			Claim:      cursorClaim(0),
			Generation: sdk.Generation{ID: "gen-a", FreshnessHint: digestA},
			Facts:      []sdk.Fact{resource},
		}
		degradedCases := map[string]sdk.Result{
			"warning fact":   {State: sdk.ResultComplete, Claim: cursorClaim(1), Generation: sdk.Generation{ID: "gen-b", FreshnessHint: digestA}, Facts: []sdk.Fact{resource, {Kind: gcpcloud.GCPCollectionWarningFactKind, StableKey: "w1"}}},
			"warning status": {State: sdk.ResultComplete, Claim: cursorClaim(1), Generation: sdk.Generation{ID: "gen-b", FreshnessHint: digestA}, Facts: []sdk.Fact{resource}, Statuses: []sdk.Status{{Class: sdk.StatusWarning, WarningCount: 1}}},
			"failure status": {State: sdk.ResultComplete, Claim: cursorClaim(1), Generation: sdk.Generation{ID: "gen-b", FreshnessHint: digestA}, Facts: []sdk.Fact{resource}, Statuses: []sdk.Status{{Class: sdk.StatusFailure, FailureClass: "service-forbidden"}}},
		}
		for name, degradedB := range degradedCases {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				// Claim 1: clean(A).
				got1, upd1 := applyHostCursor(context.Background(), cleanA, digestA, hostCursor{}, "fp", now, nil)
				if got1.State != sdk.ResultComplete || upd1 == nil || upd1.CursorValue != digestA {
					t.Fatalf("claim 1 = %q/%+v, want complete advancing to %q", got1.State, upd1, digestA)
				}
				state := scopecursor.State{CursorValue: upd1.CursorValue, Metadata: upd1.Metadata}

				// Claim 2: degraded complete(B) commits and advances to sentinel.
				got2, upd2 := applyHostCursor(context.Background(), degradedB, digestA, hostCursor{found: true, state: state}, "fp", now.Add(time.Minute), nil)
				if upd2 != nil && !upd2.Hold {
					state = scopecursor.State{CursorValue: upd2.CursorValue, Metadata: upd2.Metadata}
				}

				// Claim 3: clean(A) must commit in full, never ResultUnchanged.
				var stderr bytes.Buffer
				got3, upd3 := applyHostCursor(context.Background(), cleanA, digestA, hostCursor{found: true, state: state}, "fp", now.Add(2*time.Minute), cursorTestLogger(&stderr))
				if got3.State != sdk.ResultComplete || len(got3.Facts) != len(cleanA.Facts) {
					t.Fatalf("claim 3 = %q/%d facts, want full complete (not unchanged)", got3.State, len(got3.Facts))
				}
				if upd3 == nil || upd3.Hold || upd3.CursorValue != digestA {
					t.Fatalf("claim 3 update = %+v, want clean advance to %q", upd3, digestA)
				}
				if !strings.Contains(stderr.String(), `"reason":"other"`) {
					t.Fatalf("claim 3 stderr = %q, want miss with normalized reason other", stderr.String())
				}
				if got2.Generation.FreshnessHint != "" {
					t.Fatalf("claim 2 freshness_hint = %q, want empty", got2.Generation.FreshnessHint)
				}
				requireSentinelUpdate(t, upd2)
			})
		}
	})
}

// TestHostCursorNeverOnRetryableOrTerminal proves retryable and terminal
// results carry no cursor, both at the decision and end to end where the
// collection itself turns terminal under a valid cursor.
func TestHostCursorNeverOnRetryableOrTerminal(t *testing.T) {
	t.Parallel()

	cursor := hostCursor{found: true, state: scopecursor.State{CursorValue: "gcp:x", Metadata: scopecursor.NewMetadata("fp", cursorDigestVersion, time.Now().UTC(), nil)}}
	for _, state := range []sdk.ResultState{sdk.ResultRetryable, sdk.ResultTerminal} {
		if _, update := applyHostCursor(context.Background(), sdk.Result{State: state}, "gcp:x", cursor, "fp", time.Now().UTC(), nil); update != nil {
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
