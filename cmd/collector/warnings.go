// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
)

type warningEnvelopeKey struct {
	factKind  string
	stableKey string
}

// dedupeWarningEnvelopes coalesces duplicate gcp_collection_warning envelopes
// that share the same (FactKind, StableFactKey) so the merged SDK result never
// contains conflicting duplicate stable keys. Non-warning envelopes are
// preserved in order.
func dedupeWarningEnvelopes(envelopes []gcpcloud.Envelope) []gcpcloud.Envelope {
	if len(envelopes) < 2 {
		return envelopes
	}
	out := make([]gcpcloud.Envelope, 0, len(envelopes))
	seen := make(map[warningEnvelopeKey]int)
	for _, env := range envelopes {
		if env.FactKind != gcpcloud.GCPCollectionWarningFactKind {
			out = append(out, env)
			continue
		}
		key := warningEnvelopeKey{factKind: env.FactKind, stableKey: env.StableFactKey}
		if idx, exists := seen[key]; exists {
			out[idx] = coalesceWarningEnvelope(out[idx], env)
			continue
		}
		seen[key] = len(out)
		out = append(out, env)
	}
	return out
}

func coalesceWarningEnvelope(existing, incoming gcpcloud.Envelope) gcpcloud.Envelope {
	merged := existing
	if existing.Payload != nil || incoming.Payload != nil {
		payload := make(map[string]any, len(existing.Payload))
		for k, v := range existing.Payload {
			payload[k] = v
		}
		totalHidden := payloadInt(existing.Payload, "hidden_count") + payloadInt(incoming.Payload, "hidden_count")
		if totalHidden > 0 {
			payload["hidden_count"] = totalHidden
		}
		if payloadBool(existing.Payload, "retryable") || payloadBool(incoming.Payload, "retryable") {
			payload["retryable"] = true
		}
		merged.Payload = payload
	}
	return merged
}

func payloadInt(payload map[string]any, key string) int {
	if payload == nil {
		return 0
	}
	switch v := payload[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

func payloadBool(payload map[string]any, key string) bool {
	if payload == nil {
		return false
	}
	b, _ := payload[key].(bool)
	return b
}
