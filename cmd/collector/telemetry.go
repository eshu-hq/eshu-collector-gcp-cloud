// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"io"
	"log/slog"
	"sync"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	sdkotel "github.com/eshu-hq/eshu-sdk/otel"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// lockedWriter serializes stderr writes. Collection runs on the timeout
// goroutine while the health line, cursor decisions, and telemetry
// shutdown warnings write from the main goroutine; without the lock those
// writes race (and interleave) whenever a claim times out.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

type telemetryCtxKey struct{}

// telemetryFromContext returns the claim telemetry carried by ctx, or nil
// when the drain runs without a bootstrapped claim (direct unit tests).
func telemetryFromContext(ctx context.Context) *claimTelemetry {
	if ctx == nil {
		return nil
	}
	tel, _ := ctx.Value(telemetryCtxKey{}).(*claimTelemetry)
	return tel
}

// claimTelemetry bundles the per-claim OTel runtime: the bootstrapped
// meter/tracer/logger plus the GCP instruments registered on the meter.
// A nil claimTelemetry is valid and disables telemetry (direct unit-test
// calls into the collect helpers keep their pre-bootstrap behavior).
type claimTelemetry struct {
	ctx     context.Context
	rt      *sdkotel.CollectorRuntime
	metrics *gcpcloud.Metrics
}

// bootstrapClaimTelemetry initializes canonical collector telemetry for one
// claim: W3C trace extraction from req.TraceContext (TRACEPARENT/TRACESTATE
// env fallback inside BootstrapCollector), an in-process ManualReader meter
// for Result.Telemetry, optional bounded OTLP span export, and canonical
// JSON logs on stderr. Stdout stays pure collector.Result JSON.
func bootstrapClaimTelemetry(ctx context.Context, req sdk.Request, stderr io.Writer) (*claimTelemetry, error) {
	tracedCtx, rt, err := sdkotel.BootstrapCollector(ctx, sdkotel.CollectorConfig{
		ServiceName: "eshu-collector-gcp-cloud",
		Component:   "collector",
		RuntimeRole: "collector",
		LogWriter:   stderr,
	}, req)
	if err != nil {
		return nil, err
	}
	metrics, err := gcpcloud.NewMetrics(rt.Meter(""))
	if err != nil {
		_ = rt.Shutdown(tracedCtx)
		return nil, err
	}
	tel := &claimTelemetry{rt: rt, metrics: metrics}
	tel.ctx = context.WithValue(tracedCtx, telemetryCtxKey{}, tel)
	return tel, nil
}

// context returns the trace-correlated claim context, or Background when
// telemetry is disabled.
func (t *claimTelemetry) context() context.Context {
	if t == nil || t.ctx == nil {
		return context.Background()
	}
	return t.ctx
}

// logger returns the canonical stderr logger for Source.Logger wiring.
func (t *claimTelemetry) logger() *slog.Logger {
	if t == nil || t.rt == nil {
		return nil
	}
	return t.rt.Logger
}

// sourceMetrics returns the GCP instruments for Source.Metrics wiring.
func (t *claimTelemetry) sourceMetrics() *gcpcloud.Metrics {
	if t == nil {
		return nil
	}
	return t.metrics
}

// tracer returns the bootstrapped tracer, or a no-op tracer when disabled.
func (t *claimTelemetry) tracer() trace.Tracer {
	if t == nil || t.rt == nil {
		return noop.NewTracerProvider().Tracer("gcp_cloud")
	}
	return t.rt.Tracer("gcp_cloud")
}

// startSpan opens one bounded span under the claim context. Callers must
// invoke the returned end function exactly once.
func (t *claimTelemetry) startSpan(ctx context.Context, name string) (context.Context, func()) {
	if ctx == nil {
		ctx = t.context()
	}
	spanCtx, span := t.tracer().Start(ctx, name)
	return spanCtx, func() { span.End() }
}

// attach snapshots the ManualReader into result.Telemetry. Collection or
// conversion failure is non-fatal: the claim result still encodes, only the
// telemetry delta is dropped (OTLP spans still flush on shutdown).
func (t *claimTelemetry) attach(result *sdk.Result) {
	if t == nil || t.rt == nil || result == nil {
		return
	}
	tel, err := t.rt.CollectTelemetry(t.context())
	if err != nil {
		t.rt.Logger.WarnContext(t.context(), "gcp collector telemetry snapshot failed", slog.Any("error", err))
		return
	}
	if tel != nil {
		result.Telemetry = tel
	}
}

// shutdown flushes OTLP spans within the bounded bootstrap timeout. It is
// always non-fatal and safe on a nil receiver.
func (t *claimTelemetry) shutdown() {
	if t == nil || t.rt == nil {
		return
	}
	_ = t.rt.Shutdown(context.Background())
}
