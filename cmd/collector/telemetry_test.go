// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"go.opentelemetry.io/otel/trace"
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
