// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"strings"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
)

type factEnvelopeKey struct {
	factKind  string
	stableKey string
}

type resourceEnvelopeKey struct {
	fullResourceName string
	assetType        string
}

type scopedFactEnvelopeKey struct {
	parentScope string
	factKind    string
	stableKey   string
}

type scopedResourceEnvelopeKey struct {
	parentScope      string
	fullResourceName string
	assetType        string
}

// liveEnvelopeMerger accumulates envelopes incrementally across shard snapshots
// in drainLiveSnapshots. It coalesces duplicate warnings globally and
// deduplicates cross-family resource stubs and duplicate stable keys within
// each parent scope so multi-family scans do not exhaust record or byte
// budgets with redundant stubs.
type liveEnvelopeMerger struct {
	limits        ResourceUse
	envelopes     []gcpcloud.Envelope
	byteCount     int
	warningIndex  map[factEnvelopeKey]int
	resourceIndex map[scopedResourceEnvelopeKey]int
	factIndex     map[scopedFactEnvelopeKey]int
}

func newLiveEnvelopeMerger(limits ResourceUse) *liveEnvelopeMerger {
	return &liveEnvelopeMerger{
		limits:        limits,
		warningIndex:  make(map[factEnvelopeKey]int),
		resourceIndex: make(map[scopedResourceEnvelopeKey]int),
		factIndex:     make(map[scopedFactEnvelopeKey]int),
	}
}

func (m *liveEnvelopeMerger) add(parentScope string, envelope gcpcloud.Envelope) bool {
	if envelope.FactKind == gcpcloud.GCPCollectionWarningFactKind {
		key := factEnvelopeKey{factKind: envelope.FactKind, stableKey: envelope.StableFactKey}
		if idx, exists := m.warningIndex[key]; exists {
			oldSize := gcpruntime.EnvelopeBytes(m.envelopes[idx])
			m.envelopes[idx] = coalesceWarningEnvelope(m.envelopes[idx], envelope)
			m.adjustBytes(oldSize, gcpruntime.EnvelopeBytes(m.envelopes[idx]))
			return false
		}
		if m.wouldExceedBudget(envelope) {
			return true
		}
		m.warningIndex[key] = len(m.envelopes)
		m.appendEnvelope(envelope)
		return false
	}

	fKey := scopedFactEnvelopeKey{
		parentScope: parentScope,
		factKind:    envelope.FactKind,
		stableKey:   envelope.StableFactKey,
	}
	if envelope.FactKind == gcpcloud.GCPCloudResourceFactKind {
		resKey, hasResKey := resourceKeyForEnvelope(envelope)
		var sKey scopedResourceEnvelopeKey
		if hasResKey {
			sKey = scopedResourceEnvelopeKey{
				parentScope:      parentScope,
				fullResourceName: resKey.fullResourceName,
				assetType:        resKey.assetType,
			}
			if idx, exists := m.resourceIndex[sKey]; exists {
				if preferResourceEnvelope(m.envelopes[idx], envelope) {
					m.replaceEnvelope(parentScope, idx, envelope)
				}
				return false
			}
		}
		if idx, exists := m.factIndex[fKey]; exists {
			if preferResourceEnvelope(m.envelopes[idx], envelope) {
				m.replaceEnvelope(parentScope, idx, envelope)
			}
			return false
		}
		if m.wouldExceedBudget(envelope) {
			return true
		}
		idx := len(m.envelopes)
		m.appendEnvelope(envelope)
		m.factIndex[fKey] = idx
		if hasResKey {
			m.resourceIndex[sKey] = idx
		}
		return false
	}

	if idx, exists := m.factIndex[fKey]; exists {
		if preferDuplicateFactEnvelope(m.envelopes[idx], envelope) {
			m.replaceEnvelope(parentScope, idx, envelope)
		}
		return false
	}
	if m.wouldExceedBudget(envelope) {
		return true
	}
	m.factIndex[fKey] = len(m.envelopes)
	m.appendEnvelope(envelope)
	return false
}

func (m *liveEnvelopeMerger) wouldExceedBudget(envelope gcpcloud.Envelope) bool {
	if m.limits.MaxRecordsPerClaim > 0 && len(m.envelopes) >= m.limits.MaxRecordsPerClaim {
		return true
	}
	if m.limits.MaxPageBytes > 0 && len(m.envelopes) > 0 && m.byteCount+gcpruntime.EnvelopeBytes(envelope) > m.limits.MaxPageBytes {
		return true
	}
	return false
}

func (m *liveEnvelopeMerger) appendEnvelope(envelope gcpcloud.Envelope) {
	m.byteCount += gcpruntime.EnvelopeBytes(envelope)
	m.envelopes = append(m.envelopes, envelope)
}

func (m *liveEnvelopeMerger) replaceEnvelope(parentScope string, idx int, incoming gcpcloud.Envelope) {
	existing := m.envelopes[idx]
	oldKey := scopedFactEnvelopeKey{
		parentScope: parentScope,
		factKind:    existing.FactKind,
		stableKey:   existing.StableFactKey,
	}
	delete(m.factIndex, oldKey)
	newKey := scopedFactEnvelopeKey{
		parentScope: parentScope,
		factKind:    incoming.FactKind,
		stableKey:   incoming.StableFactKey,
	}
	m.factIndex[newKey] = idx
	m.adjustBytes(gcpruntime.EnvelopeBytes(existing), gcpruntime.EnvelopeBytes(incoming))
	m.envelopes[idx] = incoming
}

func (m *liveEnvelopeMerger) adjustBytes(oldSize, newSize int) {
	m.byteCount += newSize - oldSize
	if m.byteCount < 0 {
		m.byteCount = 0
	}
}

// dedupeClaimEnvelopes normalizes the merged claim envelope list before SDK
// conversion so every emitted fact has a unique (FactKind, StableFactKey) and
// every GCP asset emits at most one gcp_cloud_resource fact (preferring the
// rich RESOURCE observation over sparser IAM_POLICY or RELATIONSHIP stubs while
// retaining assets observed only in non-RESOURCE families).
func dedupeClaimEnvelopes(envelopes []gcpcloud.Envelope) []gcpcloud.Envelope {
	if len(envelopes) < 2 {
		return envelopes
	}
	out := make([]gcpcloud.Envelope, 0, len(envelopes))
	factIndex := make(map[factEnvelopeKey]int, len(envelopes))
	resourceIndex := make(map[resourceEnvelopeKey]int)

	for _, env := range envelopes {
		fKey := factEnvelopeKey{factKind: env.FactKind, stableKey: env.StableFactKey}
		switch env.FactKind {
		case gcpcloud.GCPCollectionWarningFactKind:
			if idx, exists := factIndex[fKey]; exists {
				out[idx] = coalesceWarningEnvelope(out[idx], env)
				continue
			}
			factIndex[fKey] = len(out)
			out = append(out, env)

		case gcpcloud.GCPCloudResourceFactKind:
			resKey, hasResKey := resourceKeyForEnvelope(env)
			if hasResKey {
				if idx, exists := resourceIndex[resKey]; exists {
					if preferResourceEnvelope(out[idx], env) {
						oldKey := factEnvelopeKey{factKind: out[idx].FactKind, stableKey: out[idx].StableFactKey}
						delete(factIndex, oldKey)
						out[idx] = env
						factIndex[fKey] = idx
					}
					continue
				}
			}
			if idx, exists := factIndex[fKey]; exists {
				if preferResourceEnvelope(out[idx], env) {
					out[idx] = env
				}
				continue
			}
			idx := len(out)
			out = append(out, env)
			factIndex[fKey] = idx
			if hasResKey {
				resourceIndex[resKey] = idx
			}

		default:
			if idx, exists := factIndex[fKey]; exists {
				if preferDuplicateFactEnvelope(out[idx], env) {
					out[idx] = env
				}
				continue
			}
			factIndex[fKey] = len(out)
			out = append(out, env)
		}
	}
	return out
}

func snapshotParentScopeKey(scope gcpruntime.ScopeInfo) string {
	kind := strings.TrimSpace(scope.Metadata["parent_scope_kind"])
	parentID := scopeParentID(scope.ScopeID)
	if kind == "" && parentID == "" {
		return strings.TrimSpace(scope.ScopeID)
	}
	return kind + "\x00" + parentID
}

func scopeParentID(scopeID string) string {
	parts := strings.Split(strings.TrimSpace(scopeID), ":")
	if len(parts) < 3 {
		return strings.TrimSpace(scopeID)
	}
	return strings.TrimSpace(parts[2])
}

func resourceKeyForEnvelope(env gcpcloud.Envelope) (resourceEnvelopeKey, bool) {
	fullName := payloadString(env.Payload, "full_resource_name")
	assetType := payloadString(env.Payload, "asset_type")
	if fullName == "" || assetType == "" {
		return resourceEnvelopeKey{}, false
	}
	return resourceEnvelopeKey{
		fullResourceName: fullName,
		assetType:        assetType,
	}, true
}

func preferResourceEnvelope(existing, incoming gcpcloud.Envelope) bool {
	existingIsResource := isResourceContentFamily(existing.Payload)
	incomingIsResource := isResourceContentFamily(incoming.Payload)
	if incomingIsResource != existingIsResource {
		return incomingIsResource
	}
	return resourceRichnessScore(incoming.Payload) > resourceRichnessScore(existing.Payload)
}

func preferDuplicateFactEnvelope(existing, incoming gcpcloud.Envelope) bool {
	if payloadString(existing.Payload, "project_id") == "" && payloadString(incoming.Payload, "project_id") != "" {
		return true
	}
	return false
}

func isResourceContentFamily(payload map[string]any) bool {
	return gcpruntime.NormalizeContentFamily(payloadString(payload, "content_family")) == "resource"
}

func resourceRichnessScore(payload map[string]any) int {
	if payload == nil {
		return 0
	}
	score := 0
	if payloadHasMapEntries(payload["attributes"]) {
		score += 100
	}
	if payloadHasMapEntries(payload["labels"]) {
		score += 20
	}
	if payloadHasSliceEntries(payload["correlation_anchors"]) {
		score += 10
	}
	if payloadString(payload, "location") != "" {
		score += 5
	}
	if payloadString(payload, "display_name") != "" {
		score += 5
	}
	if payloadString(payload, "state") != "" {
		score += 5
	}
	if payloadHasSliceEntries(payload["ancestors"]) {
		score += 2
	}
	if payloadBool(payload, "update_time_present") {
		score++
	}
	return score
}

func payloadString(payload map[string]any, key string) string {
	if payload == nil {
		return ""
	}
	value, _ := payload[key].(string)
	return strings.TrimSpace(value)
}

func payloadHasMapEntries(value any) bool {
	switch m := value.(type) {
	case map[string]any:
		return len(m) > 0
	case map[string]string:
		return len(m) > 0
	default:
		return false
	}
}

func payloadHasSliceEntries(value any) bool {
	switch s := value.(type) {
	case []string:
		return len(s) > 0
	case []any:
		return len(s) > 0
	default:
		return false
	}
}
