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

// ContentDigest computes a deterministic digest over sorted emitted facts.
// It never uses wall-clock time, so identical content yields an identical
// FreshnessHint across runs and replays.
func ContentDigest(envelopes []gcpcloud.Envelope) string {
	if len(envelopes) == 0 {
		return ""
	}
	parts := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		payload, err := json.Marshal(envelope.Payload)
		if err != nil {
			payload = []byte(strings.TrimSpace(envelope.StableFactKey))
		}
		parts = append(parts, envelope.FactKind+"\x00"+envelope.StableFactKey+"\x00"+string(payload))
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x01")))
	return "gcp:" + hex.EncodeToString(sum[:])
}

// EnvelopeBytes estimates the wire size of one envelope payload for
// incremental budget checks.
func EnvelopeBytes(envelope gcpcloud.Envelope) int {
	payload, err := json.Marshal(envelope.Payload)
	if err != nil {
		return len(envelope.StableFactKey) + len(envelope.FactKind)
	}
	return len(payload) + len(envelope.StableFactKey) + len(envelope.FactKind)
}
