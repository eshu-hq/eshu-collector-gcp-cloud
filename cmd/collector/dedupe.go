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
	removed       []bool
	activeCount   int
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

func (m *liveEnvelopeMerger) result() []gcpcloud.Envelope {
	if m.activeCount == len(m.envelopes) {
		return m.envelopes
	}
	out := make([]gcpcloud.Envelope, 0, m.activeCount)
	for i, env := range m.envelopes {
		if !m.removed[i] {
			out = append(out, env)
		}
	}
	return out
}

func (m *liveEnvelopeMerger) add(parentScope string, envelope gcpcloud.Envelope) bool {
	if envelope.FactKind == gcpcloud.GCPCollectionWarningFactKind {
		key := factEnvelopeKey{factKind: envelope.FactKind, stableKey: envelope.StableFactKey}
		if idx, exists := m.warningIndex[key]; exists {
			merged := coalesceWarningEnvelope(m.envelopes[idx], envelope)
			if m.limits.MaxPageBytes > 0 {
				oldSize := gcpruntime.EnvelopeBytes(m.envelopes[idx])
				newSize := gcpruntime.EnvelopeBytes(merged)
				if m.wouldExceedReplacementBudget(oldSize, newSize) {
					return true
				}
				m.adjustBytes(oldSize, newSize)
			}
			m.envelopes[idx] = merged
			return false
		}
		if m.wouldExceedBudget(envelope) {
			return true
		}
		m.warningIndex[key] = m.appendEnvelope(envelope)
		return false
	}

	fKey := scopedFactEnvelopeKey{
		parentScope: parentScope,
		factKind:    envelope.FactKind,
		stableKey:   envelope.StableFactKey,
	}
	if envelope.FactKind == gcpcloud.GCPCloudResourceFactKind {
		var (
			resIdx int
			resHit bool
		)
		if resKey, hasResKey := resourceKeyForEnvelope(envelope); hasResKey {
			sKey := scopedResourceEnvelopeKey{
				parentScope:      parentScope,
				fullResourceName: resKey.fullResourceName,
				assetType:        resKey.assetType,
			}
			resIdx, resHit = m.resourceIndex[sKey]
		}
		factIdx, factHit := m.factIndex[fKey]
		switch {
		case resHit && factHit && resIdx != factIdx:
			if preferResourceEnvelope(m.envelopes[resIdx], envelope) && preferResourceEnvelope(m.envelopes[factIdx], envelope) {
				return m.replaceAndRemoveEnvelope(parentScope, resIdx, factIdx, envelope)
			}
			return false
		case resHit:
			if preferResourceEnvelope(m.envelopes[resIdx], envelope) {
				return m.replaceEnvelope(parentScope, resIdx, envelope)
			}
			return false
		case factHit:
			if preferResourceEnvelope(m.envelopes[factIdx], envelope) {
				return m.replaceEnvelope(parentScope, factIdx, envelope)
			}
			return false
		default:
			if m.wouldExceedBudget(envelope) {
				return true
			}
			idx := m.appendEnvelope(envelope)
			m.registerEnvelopeKeys(parentScope, idx, envelope)
			return false
		}
	}

	if idx, exists := m.factIndex[fKey]; exists {
		if preferDuplicateFactEnvelope(m.envelopes[idx], envelope) {
			return m.replaceEnvelope(parentScope, idx, envelope)
		}
		return false
	}
	if m.wouldExceedBudget(envelope) {
		return true
	}
	idx := m.appendEnvelope(envelope)
	m.registerEnvelopeKeys(parentScope, idx, envelope)
	return false
}

func (m *liveEnvelopeMerger) wouldExceedBudget(envelope gcpcloud.Envelope) bool {
	if m.limits.MaxRecordsPerClaim > 0 && m.activeCount >= m.limits.MaxRecordsPerClaim {
		return true
	}
	if m.limits.MaxPageBytes > 0 && m.activeCount > 0 && m.byteCount+gcpruntime.EnvelopeBytes(envelope) > m.limits.MaxPageBytes {
		return true
	}
	return false
}

func (m *liveEnvelopeMerger) wouldExceedReplacementBudget(removedBytes, newBytes int) bool {
	if m.limits.MaxPageBytes <= 0 || newBytes <= removedBytes {
		return false
	}
	return m.byteCount-removedBytes+newBytes > m.limits.MaxPageBytes
}

func (m *liveEnvelopeMerger) appendEnvelope(envelope gcpcloud.Envelope) int {
	idx := len(m.envelopes)
	if m.limits.MaxPageBytes > 0 {
		m.byteCount += gcpruntime.EnvelopeBytes(envelope)
	}
	m.envelopes = append(m.envelopes, envelope)
	m.removed = append(m.removed, false)
	m.activeCount++
	return idx
}

func (m *liveEnvelopeMerger) replaceEnvelope(parentScope string, idx int, incoming gcpcloud.Envelope) bool {
	existing := m.envelopes[idx]
	var oldSize, newSize int
	if m.limits.MaxPageBytes > 0 {
		oldSize = gcpruntime.EnvelopeBytes(existing)
		newSize = gcpruntime.EnvelopeBytes(incoming)
		if m.wouldExceedReplacementBudget(oldSize, newSize) {
			return true
		}
	}
	m.unregisterEnvelopeKeys(parentScope, existing)
	m.envelopes[idx] = incoming
	m.registerEnvelopeKeys(parentScope, idx, incoming)
	if m.limits.MaxPageBytes > 0 {
		m.adjustBytes(oldSize, newSize)
	}
	return false
}

func (m *liveEnvelopeMerger) replaceAndRemoveEnvelope(parentScope string, keepIdx, removeIdx int, incoming gcpcloud.Envelope) bool {
	kept := m.envelopes[keepIdx]
	displaced := m.envelopes[removeIdx]
	var removedBytes, newSize int
	if m.limits.MaxPageBytes > 0 {
		removedBytes = gcpruntime.EnvelopeBytes(kept) + gcpruntime.EnvelopeBytes(displaced)
		newSize = gcpruntime.EnvelopeBytes(incoming)
		if m.wouldExceedReplacementBudget(removedBytes, newSize) {
			return true
		}
	}
	m.unregisterEnvelopeKeys(parentScope, kept)
	m.unregisterEnvelopeKeys(parentScope, displaced)
	m.envelopes[removeIdx] = gcpcloud.Envelope{}
	m.removed[removeIdx] = true
	m.activeCount--
	m.envelopes[keepIdx] = incoming
	m.registerEnvelopeKeys(parentScope, keepIdx, incoming)
	if m.limits.MaxPageBytes > 0 {
		m.adjustBytes(removedBytes, newSize)
	}
	return false
}

func (m *liveEnvelopeMerger) unregisterEnvelopeKeys(parentScope string, env gcpcloud.Envelope) {
	delete(m.factIndex, scopedFactEnvelopeKey{
		parentScope: parentScope,
		factKind:    env.FactKind,
		stableKey:   env.StableFactKey,
	})
	if env.FactKind == gcpcloud.GCPCloudResourceFactKind {
		if resKey, ok := resourceKeyForEnvelope(env); ok {
			delete(m.resourceIndex, scopedResourceEnvelopeKey{
				parentScope:      parentScope,
				fullResourceName: resKey.fullResourceName,
				assetType:        resKey.assetType,
			})
		}
	}
}

func (m *liveEnvelopeMerger) registerEnvelopeKeys(parentScope string, idx int, env gcpcloud.Envelope) {
	m.factIndex[scopedFactEnvelopeKey{
		parentScope: parentScope,
		factKind:    env.FactKind,
		stableKey:   env.StableFactKey,
	}] = idx
	if env.FactKind == gcpcloud.GCPCloudResourceFactKind {
		if resKey, ok := resourceKeyForEnvelope(env); ok {
			m.resourceIndex[scopedResourceEnvelopeKey{
				parentScope:      parentScope,
				fullResourceName: resKey.fullResourceName,
				assetType:        resKey.assetType,
			}] = idx
		}
	}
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
	merger := newLiveEnvelopeMerger(ResourceUse{})
	for _, env := range envelopes {
		merger.add("", env)
	}
	return merger.result()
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
	existingScore := resourceRichnessScore(existing.Payload)
	incomingScore := resourceRichnessScore(incoming.Payload)
	if incomingScore != existingScore {
		return incomingScore > existingScore
	}
	return incoming.ObservedAt.After(existing.ObservedAt)
}

func preferDuplicateFactEnvelope(existing, incoming gcpcloud.Envelope) bool {
	existingHasProject := payloadString(existing.Payload, "project_id") != ""
	incomingHasProject := payloadString(incoming.Payload, "project_id") != ""
	if incomingHasProject != existingHasProject {
		return incomingHasProject
	}
	return incoming.ObservedAt.After(existing.ObservedAt)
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
