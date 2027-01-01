// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	collector "github.com/eshu-hq/eshu-collector-gcp-cloud"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/scopecursor"
)

// cursorWire is one decoded stdout document: the SDK result plus the
// optional top-level cursor object and the raw key set, so a test can tell
// an absent cursor from an empty one.
type cursorWire struct {
	result sdk.Result
	cursor *scopecursor.Update
	keys   map[string]json.RawMessage
	stderr string
}

// cursorClaim builds a distinct host claim per call, the production shape:
// every claim carries its own generation, fencing token, and work item.
func cursorClaim(n int) sdk.Claim {
	id := []string{"zero", "one", "two", "three", "four"}[n]
	return sdk.Claim{
		ComponentID:   collector.ComponentID,
		CollectorKind: "gcp",
		SourceSystem:  "gcp",
		InstanceID:    "gcp-cloud-primary",
		ConfigHandle:  "component-config:gcp-cloud",
		Attempt:       1,
		Deadline:      time.Now().UTC().Add(time.Hour),
		Scope:         sdk.Scope{ID: "gcp:project:my-project:mixed:resource:global", Kind: "account"},
		GenerationID:  "generation-" + id,
		SourceRunID:   "run-" + id,
		WorkItemID:    "work-" + id,
		FencingToken:  string(rune('1' + n)),
	}
}

// cursorConfig is a file-mode activation config over input; extra keys are
// merged in at the top level.
func cursorConfig(input string, extra map[string]any) map[string]any {
	config := map[string]any{
		"source": map[string]any{"input": input},
		"limits": map[string]any{"claimTimeoutSeconds": 60.0},
	}
	for key, value := range extra {
		config[key] = value
	}
	return config
}

func runCursorClaim(t *testing.T, claim sdk.Claim, config map[string]any) cursorWire {
	t.Helper()
	return runCursorClaimWithTrace(t, claim, config, nil)
}

func runCursorClaimWithTrace(t *testing.T, claim sdk.Claim, config map[string]any, tc *sdk.TraceContext) cursorWire {
	t.Helper()
	var stdin bytes.Buffer
	request := sdkRequest{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim,
		Config:          config,
		TraceContext:    tc,
	}
	if err := json.NewEncoder(&stdin).Encode(request); err != nil {
		t.Fatalf("json.Encode(request) error = %v", err)
	}
	var stdout, stderr bytes.Buffer
	if err := run([]string{"--sdk-stdio"}, &stdin, &stdout, &stderr); err != nil {
		t.Fatalf("run(--sdk-stdio) error = %v (stderr %q)", err, stderr.String())
	}
	var wire scopecursor.WireResult
	if err := json.Unmarshal(stdout.Bytes(), &wire); err != nil {
		t.Fatalf("json.Unmarshal(wire) error = %v", err)
	}
	keys := map[string]json.RawMessage{}
	if err := json.Unmarshal(stdout.Bytes(), &keys); err != nil {
		t.Fatalf("json.Unmarshal(keys) error = %v", err)
	}
	return cursorWire{result: wire.Result, cursor: wire.Cursor, keys: keys, stderr: stderr.String()}
}

// hostCursorFrom turns an emitted cursor update into the state the host
// would inject on the next claim.
func hostCursorFrom(update *scopecursor.Update) map[string]any {
	metadata := map[string]any{}
	for key, value := range update.Metadata {
		metadata[key] = value
	}
	return map[string]any{
		"cursor_value": update.CursorValue,
		"metadata":     metadata,
		"cas_version":  1.0,
		"updated_at":   time.Now().UTC().Format(time.RFC3339Nano),
	}
}

func cursorDecisionRecords(stderr string) []map[string]any {
	var records []map[string]any
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		if rec["event"] == "scope_cursor" {
			records = append(records, rec)
		}
	}
	return records
}

func requireCursorDecision(t *testing.T, stderr string, decision scopecursor.Decision, wantReason string) map[string]any {
	t.Helper()
	records := cursorDecisionRecords(stderr)
	for _, rec := range records {
		if rec["cursor_decision"] != string(decision) {
			continue
		}
		gotReason, _ := rec["reason"].(string)
		if gotReason != wantReason {
			t.Fatalf("scope_cursor decision %q reason = %q, want %q (record %v)", decision, gotReason, wantReason, rec)
		}
		return rec
	}
	t.Fatalf("stderr missing scope_cursor record with cursor_decision=%q reason=%q (records %v)\nstderr:\n%s",
		decision, wantReason, records, stderr)
	return nil
}

func requireCanonicalCursorDecision(t *testing.T, stderr string, decision scopecursor.Decision, wantReason, wantTraceID string) map[string]any {
	t.Helper()
	rec := requireCursorDecision(t, stderr, decision, wantReason)
	if rec["severity_text"] != "INFO" {
		t.Fatalf("scope_cursor severity_text = %v, want INFO (record %v)", rec["severity_text"], rec)
	}
	if rec["service_name"] != "eshu-collector-gcp-cloud" {
		t.Fatalf("scope_cursor service_name = %v, want eshu-collector-gcp-cloud (record %v)", rec["service_name"], rec)
	}
	if wantTraceID != "" {
		if rec["trace_id"] != wantTraceID {
			t.Fatalf("scope_cursor trace_id = %v, want %q (record %v)", rec["trace_id"], wantTraceID, rec)
		}
		if spanID, _ := rec["span_id"].(string); spanID == "" {
			t.Fatalf("scope_cursor span_id = %v, want non-empty (record %v)", rec["span_id"], rec)
		}
	}
	return rec
}

func requireFullEmit(t *testing.T, wire cursorWire, decision scopecursor.Decision) {
	t.Helper()
	requireFullEmitWithReason(t, wire, decision, "", "")
}

func requireFullEmitWithReason(t *testing.T, wire cursorWire, decision scopecursor.Decision, wantReason, wantTraceID string) {
	t.Helper()
	if wire.result.State != sdk.ResultComplete || len(wire.result.Facts) == 0 {
		t.Fatalf("state = %q facts = %d, want complete with facts", wire.result.State, len(wire.result.Facts))
	}
	if wire.cursor == nil || wire.cursor.Hold || wire.cursor.CursorValue != wire.result.Generation.FreshnessHint {
		t.Fatalf("cursor = %+v, want advance to digest %q", wire.cursor, wire.result.Generation.FreshnessHint)
	}
	requireCanonicalCursorDecision(t, wire.stderr, decision, wantReason, wantTraceID)
}

// TestHostCursorFirstClaimAdvances proves a claim without a host cursor
// emits every fact plus a cursor whose value is the evidence digest and
// whose metadata carries all three guard fields.
func TestHostCursorFirstClaimAdvances(t *testing.T) {
	t.Parallel()

	wire := runCursorClaim(t, cursorClaim(0), cursorConfig("../../testdata/complete.json", nil))
	requireFullEmit(t, wire, scopecursor.DecisionMiss)
	if !strings.HasPrefix(wire.cursor.CursorValue, "gcp:") {
		t.Fatalf("cursor_value = %q, want the gcp content digest", wire.cursor.CursorValue)
	}
	meta := wire.cursor.Metadata
	if len(meta[scopecursor.MetaConfigFingerprint]) != 64 {
		t.Fatalf("config_fingerprint = %q, want 64 hex chars", meta[scopecursor.MetaConfigFingerprint])
	}
	if meta[scopecursor.MetaDigestVersion] != cursorDigestVersion {
		t.Fatalf("digest_version = %q, want %q", meta[scopecursor.MetaDigestVersion], cursorDigestVersion)
	}
	fullAt, err := time.Parse(time.RFC3339, meta[scopecursor.MetaFullAt])
	if err != nil || time.Since(fullAt) > time.Minute {
		t.Fatalf("full_at = %q (%v), want a fresh RFC3339 timestamp", meta[scopecursor.MetaFullAt], err)
	}
}

// TestHostCursorSecondClaimUnchanged proves a second clean claim under a
// different generation, fencing token, and work item reports unchanged
// with zero facts, a progress status, and the cursor preserved (full_at
// kept), and moves no health success signal.
func TestHostCursorSecondClaimUnchanged(t *testing.T) {
	t.Parallel()

	first := runCursorClaim(t, cursorClaim(0), cursorConfig("../../testdata/complete.json", nil))
	requireFullEmit(t, first, scopecursor.DecisionMiss)
	second := runCursorClaim(t, cursorClaim(1), cursorConfig("../../testdata/complete.json", map[string]any{
		scopecursor.HostConfigKey: hostCursorFrom(first.cursor),
	}))
	if second.result.State != sdk.ResultUnchanged || len(second.result.Facts) != 0 {
		t.Fatalf("state = %q facts = %d, want unchanged with 0 facts", second.result.State, len(second.result.Facts))
	}
	if len(second.result.Statuses) != 1 || second.result.Statuses[0].Class != sdk.StatusProgress || second.result.Statuses[0].FactCount != 0 {
		t.Fatalf("statuses = %+v, want one progress status with fact_count 0", second.result.Statuses)
	}
	if _, err := sdk.NewValidator(sdk.Contract{}).ValidateResult(second.result); err != nil {
		t.Fatalf("unchanged result fails SDK validation: %v", err)
	}
	if second.cursor == nil || second.cursor.CursorValue != first.cursor.CursorValue {
		t.Fatalf("cursor = %+v, want preserved value %q", second.cursor, first.cursor.CursorValue)
	}
	for key, want := range first.cursor.Metadata {
		if got := second.cursor.Metadata[key]; got != want {
			t.Fatalf("metadata[%s] = %q, want preserved %q", key, got, want)
		}
	}
	requireCanonicalCursorDecision(t, second.stderr, scopecursor.DecisionUnchanged, "", "")
	if _, present := stderrHealth(t, second.stderr)["last_success_at"]; present {
		t.Fatal("cursor-unchanged claim advanced last_success_at")
	}
}

// TestHostCursorGuardsForceFullEmit proves each guard independently forces
// a full emit: a changed config fingerprint, a changed digest version, and
// a full_at at least 24h old. A fresh full_at with matching guards is the
// control that stays unchanged.
func TestHostCursorGuardsForceFullEmit(t *testing.T) {
	t.Parallel()

	first := runCursorClaim(t, cursorClaim(0), cursorConfig("../../testdata/complete.json", nil))
	cases := []struct {
		name     string
		mutate   func(map[string]string)
		decision scopecursor.Decision
		reason   string
	}{
		{"config fingerprint changed", func(m map[string]string) { m[scopecursor.MetaConfigFingerprint] = strings.Repeat("0", 64) }, scopecursor.DecisionMiss, "other"},
		{"digest version changed", func(m map[string]string) { m[scopecursor.MetaDigestVersion] = "gcp-cloud-cursor-v0" }, scopecursor.DecisionMiss, "other"},
		{"guards missing", func(m map[string]string) { delete(m, scopecursor.MetaConfigFingerprint) }, scopecursor.DecisionMiss, "other"},
		{"full_at 25h old", func(m map[string]string) {
			m[scopecursor.MetaFullAt] = time.Now().UTC().Add(-25 * time.Hour).Format(time.RFC3339)
		}, scopecursor.DecisionBackstopForced, ""},
		{"full_at missing", func(m map[string]string) { delete(m, scopecursor.MetaFullAt) }, scopecursor.DecisionBackstopForced, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			update := *first.cursor
			update.Metadata = map[string]string{}
			for key, value := range first.cursor.Metadata {
				update.Metadata[key] = value
			}
			tc.mutate(update.Metadata)
			wire := runCursorClaimWithTrace(t, cursorClaim(1), cursorConfig("../../testdata/complete.json", map[string]any{
				scopecursor.HostConfigKey: hostCursorFrom(&update),
			}), &sdk.TraceContext{Traceparent: testTraceparent})
			requireFullEmitWithReason(t, wire, tc.decision, tc.reason, testTraceID)
			if got := wire.cursor.Metadata[scopecursor.MetaConfigFingerprint]; got != first.cursor.Metadata[scopecursor.MetaConfigFingerprint] {
				t.Fatalf("advanced config_fingerprint = %q, want the effective %q", got, first.cursor.Metadata[scopecursor.MetaConfigFingerprint])
			}
		})
	}
	t.Run("full_at 1h old stays unchanged", func(t *testing.T) {
		t.Parallel()
		update := *first.cursor
		update.Metadata = map[string]string{}
		for key, value := range first.cursor.Metadata {
			update.Metadata[key] = value
		}
		update.Metadata[scopecursor.MetaFullAt] = time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
		wire := runCursorClaim(t, cursorClaim(1), cursorConfig("../../testdata/complete.json", map[string]any{
			scopecursor.HostConfigKey: hostCursorFrom(&update),
		}))
		if wire.result.State != sdk.ResultUnchanged {
			t.Fatalf("state = %q, want unchanged inside the 24h backstop", wire.result.State)
		}
	})
}

// TestHostCursorConfigChangeForcesFullEmit proves a changed effective
// config (here the source URI, which the content digest does not cover)
// misses the stored fingerprint and re-emits in full.
func TestHostCursorConfigChangeForcesFullEmit(t *testing.T) {
	t.Parallel()

	first := runCursorClaim(t, cursorClaim(0), cursorConfig("../../testdata/complete.json", nil))
	config := cursorConfig("../../testdata/complete.json", map[string]any{scopecursor.HostConfigKey: hostCursorFrom(first.cursor)})
	config["source"] = map[string]any{"input": "../../testdata/complete.json", "sourceURI": "https://example.invalid/source/gcp-cloud-other"}
	wire := runCursorClaimWithTrace(t, cursorClaim(1), config, &sdk.TraceContext{Traceparent: testTraceparent})
	requireFullEmitWithReason(t, wire, scopecursor.DecisionMiss, "other", testTraceID)
	if wire.cursor.Metadata[scopecursor.MetaConfigFingerprint] == first.cursor.Metadata[scopecursor.MetaConfigFingerprint] {
		t.Fatal("source URI change kept the same config_fingerprint")
	}
}

// TestHostCursorAssetChangeForcesFullEmit proves a modified asset and a
// deleted asset each move the digest, so the claim re-emits in full and
// advances the cursor instead of reporting unchanged.
func TestHostCursorAssetChangeForcesFullEmit(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("../../testdata/complete.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var page map[string]any
	if err := json.Unmarshal(raw, &page); err != nil {
		t.Fatalf("decode fixture: %v", err)
	}
	cases := map[string]func(map[string]any){
		"asset changed": func(p map[string]any) {
			asset := p["assets"].([]any)[0].(map[string]any)
			asset["resource"].(map[string]any)["data"].(map[string]any)["status"] = "TERMINATED"
		},
		"asset deleted": func(p map[string]any) { p["assets"] = p["assets"].([]any)[:1] },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "page.json")
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatalf("write page: %v", err)
			}
			first := runCursorClaim(t, cursorClaim(0), cursorConfig(path, nil))
			var copied map[string]any
			if err := json.Unmarshal(raw, &copied); err != nil {
				t.Fatalf("copy page: %v", err)
			}
			mutate(copied)
			changed, err := json.Marshal(copied)
			if err != nil {
				t.Fatalf("encode changed page: %v", err)
			}
			if err := os.WriteFile(path, changed, 0o600); err != nil {
				t.Fatalf("rewrite page: %v", err)
			}
			wire := runCursorClaim(t, cursorClaim(1), cursorConfig(path, map[string]any{scopecursor.HostConfigKey: hostCursorFrom(first.cursor)}))
			requireFullEmit(t, wire, scopecursor.DecisionAdvanced)
			if wire.cursor.CursorValue == first.cursor.CursorValue {
				t.Fatal("changed evidence kept the same cursor_value")
			}
		})
	}
}

// TestHostCursorMalformedFailsOpen proves a malformed or oversized injected
// cursor is ignored with a closed reason and the claim runs a full scan; it
// never fails the run or turns terminal.
func TestHostCursorMalformedFailsOpen(t *testing.T) {
	t.Parallel()

	tooMany := map[string]any{}
	for i := 0; i < scopecursor.MaxMetadataEntries+1; i++ {
		tooMany["k"+string(rune('a'+i))] = "v"
	}
	cases := []struct {
		name   string
		cursor any
		reason string
	}{
		{"not an object", "gcp:abc", scopecursor.InvalidReasonNotObject},
		{"unknown field", map[string]any{"cursor_value": "gcp:abc", "surprise": true}, scopecursor.InvalidReasonDecodeFailed},
		{"wrong typed value", map[string]any{"cursor_value": 42.0}, scopecursor.InvalidReasonDecodeFailed},
		{"oversized value", map[string]any{"cursor_value": strings.Repeat("x", scopecursor.MaxCursorValueBytes+1)}, scopecursor.InvalidReasonBoundsExceeded},
		{"bad timestamp", map[string]any{"cursor_value": "gcp:abc", "updated_at": "yesterday"}, scopecursor.InvalidReasonInvalidTime},
		{"too much metadata", map[string]any{"cursor_value": "gcp:abc", "metadata": tooMany}, scopecursor.InvalidReasonInvalidMetadata},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			wire := runCursorClaim(t, cursorClaim(0), cursorConfig("../../testdata/complete.json", map[string]any{scopecursor.HostConfigKey: tc.cursor}))
			requireFullEmit(t, wire, scopecursor.DecisionMiss)
			requireCanonicalCursorDecision(t, wire.stderr, scopecursor.DecisionIgnoredInvalid, tc.reason, "")
		})
	}
}
