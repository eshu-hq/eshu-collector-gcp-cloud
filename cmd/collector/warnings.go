// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
)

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
