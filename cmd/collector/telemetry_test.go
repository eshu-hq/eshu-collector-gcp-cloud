// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/oauth2"
)

const (
	testTraceparent = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	testTraceID     = "4bf92f3577b34da6a3ce929d0e0e4736"
)

// TestFileClaimEmitsResultTelemetry proves the offline file path returns
// live eshu_dp_gcp_cloud_* deltas in Result.Telemetry after a claim.
func TestFileClaimEmitsResultTelemetry(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if err := run([]string{"--input", "../../testdata/complete.json"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	result := decodeStdoutResult(t, stdout.Bytes())
	if result.Telemetry == nil {
		t.Fatal("Result.Telemetry = nil, want eshu_dp_gcp_cloud_* deltas")
	}
	names := map[string]bool{}
	for _, counter := range result.Telemetry.Counters {
		names[counter.Name] = true
		if !strings.HasPrefix(counter.Name, "eshu_dp_gcp_cloud_") {
			t.Fatalf("counter %q lacks the eshu_dp_gcp_cloud_ prefix", counter.Name)
		}
	}
	for _, want := range []string{
		"eshu_dp_gcp_cloud_claims_total",
		"eshu_dp_gcp_cloud_pages_total",
		"eshu_dp_gcp_cloud_facts_emitted_total",
		"eshu_dp_gcp_cloud_attribute_extractions_total",
	} {
		if !names[want] {
			t.Fatalf("telemetry missing %q, got %v", want, names)
		}
	}
	foundHistogram := false
	for _, histogram := range result.Telemetry.Histograms {
		if histogram.Name == "eshu_dp_gcp_cloud_freshness_lag_seconds" {
			foundHistogram = true
		}
	}
	if !foundHistogram {
		t.Fatalf("telemetry missing freshness histogram, got %+v", result.Telemetry.Histograms)
	}
}

// TestStdioTraceContextJoinsHostTrace proves a host traceparent on the
// request joins the claim trace and correlates the stderr scope log.
func TestStdioTraceContextJoinsHostTrace(t *testing.T) {
	t.Parallel()

	request := sdkRequest{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           sdk.Claim{Scope: sdk.Scope{ID: "gcp:project:my-project:mixed:resource:global", Kind: "account"}},
		Config:          map[string]any{"source": map[string]any{"input": "../../testdata/complete.json"}},
		TraceContext:    &sdk.TraceContext{Traceparent: testTraceparent},
	}
	var stdin bytes.Buffer
	if err := json.NewEncoder(&stdin).Encode(request); err != nil {
		t.Fatalf("json.Encode(request) error = %v", err)
	}
	var stdout, stderr bytes.Buffer
	if err := run([]string{"--sdk-stdio"}, &stdin, &stdout, &stderr); err != nil {
		t.Fatalf("run(--sdk-stdio) error = %v", err)
	}
	result := decodeStdoutResult(t, stdout.Bytes())
	if result.Telemetry == nil || len(result.Telemetry.Counters) == 0 {
		t.Fatal("stdio claim produced no Result.Telemetry counters")
	}
	logLine := scopeLogLine(t, stderr.String())
	if logLine["trace_id"] != testTraceID {
		t.Fatalf("scope log trace_id = %v, want host trace %q (line %v)", logLine["trace_id"], testTraceID, logLine)
	}
}

// TestBootstrapEnvTraceFallback proves TRACEPARENT env extraction when the
// request carries no TraceContext.
func TestBootstrapEnvTraceFallback(t *testing.T) {
	t.Setenv("TRACEPARENT", testTraceparent)

	var stderr bytes.Buffer
	tel, err := bootstrapClaimTelemetry(context.Background(), sdk.Request{}, &stderr)
	if err != nil {
		t.Fatalf("bootstrapClaimTelemetry() error = %v", err)
	}
	defer tel.shutdown()
	sc := trace.SpanContextFromContext(tel.context())
	if sc.TraceID().String() != testTraceID {
		t.Fatalf("env fallback trace = %q, want %q", sc.TraceID().String(), testTraceID)
	}
	if tel.sourceMetrics() == nil || tel.logger() == nil {
		t.Fatal("bootstrap left metrics or logger nil")
	}
}

// TestScopeLogIsCanonicalJSONOnStderr proves Source.Logger emits the
// canonical JSON schema to stderr while stdout stays one pure Result.
func TestScopeLogIsCanonicalJSONOnStderr(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	if err := run([]string{"--input", "../../testdata/complete.json"}, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	_ = decodeStdoutResult(t, stdout.Bytes())
	logLine := scopeLogLine(t, stderr.String())
	for _, key := range []string{"timestamp", "severity_text", "message", "service_name", "component", "runtime_role"} {
		if _, ok := logLine[key]; !ok {
			t.Fatalf("scope log missing canonical key %q: %v", key, logLine)
		}
	}
	if logLine["service_name"] != "eshu-collector-gcp-cloud" {
		t.Fatalf("service_name = %v, want eshu-collector-gcp-cloud", logLine["service_name"])
	}
	if strings.Contains(stdout.String(), "gcp collector scope collected") {
		t.Fatal("stdout carries log text, want pure Result JSON only")
	}
}

// TestNilTelemetryIsSafe proves direct collect-helper calls without a
// bootstrapped claim keep working (nil metrics/logger, no-op spans).
func TestNilTelemetryIsSafe(t *testing.T) {
	t.Parallel()

	var tel *claimTelemetry
	if tel.sourceMetrics() != nil || tel.logger() != nil {
		t.Fatal("nil telemetry must disable metrics and logging")
	}
	ctx, end := tel.startSpan(context.Background(), "gcp_cloud.collect")
	end()
	if telemetryFromContext(ctx) != nil {
		t.Fatal("background context must carry no telemetry")
	}
	result := sdk.Result{}
	tel.attach(&result)
	tel.shutdown()
	if result.Telemetry != nil {
		t.Fatal("nil telemetry attached a snapshot")
	}
}

func decodeStdoutResult(t *testing.T, raw []byte) sdk.Result {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var result sdk.Result
	if err := decoder.Decode(&result); err != nil {
		t.Fatalf("stdout is not one Result JSON document: %v\n%s", err, raw)
	}
	if decoder.More() {
		t.Fatalf("stdout carries trailing data after the Result: %s", raw)
	}
	return result
}

func scopeLogLine(t *testing.T, stderr string) map[string]any {
	t.Helper()
	for _, line := range strings.Split(stderr, "\n") {
		if !strings.Contains(line, "gcp collector scope collected") {
			continue
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(line), &parsed); err != nil {
			t.Fatalf("scope log line is not JSON: %v\n%s", err, line)
		}
		return parsed
	}
	t.Fatalf("stderr missing scope collected log:\n%s", stderr)
	return nil
}

// TestLiveClaimSpansAndTelemetry exercises the live claim path end to end
// against a fake CAI/Resource Manager server with a bootstrapped claim
// telemetry: span hierarchy and W3C parentage via SpanRecorder (read
// before shutdown — an InMemoryExporter would clear on Shutdown), all
// eight eshu_dp_gcp_cloud_* metrics in Result.Telemetry including the
// production-wired api_calls counter, and the canonical scope log joined
// to the host trace. Not parallel: it substitutes newADCLiveClient.
func TestLiveClaimSpansAndTelemetry(t *testing.T) {
	page1, err := os.ReadFile("../../gcpruntime/testdata/assets_list_page1.json")
	if err != nil {
		t.Fatal(err)
	}
	page2, err := os.ReadFile("../../gcpruntime/testdata/assets_list_page2.json")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/projects/my-project/assets", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("pageToken") == "" {
			_, _ = w.Write(page1)
			return
		}
		_, _ = w.Write(page2)
	})
	mux.HandleFunc("/v3/tagBindings", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	original := newADCLiveClient
	newADCLiveClient = func(_ context.Context, credentialRef, _ string) (gcpruntime.LiveClient, error) {
		return gcpruntime.LiveClient{
			CredentialRef:           credentialRef,
			TokenSource:             oauth2.StaticTokenSource(&oauth2.Token{AccessToken: "test-token", TokenType: "Bearer"}),
			HTTPClient:              server.Client(),
			Endpoint:                server.URL,
			ResourceManagerEndpoint: server.URL,
			MaxAttempts:             1,
		}, nil
	}
	defer func() { newADCLiveClient = original }()

	config := hostActivationConfig()
	config["scopes"] = []any{map[string]any{
		"parent_scope_kind":   "project",
		"parent_scope_id":     "my-project",
		"credential_ref":      "gcp-readonly-sa",
		"direct_tags_enabled": true,
	}}
	stdin := hostActivationRequest(config)
	plan, err := parseSDKStdio(&stdin)
	if err != nil {
		t.Fatalf("parseSDKStdio: %v", err)
	}

	var stderr bytes.Buffer
	tel, err := bootstrapClaimTelemetry(context.Background(),
		sdk.Request{TraceContext: &sdk.TraceContext{Traceparent: testTraceparent}}, &stderr)
	if err != nil {
		t.Fatalf("bootstrapClaimTelemetry: %v", err)
	}
	defer tel.shutdown()
	recorder := tracetest.NewSpanRecorder()
	tel.rt.TracerProvider.RegisterSpanProcessor(recorder)

	collectCtx, cancel := context.WithTimeout(tel.context(), 30*time.Second)
	defer cancel()
	lookup := func(string) (string, bool) { return "material", true }
	result, _, err := collectLivePlanWithTelemetry(collectCtx, plan, lookup, tel)
	if err != nil {
		t.Fatalf("collectLivePlanWithTelemetry: %v", err)
	}
	if result.State == sdk.ResultTerminal || len(result.Facts) == 0 {
		t.Fatalf("live result state=%q facts=%d, want collected evidence", result.State, len(result.Facts))
	}

	// Spans: exactly one collect root joined to the host trace and one
	// scope_scan child for the single scope.
	ended := recorder.Ended()
	collectSpanID := ""
	for _, span := range ended {
		if span.Name() == "gcp_cloud.collect" {
			collectSpanID = span.SpanContext().SpanID().String()
			if got := span.SpanContext().TraceID().String(); got != testTraceID {
				t.Fatalf("collect trace_id = %q, want host trace %q", got, testTraceID)
			}
			if got := span.Parent().SpanID().String(); got != "00f067aa0ba902b7" {
				t.Fatalf("collect parent span_id = %q, want host parent 00f067aa0ba902b7", got)
			}
		}
	}
	collects, scans := 0, 0
	for _, span := range ended {
		switch span.Name() {
		case "gcp_cloud.collect":
			collects++
		case "gcp_cloud.scope_scan":
			scans++
			if got := span.SpanContext().TraceID().String(); got != testTraceID {
				t.Fatalf("scope_scan trace_id = %q, want %q", got, testTraceID)
			}
			if got := span.Parent().SpanID().String(); got != collectSpanID {
				t.Fatalf("scope_scan parent = %q, want collect span %q", got, collectSpanID)
			}
		default:
			t.Fatalf("unexpected span %q", span.Name())
		}
	}
	if collects != 1 || scans != 1 {
		t.Fatalf("spans collect=%d scope_scan=%d, want 1 and 1", collects, scans)
	}

	// All eight metrics round-trip into Result.Telemetry.
	tel.attach(&result)
	if result.Telemetry == nil {
		t.Fatal("Result.Telemetry = nil after live claim")
	}
	names := map[string]bool{}
	apiOK, apiTagDenied := 0.0, false
	for _, counter := range result.Telemetry.Counters {
		names[counter.Name] = true
		if counter.Name == "eshu_dp_gcp_cloud_api_calls_total" {
			if counter.Labels["operation"] == "assets.list" && counter.Labels["status_class"] == "ok" {
				apiOK += counter.Value
			}
			if counter.Labels["operation"] == "tagBindings.list" && counter.Labels["status_class"] == "4xx" {
				apiTagDenied = true
			}
		}
	}
	for _, want := range []string{
		"eshu_dp_gcp_cloud_claims_total",
		"eshu_dp_gcp_cloud_api_calls_total",
		"eshu_dp_gcp_cloud_pages_total",
		"eshu_dp_gcp_cloud_page_token_resumes_total",
		"eshu_dp_gcp_cloud_facts_emitted_total",
		"eshu_dp_gcp_cloud_warnings_total",
		"eshu_dp_gcp_cloud_attribute_extractions_total",
	} {
		if !names[want] {
			t.Fatalf("live telemetry missing %q, got %v", want, names)
		}
	}
	if apiOK != 2 {
		t.Fatalf("assets.list ok api calls = %v, want 2 (two pages)", apiOK)
	}
	if !apiTagDenied {
		t.Fatal("live telemetry missing tagBindings.list 4xx api call")
	}
	foundHistogram := false
	for _, histogram := range result.Telemetry.Histograms {
		if histogram.Name == "eshu_dp_gcp_cloud_freshness_lag_seconds" {
			foundHistogram = true
		}
	}
	if !foundHistogram {
		t.Fatal("live telemetry missing freshness histogram (eighth metric)")
	}

	// Canonical scope log on stderr joins the host trace.
	logLine := scopeLogLine(t, stderr.String())
	if logLine["trace_id"] != testTraceID {
		t.Fatalf("live scope log trace_id = %v, want %q", logLine["trace_id"], testTraceID)
	}
}

// TestDrainLiveSnapshotsEmitsOneScopeSpanPerScope pins the phantom-span
// fix: N scopes produce exactly N gcp_cloud.scope_scan spans, not N+1.
func TestDrainLiveSnapshotsEmitsOneScopeSpanPerScope(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	tel, err := bootstrapClaimTelemetry(context.Background(), sdk.Request{}, &stderr)
	if err != nil {
		t.Fatalf("bootstrapClaimTelemetry: %v", err)
	}
	defer tel.shutdown()
	recorder := tracetest.NewSpanRecorder()
	tel.rt.TracerProvider.RegisterSpanProcessor(recorder)

	scopes := []gcpruntime.ScopeConfig{
		drainTestScope("span-a", "sa-span"),
		drainTestScope("span-b", "sa-span"),
	}
	source, _ := drainTestSource(t, scopes, map[string][]gcpcloud.AssetsListPage{
		"span-a": {drainTestPage(t, "assets_list_iam_policy.json")},
		"span-b": {drainTestPage(t, "assets_list_dns_record.json")},
	})
	source.Metrics = tel.sourceMetrics()
	source.Logger = tel.logger()

	ctx, endCollect := tel.startSpan(tel.context(), "gcp_cloud.collect")
	merged, reason, err := drainLiveSnapshots(ctx, source, drainLimits(5000))
	endCollect()
	if err != nil || reason != "" || len(merged.Envelopes) == 0 {
		t.Fatalf("drainLiveSnapshots: err=%v reason=%q envelopes=%d", err, reason, len(merged.Envelopes))
	}
	collects, scans := 0, 0
	for _, span := range recorder.Ended() {
		switch span.Name() {
		case "gcp_cloud.collect":
			collects++
		case "gcp_cloud.scope_scan":
			scans++
		}
	}
	if collects != 1 || scans != len(scopes) {
		t.Fatalf("spans collect=%d scope_scan=%d, want 1 and %d (no phantom)", collects, scans, len(scopes))
	}
}

// TestLiveStdioRejectsHostileAssetTypeFamilyWithoutLeaking proves an
// unbounded or hostile asset_type_family fails closed at parse time and
// never reaches stderr logs, health output, or error text.
func TestLiveStdioRejectsHostileAssetTypeFamilyWithoutLeaking(t *testing.T) {
	t.Parallel()

	for _, hostile := range []string{"projects/secret-123/evil", "my-secret-project-123"} {
		t.Run(hostile, func(t *testing.T) {
			t.Parallel()
			config := hostActivationConfig()
			config["scopes"] = []any{map[string]any{
				"parent_scope_kind": "project",
				"parent_scope_id":   "my-project",
				"credential_ref":    "gcp-readonly-sa",
				"asset_type_family": hostile,
			}}
			stdin := hostActivationRequest(config)
			if _, err := parseSDKStdio(&stdin); err == nil || !strings.Contains(err.Error(), "asset_type_family") {
				t.Fatalf("parseSDKStdio(asset_type_family=%q) error = %v, want asset_type_family rejection", hostile, err)
			}
			stdin = hostActivationRequest(config)
			var stdout, stderr bytes.Buffer
			err := run([]string{"--sdk-stdio"}, &stdin, &stdout, &stderr)
			if err == nil || !strings.Contains(err.Error(), "asset_type_family") {
				t.Fatalf("run(--sdk-stdio, asset_type_family=%q) error = %v, want asset_type_family rejection", hostile, err)
			}
			if stdout.Len() != 0 {
				t.Fatalf("stdout = %q, want empty on rejected activation", stdout.String())
			}
			for _, leaked := range []string{hostile, "secret-123", "evil"} {
				if strings.Contains(err.Error(), leaked) {
					t.Fatalf("error leaked hostile asset_type_family %q: %v", leaked, err)
				}
				if strings.Contains(stderr.String(), leaked) {
					t.Fatalf("stderr leaked hostile asset_type_family %q:\n%s", leaked, stderr.String())
				}
			}
		})
	}
}
