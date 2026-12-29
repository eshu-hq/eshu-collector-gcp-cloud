// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"context"
	"net/http"
	"strings"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
)

// Bounded eshu_dp_gcp_cloud_api_calls_total label values. Operation names
// mirror the Google Cloud RPC method names; status classes collapse the
// HTTP outcome so no raw status code, URL, or project id reaches telemetry.
const (
	operationAssetsList       = "assets.list"
	operationTagBindingsList  = "tagBindings.list"
	operationEffectiveTags    = "effectiveTags.list"
	statusClassOK             = "ok"
	statusClass4xx            = "4xx"
	statusClass5xx            = "5xx"
	statusClassTimeout        = "timeout"
	statusClassTransportError = "transport_error"
)

// recordAPICall records one live Google Cloud API attempt when metrics are
// wired. Every label is a bounded enum: operation, parent scope kind,
// asset family, content family, and status class.
func (c LiveClient) recordAPICall(ctx context.Context, operation string, scope ScopeConfig, statusClass string) {
	if c.Metrics == nil {
		return
	}
	c.Metrics.RecordAPICall(
		ctx,
		operation,
		scope.ParentScopeKind,
		boundedAssetFamily(scope.AssetTypeFamily),
		boundedContentFamily(scope.ContentFamily),
		statusClass,
	)
}

// statusClassForHTTP collapses an HTTP status code into the bounded status
// class vocabulary. Redirects and other non-2xx responses below 500 count
// as client-class failures because the GET-only client never follows them
// to a successful page.
func statusClassForHTTP(status int) string {
	switch {
	case status >= http.StatusOK && status < http.StatusMultipleChoices:
		return statusClassOK
	case status >= http.StatusInternalServerError:
		return statusClass5xx
	default:
		return statusClass4xx
	}
}

// operationForTagSourceKind maps a validated tag source kind to its bounded
// Resource Manager operation label.
func operationForTagSourceKind(sourceKind string) string {
	if strings.TrimSpace(sourceKind) == catalog.TagSourceKindEffective {
		return operationEffectiveTags
	}
	return operationTagBindingsList
}

func boundedAssetFamily(family string) string {
	trimmed := strings.TrimSpace(family)
	if trimmed == "" {
		return "mixed"
	}
	if ValidAssetTypeFamily(trimmed) {
		return trimmed
	}
	return catalog.UnknownLabel
}

func boundedContentFamily(family string) string {
	trimmed := strings.TrimSpace(family)
	if trimmed == "" {
		return "resource"
	}
	if ValidContentFamily(trimmed) {
		return NormalizeContentFamily(trimmed)
	}
	return catalog.UnknownLabel
}
