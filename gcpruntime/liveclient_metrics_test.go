// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
)

type errRoundTripper struct{}

func (errRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("dial failed")
}

func newAPIMetrics(t *testing.T) (*gcpcloud.Metrics, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter("gcp-live-metrics-test")
	metrics, err := gcpcloud.NewMetrics(meter)
	if err != nil {
		t.Fatalf("NewMetrics: %v", err)
	}
	return metrics, reader
}

// apiCallCounts returns eshu_dp_gcp_cloud_api_calls_total values keyed by
// "operation/status_class" plus the full label set of the last datapoint.
func apiCallCounts(t *testing.T, reader *sdkmetric.ManualReader) (map[string]int64, map[string]string) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("collect metrics: %v", err)
	}
	counts := map[string]int64{}
	var labels map[string]string
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "eshu_dp_gcp_cloud_api_calls_total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				attrs := map[string]string{}
				for _, attr := range dp.Attributes.ToSlice() {
					attrs[string(attr.Key)] = attr.Value.AsString()
				}
				counts[attrs["operation"]+"/"+attrs["status_class"]] += dp.Value
				labels = attrs
			}
		}
	}
	return counts, labels
}

// TestLiveClientRecordsAPICalls proves every live HTTP attempt records one
// bounded eshu_dp_gcp_cloud_api_calls_total increment: ok, 4xx, 5xx,
// timeout, and transport_error for assets.list, plus both tag operations.
func TestLiveClientRecordsAPICalls(t *testing.T) {
	scopeCfg := testScope().withDefaults()
	pageJSON := `{"readTime":"2026-06-16T12:00:00Z","assets":[]}`

	serve := func(t *testing.T, status int, body string) *httptest.Server {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(server.Close)
		return server
	}
	baseClient := func(server *httptest.Server, metrics *gcpcloud.Metrics) LiveClient {
		return LiveClient{
			TokenSource:             staticTokenSource("live-token"),
			HTTPClient:              server.Client(),
			Endpoint:                server.URL,
			ResourceManagerEndpoint: server.URL,
			MaxAttempts:             1,
			Metrics:                 metrics,
		}
	}

	t.Run("assets.list ok carries bounded labels", func(t *testing.T) {
		metrics, reader := newAPIMetrics(t)
		client := baseClient(serve(t, http.StatusOK, pageJSON), metrics)
		if _, err := client.FetchPage(context.Background(), PageRequest{Scope: scopeCfg}); err != nil {
			t.Fatalf("FetchPage: %v", err)
		}
		counts, labels := apiCallCounts(t, reader)
		if counts["assets.list/ok"] != 1 {
			t.Fatalf("api calls = %v, want assets.list/ok=1", counts)
		}
		for key, want := range map[string]string{
			"scope_kind": "project", "kind": "mixed", "resource_scope": "resource",
		} {
			if labels[key] != want {
				t.Fatalf("label %q = %q, want %q (labels %v)", key, labels[key], want, labels)
			}
		}
	})

	t.Run("assets.list 4xx and 5xx", func(t *testing.T) {
		metrics, reader := newAPIMetrics(t)
		if _, err := baseClient(serve(t, http.StatusForbidden, `{}`), metrics).
			FetchPage(context.Background(), PageRequest{Scope: scopeCfg}); err == nil {
			t.Fatal("FetchPage(403) error = nil, want provider warning")
		}
		if _, err := baseClient(serve(t, http.StatusInternalServerError, `{}`), metrics).
			FetchPage(context.Background(), PageRequest{Scope: scopeCfg}); err == nil {
			t.Fatal("FetchPage(500) error = nil, want provider warning")
		}
		counts, _ := apiCallCounts(t, reader)
		if counts["assets.list/4xx"] != 1 || counts["assets.list/5xx"] != 1 {
			t.Fatalf("api calls = %v, want one 4xx and one 5xx", counts)
		}
	})

	t.Run("assets.list timeout", func(t *testing.T) {
		metrics, reader := newAPIMetrics(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		}))
		t.Cleanup(server.Close)
		client := baseClient(server, metrics)
		client.RequestTimeout = 20 * time.Millisecond
		if _, err := client.FetchPage(context.Background(), PageRequest{Scope: scopeCfg}); err == nil {
			t.Fatal("FetchPage(timeout) error = nil, want provider warning")
		}
		counts, _ := apiCallCounts(t, reader)
		if counts["assets.list/timeout"] != 1 {
			t.Fatalf("api calls = %v, want assets.list/timeout=1", counts)
		}
	})

	t.Run("assets.list transport error", func(t *testing.T) {
		metrics, reader := newAPIMetrics(t)
		client := LiveClient{
			TokenSource: staticTokenSource("live-token"),
			HTTPClient:  &http.Client{Transport: errRoundTripper{}},
			Endpoint:    "https://cloudasset.googleapis.com",
			MaxAttempts: 1,
			Metrics:     metrics,
		}
		if _, err := client.FetchPage(context.Background(), PageRequest{Scope: scopeCfg}); err == nil {
			t.Fatal("FetchPage(transport) error = nil, want provider warning")
		}
		counts, _ := apiCallCounts(t, reader)
		if counts["assets.list/transport_error"] != 1 {
			t.Fatalf("api calls = %v, want assets.list/transport_error=1", counts)
		}
	})

	t.Run("tag operations", func(t *testing.T) {
		metrics, reader := newAPIMetrics(t)
		okClient := baseClient(serve(t, http.StatusOK, `{"tagBindings":[]}`), metrics)
		if _, err := okClient.FetchTagPage(context.Background(), TagRequest{
			Scope: scopeCfg, FullResourceName: "//compute.googleapis.com/projects/p/zones/z/instances/i",
			SourceKind: catalog.TagSourceKindDirect,
		}); err != nil {
			t.Fatalf("FetchTagPage(direct): %v", err)
		}
		deniedClient := baseClient(serve(t, http.StatusForbidden, `{}`), metrics)
		if _, err := deniedClient.FetchTagPage(context.Background(), TagRequest{
			Scope: scopeCfg, FullResourceName: "//compute.googleapis.com/projects/p/zones/z/instances/i",
			SourceKind: catalog.TagSourceKindEffective,
		}); err == nil {
			t.Fatal("FetchTagPage(effective 403) error = nil, want provider warning")
		}
		counts, _ := apiCallCounts(t, reader)
		if counts["tagBindings.list/ok"] != 1 || counts["effectiveTags.list/4xx"] != 1 {
			t.Fatalf("api calls = %v, want tagBindings.list/ok=1 and effectiveTags.list/4xx=1", counts)
		}
	})
}

// TestSourceHasNextTracksDrain proves HasNext is true exactly while scopes
// remain, so span-wrapping drains emit one unit of work per scope.
func TestSourceHasNextTracksDrain(t *testing.T) {
	scopeCfg := testScope().withDefaults()
	provider := NewFixturePageProvider(map[string][]gcpcloud.AssetsListPage{
		scopeCfg.ScopeID: {readFixturePage(t, "assets_list_page1.json")},
	})
	src := newSource(t, testConfig(testScope()), provider, nil)
	if !src.HasNext() {
		t.Fatal("HasNext = false before drain, want true")
	}
	if _, ok, err := src.Next(context.Background()); err != nil || !ok {
		t.Fatalf("Next: ok=%v err=%v", ok, err)
	}
	if src.HasNext() {
		t.Fatal("HasNext = true after the only scope drained, want false")
	}
	var nilSource *Source
	if nilSource.HasNext() {
		t.Fatal("nil Source HasNext = true, want false")
	}
}
