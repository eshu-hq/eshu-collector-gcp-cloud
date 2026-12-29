// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/internal/scopecursor"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// TestAttachTelemetryWithinBudgetDropsOverBudgetDelta proves the attach
// guard: when the telemetry delta would push the marshaled stdout
// document over MaxPageBytes the delta is dropped with a WARN and the
// facts survive; with room to spare the delta stays.
func TestAttachTelemetryWithinBudgetDropsOverBudgetDelta(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	tel, err := bootstrapClaimTelemetry(context.Background(), sdk.Request{}, &stderr)
	if err != nil {
		t.Fatalf("bootstrapClaimTelemetry: %v", err)
	}
	defer tel.shutdown()
	tel.sourceMetrics().RecordClaim(tel.context(), catalog.ClaimStatusSucceeded)
	tel.sourceMetrics().RecordPage(tel.context(), catalog.ParentScopeProject)

	base := sdk.Result{State: sdk.ResultComplete, Facts: []sdk.Fact{{}}}
	payload, err := scopecursor.MarshalResult(base, nil)
	if err != nil {
		t.Fatalf("MarshalResult: %v", err)
	}
	limits, err := nestedLimits(map[string]any{})
	if err != nil {
		t.Fatalf("nestedLimits: %v", err)
	}
	// Exactly fits without telemetry (payload + trailing newline).
	limits.MaxPageBytes = len(payload) + 1

	over := base
	attachTelemetryWithinBudget(tel, &over, nil, limits)
	if over.Telemetry != nil {
		t.Fatal("over-budget telemetry delta survived attach, want dropped")
	}
	if len(over.Facts) != 1 {
		t.Fatalf("facts = %d after drop, want 1 (facts survive)", len(over.Facts))
	}
	if !strings.Contains(stderr.String(), "telemetry dropped to fit page budget") {
		t.Fatalf("stderr missing bounded telemetry-drop WARN:\n%s", stderr.String())
	}
	if !strings.Contains(stderr.String(), `"severity_text":"WARN"`) &&
		!strings.Contains(stderr.String(), "WARN") {
		t.Fatalf("telemetry-drop line is not WARN level:\n%s", stderr.String())
	}

	roomy := limits
	roomy.MaxPageBytes = len(payload) + 1<<20
	kept := base
	attachTelemetryWithinBudget(tel, &kept, nil, roomy)
	if kept.Telemetry == nil || len(kept.Telemetry.Counters) == 0 {
		t.Fatal("in-budget telemetry delta was dropped, want attached counters")
	}
}

// TestRunStdoutWithinPageBudgetWithTelemetry is the run-level regression:
// with telemetry enabled and a page budget that fits the facts but not
// facts+telemetry, stdout still respects MaxPageBytes with facts intact.
func TestRunStdoutWithinPageBudgetWithTelemetry(t *testing.T) {
	t.Parallel()

	var firstOut, firstErr bytes.Buffer
	if err := run([]string{"--input", "../../testdata/complete.json"}, strings.NewReader(""), &firstOut, &firstErr); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	first := decodeStdoutResult(t, firstOut.Bytes())
	if first.Telemetry == nil || first.State != sdk.ResultComplete {
		t.Fatalf("baseline state=%q telemetry=%v, want complete with delta", first.State, first.Telemetry != nil)
	}
	noTel := first
	noTel.Telemetry = nil
	basePayload, err := scopecursor.MarshalResult(noTel, nil)
	if err != nil {
		t.Fatalf("MarshalResult: %v", err)
	}
	base := len(basePayload) + 1
	// Half the telemetry bytes of headroom: forces the drop with margins
	// far above any timestamp-length jitter between runs.
	limit := base + (firstOut.Len()-base)/2
	if limit <= base {
		t.Fatalf("telemetry delta too small to split: stdout=%d base=%d", firstOut.Len(), base)
	}

	var stdout, stderr bytes.Buffer
	args := []string{"--input", "../../testdata/complete.json", "--max-page-bytes", strconv.Itoa(limit)}
	if err := run(args, strings.NewReader(""), &stdout, &stderr); err != nil {
		t.Fatalf("run(--max-page-bytes %d) error = %v", limit, err)
	}
	if stdout.Len() > limit {
		t.Fatalf("len(stdout) = %d, want <= MaxPageBytes %d", stdout.Len(), limit)
	}
	result := decodeStdoutResult(t, stdout.Bytes())
	if result.Telemetry != nil {
		t.Fatal("Result.Telemetry survived an over-budget attach, want dropped")
	}
	if result.State != sdk.ResultComplete || len(result.Facts) != len(first.Facts) {
		t.Fatalf("state=%q facts=%d, want complete with all %d facts", result.State, len(result.Facts), len(first.Facts))
	}
	if !strings.Contains(stderr.String(), "telemetry dropped to fit page budget") {
		t.Fatalf("stderr missing telemetry-drop WARN:\n%s", stderr.String())
	}
}

// TestCollectFileClaimHonorsCancelledContext proves the timeout context
// derived in run() actually cancels collection: a cancelled context
// fails the claim instead of draining to completion.
func TestCollectFileClaimHonorsCancelledContext(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	tel, err := bootstrapClaimTelemetry(context.Background(), sdk.Request{}, &stderr)
	if err != nil {
		t.Fatalf("bootstrapClaimTelemetry: %v", err)
	}
	defer tel.shutdown()
	limits, err := nestedLimits(map[string]any{})
	if err != nil {
		t.Fatalf("nestedLimits: %v", err)
	}
	ctx, cancel := context.WithCancel(tel.context())
	cancel()
	_, _, err = collectFileClaim(ctx, "../../testdata/complete.json", "project", "my-project",
		"https://example.invalid/source/gcp-cloud", "", demoClaim(), limits, tel)
	if err == nil {
		t.Fatal("collectFileClaim(cancelled ctx) error = nil, want context failure")
	}
}

// TestLockedWriterSerializesWrites proves concurrent stderr writers (the
// collection goroutine versus health/cursor lines) cannot interleave or
// race through the shared locked writer.
func TestLockedWriterSerializesWrites(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	writer := &lockedWriter{w: &buf}
	const goroutines, writes = 8, 50
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range writes {
				_, _ = fmt.Fprintf(writer, "line-%d-%d\n", g, i)
			}
		}()
	}
	wg.Wait()
	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != goroutines*writes {
		t.Fatalf("lines = %d, want %d", len(lines), goroutines*writes)
	}
	for _, line := range lines {
		var g, i int
		if _, err := fmt.Sscanf(line, "line-%d-%d", &g, &i); err != nil || line != fmt.Sprintf("line-%d-%d", g, i) {
			t.Fatalf("interleaved stderr line %q", line)
		}
	}
}
