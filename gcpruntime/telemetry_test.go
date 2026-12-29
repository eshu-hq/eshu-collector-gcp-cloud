// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
)

// TestSourceRecordsTagFactsEmittedTelemetry proves runtime telemetry records the
// tag facts added by label-backed generation output, not only resources and
// warnings.
func TestSourceRecordsTagFactsEmittedTelemetry(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("gcp-runtime-test")
	metrics, err := gcpcloud.NewMetrics(meter)
	if err != nil {
		t.Fatalf("NewMetrics: %v", err)
	}

	scopeCfg := testScope().withDefaults()
	provider := NewFixturePageProvider(map[string][]gcpcloud.AssetsListPage{
		scopeCfg.ScopeID: {
			readFixturePage(t, "assets_list_page1.json"),
			readFixturePage(t, "assets_list_page2.json"),
		},
	})
	src := newSource(t, testConfig(testScope()), provider, nil)
	src.Metrics = metrics

	collected, ok, err := src.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("Next: ok=%v err=%v", ok, err)
	}
	drainFacts(t, collected)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	if got := factsEmittedCount(rm, gcpcloud.GCPTagObservationFactKind); got != 2 {
		t.Fatalf("tag facts_emitted count = %d, want 2", got)
	}
	if got := freshnessLagSum(rm); got != 5 {
		t.Fatalf("freshness lag sum = %v, want 5", got)
	}
}

func factsEmittedCount(rm metricdata.ResourceMetrics, factKind string) int64 {
	var total int64
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metric := range scopeMetrics.Metrics {
			if metric.Name != "eshu_dp_gcp_cloud_facts_emitted_total" {
				continue
			}
			sum, ok := metric.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				if datapointFactKind(dp) == factKind {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func datapointFactKind(dp metricdata.DataPoint[int64]) string {
	for _, attr := range dp.Attributes.ToSlice() {
		if string(attr.Key) == "fact_kind" {
			return attr.Value.AsString()
		}
	}
	return ""
}

func freshnessLagSum(rm metricdata.ResourceMetrics) float64 {
	var total float64
	for _, scopeMetrics := range rm.ScopeMetrics {
		for _, metric := range scopeMetrics.Metrics {
			if metric.Name != "eshu_dp_gcp_cloud_freshness_lag_seconds" {
				continue
			}
			histogram, ok := metric.Data.(metricdata.Histogram[float64])
			if !ok {
				continue
			}
			for _, dp := range histogram.DataPoints {
				total += dp.Sum
			}
		}
	}
	return total
}

// TestLogScopeBoundsHostileAssetTypeFamily proves logScope collapses any
// out-of-vocabulary asset_type_family or content_family to "unknown" and
// never emits raw hostile values to stderr logs.
func TestLogScopeBoundsHostileAssetTypeFamily(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	src := &Source{
		Logger: slog.New(slog.NewJSONHandler(&buf, nil)),
	}
	scopeCfg := testScope().withDefaults()
	scopeCfg.AssetTypeFamily = "projects/secret-123/evil"
	scopeCfg.ContentFamily = "projects/secret-123/bad-content"
	gen := gcpcloud.NewGeneration(gcpcloud.Boundary{
		CollectorInstanceID: "gcp-instance-1",
		ParentScopeKind:     scopeCfg.ParentScopeKind,
		ParentScopeID:       scopeCfg.ParentScopeID,
		AssetTypeFamily:     "mixed",
		ContentFamily:       "resource",
		LocationBucket:      scopeCfg.LocationBucket,
		ScopeID:             scopeCfg.ScopeID,
		GenerationID:        "gen-1",
		FencingToken:        scopeCfg.FencingToken,
	}, testRedactionKey(t))

	src.logScope(context.Background(), scopeCfg, gen)

	raw := buf.String()
	for _, leaked := range []string{"secret-123", "evil", "bad-content"} {
		if strings.Contains(raw, leaked) {
			t.Fatalf("scope log leaked hostile value %q:\n%s", leaked, raw)
		}
	}
	var parsed map[string]any
	if err := json.Unmarshal(buf.Bytes(), &parsed); err != nil {
		t.Fatalf("scope log is not JSON: %v\n%s", err, raw)
	}
	if parsed["asset_type_family"] != catalog.UnknownLabel {
		t.Fatalf("asset_type_family = %v, want %q", parsed["asset_type_family"], catalog.UnknownLabel)
	}
	if parsed["content_family"] != catalog.UnknownLabel {
		t.Fatalf("content_family = %v, want %q", parsed["content_family"], catalog.UnknownLabel)
	}
}
