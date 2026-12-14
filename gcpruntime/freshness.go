// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
)

// volatilePayloadKeys are payload keys whose values change on every poll
// even when the underlying asset does not. The content digest excludes
// them at any depth, so identical assets keep one FreshnessHint.
var volatilePayloadKeys = map[string]struct{}{
	"read_time": {},
}

// ContentDigest computes a deterministic digest over sorted emitted facts.
// It never uses wall-clock time and strips volatile per-poll timestamps
// such as read_time, so identical content yields an identical
// FreshnessHint across runs and replays.
func ContentDigest(envelopes []gcpcloud.Envelope) string {
	if len(envelopes) == 0 {
		return ""
	}
	parts := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		payload, err := json.Marshal(stripVolatileKeys(envelope.Payload))
		if err != nil {
			payload = []byte(strings.TrimSpace(envelope.StableFactKey))
		}
		parts = append(parts, envelope.FactKind+"\x00"+envelope.StableFactKey+"\x00"+string(payload))
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x01")))
	return "gcp:" + hex.EncodeToString(sum[:])
}

// stripVolatileKeys deep-copies a payload value with volatile keys removed
// from every nested object. The input is never mutated.
func stripVolatileKeys(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, child := range typed {
			if _, volatile := volatilePayloadKeys[key]; volatile {
				continue
			}
			out[key] = stripVolatileKeys(child)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, child := range typed {
			out[i] = stripVolatileKeys(child)
		}
		return out
	case []string:
		return append([]string(nil), typed...)
	case []map[string]any:
		out := make([]any, len(typed))
		for i, child := range typed {
			out[i] = stripVolatileKeys(child)
		}
		return out
	default:
		return value
	}
}

// EnvelopeBytes estimates the wire size of one envelope payload for
// incremental budget checks.
func EnvelopeBytes(envelope gcpcloud.Envelope) int {
	payload, err := json.Marshal(envelope.Payload)
	if err != nil {
		return len(envelope.StableFactKey) + len(envelope.FactKind)
	}
	return len(payload) + len(envelope.StableFactKey) + len(envelope.FactKind) +
		len(envelope.SourceRef.SourceURI) + len(envelope.SourceRef.SourceRecordID) +
		len(envelope.SourceRef.ScopeID) + len(envelope.SourceRef.GenerationID)
}
