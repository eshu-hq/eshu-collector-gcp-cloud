// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
	// Blank import: the serverless extractor group self-registers its asset
	// types from init functions. Without this import the runtime silently
	// drops serverless typed depth.
	_ "github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/extractor/serverless"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/redact"
)

// Source implements collector.Source for the GCP Cloud Asset Inventory
// collector. Each Next call yields one CollectedGeneration for the next
// configured scope by draining pages through the PageProvider seam, accumulating
// the parsed gcp_cloud_resource, gcp_cloud_relationship, gcp_tag_observation,
// gcp_iam_policy_observation, gcp_dns_record, gcp_image_reference, and
// gcp_collection_warning facts, and fencing the generation so a stale scan
// cannot replace current facts.
//
// Source performs no Google Cloud calls itself; the PageProvider owns transport.
// Source is single-goroutine per collector.Service; it is not safe for concurrent
// Next calls.
type Source struct {
	// Config is the declarative runtime configuration. It is required.
	Config Config
	// Provider is the page transport seam. It is required.
	Provider PageProvider
	// TagProvider is the optional direct/effective Resource Manager tag API seam.
	// It is required only for scopes that explicitly opt in to tag APIs.
	TagProvider TagProvider
	// RedactionKey keys label/member fingerprinting in emitted facts. It is
	// required so facts are never emitted with unkeyed redaction markers.
	RedactionKey redact.Key
	// Tracker fences generations per scope. When nil a process-local tracker is
	// created on first use.
	Tracker *gcpcloud.GenerationTracker
	// Metrics records bounded-label collector telemetry. Optional; nil disables
	// metrics.
	Metrics *gcpcloud.Metrics
	// Logger emits structured diagnostics. Optional; nil disables logging.
	Logger *slog.Logger
	// Clock supplies the observation time. Optional; nil uses time.Now.
	Clock func() time.Time
	// MaxPagesPerScope bounds pages drained per scope; zero is unbounded.
	// Exceeding it yields a partial snapshot with a quota warning.
	MaxPagesPerScope int
	// MaxRecordsPerScope bounds resources accumulated per scope; zero is unbounded.
	MaxRecordsPerScope int
	// MaxBytesPerScope bounds estimated resource bytes per scope; zero is unbounded.
	MaxBytesPerScope int64

	scopeIndex int
	drained    bool
}

// HasNext reports whether the next Next call would collect a scope instead
// of reporting the batch exhausted. Callers that wrap each scope scan (for
// example with a span) check it first so an exhausted drain never produces
// a phantom trailing unit of work. It performs no validation and never
// advances the drain state.
func (s *Source) HasNext() bool {
	if s == nil || s.drained {
		return false
	}
	return s.scopeIndex < len(s.Config.resolvedScopes())
}

// Next collects the next configured scope generation. It returns ok=false when
// the configured scope batch is exhausted so collector.Service can wait for the
// next poll, then restarts the batch on the following poll.
func (s *Source) Next(ctx context.Context) (CollectedSnapshot, bool, error) {
	if err := s.validate(); err != nil {
		return CollectedSnapshot{}, false, err
	}
	if s.drained {
		s.drained = false
		s.scopeIndex = 0
		return CollectedSnapshot{}, false, nil
	}

	scopes := s.Config.resolvedScopes()
	if s.scopeIndex >= len(scopes) {
		s.drained = true
		return CollectedSnapshot{}, false, nil
	}
	scopeCfg := scopes[s.scopeIndex]
	s.scopeIndex++
	if s.scopeIndex >= len(scopes) {
		s.drained = true
	}

	collected, err := s.collectScope(ctx, scopeCfg)
	if err != nil {
		return CollectedSnapshot{}, false, err
	}
	return collected, true, nil
}

// collectScope drains every page for one scope, fences the generation, and
// builds the deterministic envelope set for durable commit.
func (s *Source) collectScope(ctx context.Context, scopeCfg ScopeConfig) (CollectedSnapshot, error) {
	observedAt := s.now()
	generationID := scopeCfg.GenerationID
	if generationID == "" {
		generationID = deriveGenerationID(scopeCfg.ScopeID, observedAt)
	}

	tracker := s.tracker()
	if err := tracker.Accept(scopeCfg.ScopeID, generationID, scopeCfg.FencingToken); err != nil {
		if errors.Is(err, gcpcloud.ErrStaleGeneration) {
			return s.staleGeneration(ctx, scopeCfg, generationID, observedAt)
		}
		return CollectedSnapshot{}, fmt.Errorf("fence gcp generation for parent scope kind %q: %w", scopeCfg.ParentScopeKind, err)
	}

	boundary := s.boundary(scopeCfg, generationID, observedAt)
	generation := gcpcloud.NewGeneration(boundary, s.RedactionKey)

	resources, err := s.drainPages(ctx, scopeCfg, generation)
	if err != nil {
		s.recordClaim(ctx, catalog.ClaimStatusFailed)
		return CollectedSnapshot{}, err
	}
	if err := s.drainTagPages(ctx, scopeCfg, generation, resources); err != nil {
		s.recordClaim(ctx, catalog.ClaimStatusFailed)
		return CollectedSnapshot{}, err
	}

	envelopes, err := generation.Build()
	if err != nil {
		s.recordClaim(ctx, catalog.ClaimStatusFailed)
		return CollectedSnapshot{}, fmt.Errorf("build gcp generation for parent scope kind %q: %w", scopeCfg.ParentScopeKind, err)
	}

	s.recordEmission(ctx, scopeCfg, envelopes, generation.Boundary(), observedAt)
	if generation.WarningCount() > 0 {
		s.recordClaim(ctx, catalog.ClaimStatusPartial)
	} else {
		s.recordClaim(ctx, catalog.ClaimStatusSucceeded)
	}
	s.logScope(ctx, scopeCfg, generation)

	scopeValue, generationValue := s.scopeAndGeneration(scopeCfg, generationID, observedAt)
	generationValue.FreshnessHint = ContentDigest(envelopes)
	return CollectedSnapshot{Scope: scopeValue, Generation: generationValue, Envelopes: envelopes, Partial: generation.WarningCount() > 0}, nil
}

// scopeSourceURI names the Cloud Asset Inventory collection scope a drain
// reads: the assets.list endpoint qualified by the parent scope id, falling
// back to the bare endpoint when the scope carries no parent identity. It
// mirrors the warning observations' "cai://assets.list" base so resource and
// warning facts share one source family.
func scopeSourceURI(scopeCfg ScopeConfig) string {
	if parent := strings.TrimSpace(scopeCfg.ParentScopeID); parent != "" {
		return "cai://assets.list/" + parent
	}
	return "cai://assets.list"
}

// stampSourceURI fills a blank resource observation source URI with the
// collection-scope URI so the SDK host validator — which requires every fact
// source_ref.uri — accepts the result (eshu-hq/eshu#8856: blank URIs failed
// every run terminally once generation binding landed). An extractor-set URI
// wins; the stamp never overwrites one.
func stampSourceURI(resources []gcpcloud.ResourceObservation, scopeCfg ScopeConfig) {
	uri := scopeSourceURI(scopeCfg)
	for i := range resources {
		if strings.TrimSpace(resources[i].SourceURI) == "" {
			resources[i].SourceURI = uri
		}
	}
}

// drainPages walks every page for a scope through the provider, resuming from
// each page's continuation token until the scope is drained. A continuation
// token that the provider cannot resume becomes a page_token_expired warning so
// partial coverage is durable evidence, not silent truncation.
func (s *Source) drainPages(
	ctx context.Context,
	scopeCfg ScopeConfig,
	generation *gcpcloud.Generation,
) ([]gcpcloud.ResourceObservation, error) {
	token := ""
	resources := map[string]gcpcloud.ResourceObservation{}
	pageCount := 0
	var byteCount int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if token != "" {
			s.recordPageTokenResume(ctx, scopeCfg.ParentScopeKind)
		}
		page, err := s.Provider.FetchPage(ctx, PageRequest{Scope: scopeCfg, PageToken: token})
		if err != nil {
			if errors.Is(err, errPageTokenNotFound) {
				generation.AddWarning(s.expiredTokenWarning(scopeCfg, generation))
				s.recordWarning(ctx, catalog.WarningKindPageTokenExpired, catalog.OutcomePartial)
				return resourceList(resources), nil
			}
			var warning ProviderWarning
			if errors.As(err, &warning) {
				generation.AddWarning(s.providerWarning(scopeCfg, generation, warning))
				s.recordWarning(ctx, warning.WarningKind, warning.Outcome)
				return resourceList(resources), nil
			}
			return nil, fmt.Errorf("fetch gcp page for parent scope kind %q: %w", scopeCfg.ParentScopeKind, err)
		}
		s.recordPage(ctx, scopeCfg.ParentScopeKind)
		pageCount++
		generation.ObserveReadTime(page.ReadTime)
		byteCount += pageByteEstimate(page.Resources)
		stampSourceURI(page.Resources, scopeCfg)
		if addErr := generation.AddPage(page.Resources); addErr != nil {
			return nil, fmt.Errorf("accumulate gcp page for parent scope kind %q: %w", scopeCfg.ParentScopeKind, addErr)
		}
		s.recordAttributeExtractions(ctx, page.Resources)
		for _, resource := range page.Resources {
			if key := resourceCollectionKey(resource); key != "" {
				resources[key] = resource
			}
		}
		if s.budgetExceeded(pageCount, len(resources), byteCount) && page.NextPageToken != "" {
			generation.AddWarning(s.budgetWarning(scopeCfg, generation))
			s.recordWarning(ctx, catalog.WarningKindQuota, catalog.OutcomePartial)
			return resourceList(resources), nil
		}
		token = page.NextPageToken
		if token == "" {
			return resourceList(resources), nil
		}
	}
}

func (s *Source) budgetExceeded(pages, records int, bytes int64) bool {
	if s.MaxPagesPerScope > 0 && pages >= s.MaxPagesPerScope {
		return true
	}
	if s.MaxRecordsPerScope > 0 && records >= s.MaxRecordsPerScope {
		return true
	}
	if s.MaxBytesPerScope > 0 && bytes >= s.MaxBytesPerScope {
		return true
	}
	return false
}

// pageByteEstimate approximates the serialized fact bytes one page will
// produce: the resource fact plus its relationship, IAM, DNS, and image
// facts and the extracted attributes. It deliberately over-counts (raw
// strings plus marshalled maps) so an oversized scope stops paging early
// instead of accumulating every page in memory.
func pageByteEstimate(resources []gcpcloud.ResourceObservation) int64 {
	var total int64
	for _, r := range resources {
		total += int64(len(r.Name) + len(r.AssetType) + len(r.DisplayName) + len(r.State) + len(r.Location) +
			len(r.ServiceAccountEmail) + len(r.SourceURI) + len(r.SourceRecordID) + len(r.ExtensionVersion))
		for _, ancestor := range r.Ancestors {
			total += int64(len(ancestor))
		}
		for k, v := range r.Labels {
			total += int64(len(k) + len(v))
		}
		for k, v := range r.LabelFingerprint {
			total += int64(len(k) + len(v))
		}
		for _, binding := range r.IAMPolicyBindings {
			total += int64(len(binding.Role) + len(binding.ConditionFingerprintInput))
			for _, member := range binding.Members {
				total += int64(len(member))
			}
		}
		for _, rel := range r.Relationships {
			total += int64(len(rel.RelationshipType) + len(rel.SourceFullResourceName) + len(rel.TargetFullResourceName) + len(rel.TargetAssetType))
		}
		for _, dns := range r.DNSRecords {
			total += int64(len(dns.ManagedZoneFullResourceName) + len(dns.RecordType) + len(dns.RecordName) + len(dns.SourceURI))
			for _, target := range dns.Targets {
				total += int64(len(target))
			}
		}
		for _, image := range r.ImageReferences {
			total += int64(len(image.OwningFullResourceName) + len(image.ImageReference) + len(image.ImageDigest) +
				len(image.ContainerName) + len(image.SourceKind) + len(image.WorkloadName))
		}
		for _, anchor := range r.CorrelationAnchors {
			total += int64(len(anchor))
		}
		if raw, err := json.Marshal(r.Attributes); err == nil {
			total += int64(len(raw))
		}
		if raw, err := json.Marshal(r.Extension); err == nil {
			total += int64(len(raw))
		}
	}
	return total
}

func (s *Source) budgetWarning(scopeCfg ScopeConfig, generation *gcpcloud.Generation) gcpcloud.WarningObservation {
	return gcpcloud.WarningObservation{
		Boundary:    generation.Boundary(),
		WarningKind: catalog.WarningKindQuota,
		Outcome:     catalog.OutcomePartial,
		Reason:      "streaming budget exceeded during paging",
		Retryable:   true,
		SourceURI:   "cai://assets.list",
	}
}

// staleGeneration emits a single stale warning fact for a fenced-out scan so a
// rejected generation produces durable partial-coverage evidence instead of
// silently replacing or dropping current facts.
func (s *Source) staleGeneration(
	ctx context.Context,
	scopeCfg ScopeConfig,
	generationID string,
	observedAt time.Time,
) (CollectedSnapshot, error) {
	boundary := s.boundary(scopeCfg, generationID, observedAt)
	warning := gcpcloud.WarningObservation{
		Boundary:    boundary,
		WarningKind: catalog.WarningKindStale,
		Outcome:     catalog.OutcomeStale,
		Reason:      "generation rejected by newer fencing token",
	}
	envelope, err := gcpcloud.NewCollectionWarningEnvelope(warning)
	if err != nil {
		return CollectedSnapshot{}, fmt.Errorf("build gcp stale warning for parent scope kind %q: %w", scopeCfg.ParentScopeKind, err)
	}
	canonicalEnvelope, err := gcpcloud.NewCanonicalCloudWarningEnvelope(warning)
	if err != nil {
		return CollectedSnapshot{}, fmt.Errorf("build canonical stale warning for parent scope kind %q: %w", scopeCfg.ParentScopeKind, err)
	}
	envelopes := []gcpcloud.Envelope{envelope, canonicalEnvelope}
	s.recordWarning(ctx, catalog.WarningKindStale, catalog.OutcomeStale)
	s.recordFactsEmitted(ctx, gcpcloud.GCPCollectionWarningFactKind, scopeCfg.ParentScopeKind, 1)
	s.recordFactsEmitted(ctx, gcpcloud.CloudWarningFactKind, scopeCfg.ParentScopeKind, 1)
	s.recordClaim(ctx, catalog.ClaimStatusPartial)

	scopeValue, generationValue := s.scopeAndGeneration(scopeCfg, generationID, observedAt)
	generationValue.FreshnessHint = ContentDigest(envelopes)
	return CollectedSnapshot{Scope: scopeValue, Generation: generationValue, Envelopes: envelopes, Partial: true}, nil
}

func (s *Source) expiredTokenWarning(scopeCfg ScopeConfig, generation *gcpcloud.Generation) gcpcloud.WarningObservation {
	return gcpcloud.WarningObservation{
		Boundary:    generation.Boundary(),
		WarningKind: catalog.WarningKindPageTokenExpired,
		Outcome:     catalog.OutcomePartial,
		Reason:      "continuation token could not be resumed",
		Retryable:   true,
		SourceURI:   "cai://assets.list",
	}
}

func (s *Source) providerWarning(
	scopeCfg ScopeConfig,
	generation *gcpcloud.Generation,
	warning ProviderWarning,
) gcpcloud.WarningObservation {
	sourceURI := warning.SourceURI
	if sourceURI == "" {
		sourceURI = "cai://assets.list"
	}
	return gcpcloud.WarningObservation{
		Boundary:    generation.Boundary(),
		WarningKind: warning.WarningKind,
		Outcome:     warning.Outcome,
		Reason:      warning.Reason,
		Retryable:   warning.Retryable,
		HiddenCount: warning.HiddenCount,
		SourceURI:   sourceURI,
	}
}

func (s *Source) boundary(scopeCfg ScopeConfig, generationID string, observedAt time.Time) gcpcloud.Boundary {
	return gcpcloud.Boundary{
		CollectorInstanceID: s.Config.CollectorInstanceID,
		ParentScopeKind:     scopeCfg.ParentScopeKind,
		ParentScopeID:       scopeCfg.ParentScopeID,
		AssetTypeFamily:     scopeCfg.AssetTypeFamily,
		ContentFamily:       scopeCfg.ContentFamily,
		LocationBucket:      scopeCfg.LocationBucket,
		ScopeID:             scopeCfg.ScopeID,
		GenerationID:        generationID,
		FencingToken:        scopeCfg.FencingToken,
		ObservedAt:          observedAt,
	}
}

func (s *Source) scopeAndGeneration(
	scopeCfg ScopeConfig,
	generationID string,
	observedAt time.Time,
) (ScopeInfo, GenerationInfo) {
	scopeValue := ScopeInfo{
		ScopeID:       scopeCfg.ScopeID,
		SourceSystem:  catalog.CollectorKind,
		ScopeKind:     "account", // was scope.KindAccount
		CollectorKind: "gcp",     // was scope.CollectorGCP
		PartitionKey:  scopeCfg.ScopeID,
		Metadata: map[string]string{
			"collector_instance_id": s.Config.CollectorInstanceID,
			"parent_scope_kind":     string(scopeCfg.ParentScopeKind),
			"asset_type_family":     scopeCfg.AssetTypeFamily,
			"content_family":        scopeCfg.ContentFamily,
			"content_families":      strings.Join(scopeCfg.ContentFamilies, ","),
			"location_bucket":       scopeCfg.LocationBucket,
		},
	}
	generationValue := GenerationInfo{
		GenerationID: generationID,
		ScopeID:      scopeCfg.ScopeID,
		ObservedAt:   observedAt,
		IngestedAt:   observedAt,
		Status:       "pending",  // was scope.GenerationStatusPending
		TriggerKind:  "snapshot", // was scope.TriggerKindSnapshot
	}
	return scopeValue, generationValue
}

func (s *Source) tracker() *gcpcloud.GenerationTracker {
	if s.Tracker == nil {
		s.Tracker = gcpcloud.NewGenerationTracker()
	}
	return s.Tracker
}

func (s *Source) validate() error {
	if err := s.Config.Validate(); err != nil {
		return err
	}
	if s.Provider == nil {
		return errors.New("gcp collector page provider is required")
	}
	if s.RedactionKey.IsZero() {
		return errors.New("gcp collector redaction key is required")
	}
	for _, scopeCfg := range s.Config.resolvedScopes() {
		if len(tagSourceKinds(scopeCfg)) > 0 && s.TagProvider == nil {
			return errors.New("gcp collector tag provider is required when direct or effective tags are enabled")
		}
	}
	return nil
}

func (s *Source) now() time.Time {
	if s.Clock != nil {
		return s.Clock().UTC()
	}
	return time.Now().UTC()
}

func deriveGenerationID(scopeID string, observedAt time.Time) string {
	return stableID("GCPGeneration", map[string]any{
		"observed_at": observedAt.UTC().Format(time.RFC3339Nano),
		"scope_id":    scopeID,
	})
}
