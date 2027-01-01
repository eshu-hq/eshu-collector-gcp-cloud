// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"time"

	collector "github.com/eshu-hq/eshu-collector-gcp-cloud"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// terminalResult builds the fail-closed terminal result both collect paths
// return when a claim cannot scan.
func terminalResult(claim sdk.Claim, observedAt time.Time, failureClass string) sdk.Result {
	return sdk.Result{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		State:           sdk.ResultTerminal,
		Claim:           claim,
		Generation:      sdk.Generation{ID: claim.GenerationID, ObservedAt: observedAt},
		Statuses: []sdk.Status{{
			Class: sdk.StatusFailure, FailureClass: failureClass,
		}},
	}
}

// demoClaim is the fixed offline claim the flag-driven file path collects
// under when no host request is present.
func demoClaim() sdk.Claim {
	now := time.Now().UTC()
	return sdk.Claim{
		ComponentID:   collector.ComponentID,
		InstanceID:    "gcp-cloud-primary",
		CollectorKind: "gcp",
		SourceSystem:  "gcp",
		Scope:         sdk.Scope{ID: "component:gcp-cloud-primary", Kind: "component"},
		SourceRunID:   "run-1",
		GenerationID:  "generation-1",
		WorkItemID:    "work-1",
		FencingToken:  "1",
		Attempt:       1,
		Deadline:      now.Add(time.Hour),
		ConfigHandle:  "component-config:gcp-cloud",
	}
}
