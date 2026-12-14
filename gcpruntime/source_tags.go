// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
)

type tagWarningKey struct {
	sourceKind  string
	warningKind string
	outcome     string
}

func (s *Source) drainTagPages(
	ctx context.Context,
	scopeCfg ScopeConfig,
	generation *gcpcloud.Generation,
	resources []gcpcloud.ResourceObservation,
) error {
	if s.TagProvider == nil || len(resources) == 0 {
		return nil
	}
	warnings := make(map[tagWarningKey]gcpcloud.WarningObservation)
	for _, resource := range resources {
		for _, sourceKind := range tagSourceKinds(scopeCfg) {
			if err := s.drainTagSource(ctx, scopeCfg, generation, resource, sourceKind, warnings); err != nil {
				return err
			}
		}
	}
	if len(warnings) == 0 {
		return nil
	}
	keys := make([]tagWarningKey, 0, len(warnings))
	for k := range warnings {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].sourceKind != keys[j].sourceKind {
			return keys[i].sourceKind < keys[j].sourceKind
		}
		if keys[i].warningKind != keys[j].warningKind {
			return keys[i].warningKind < keys[j].warningKind
		}
		return keys[i].outcome < keys[j].outcome
	})
	for _, k := range keys {
		obs := warnings[k]
		generation.AddWarning(obs)
		s.recordWarning(ctx, obs.WarningKind, obs.Outcome)
	}
	return nil
}

func (s *Source) drainTagSource(
	ctx context.Context,
	scopeCfg ScopeConfig,
	generation *gcpcloud.Generation,
	resource gcpcloud.ResourceObservation,
	sourceKind string,
	warnings map[tagWarningKey]gcpcloud.WarningObservation,
) error {
	token := ""
	tags := map[string]string{}
	inheritance := map[string]string{}
	sourceURI := ""
	for {
		if token != "" {
			s.recordPageTokenResume(ctx, scopeCfg.ParentScopeKind)
		}
		page, err := s.TagProvider.FetchTagPage(ctx, TagRequest{
			Scope:            scopeCfg,
			FullResourceName: resource.Name,
			AssetType:        resource.AssetType,
			SourceKind:       sourceKind,
			PageToken:        token,
		})
		if err != nil {
			var warning ProviderWarning
			if errors.As(err, &warning) {
				s.addTagObservation(generation, resource, sourceKind, tags, inheritance, sourceURI)
				s.accumulateTagWarning(scopeCfg, generation, sourceKind, warning, warnings)
				return nil
			}
			return fmt.Errorf("fetch gcp %s tags for parent scope kind %q: %w", sourceKind, scopeCfg.ParentScopeKind, err)
		}
		if sourceURI == "" {
			sourceURI = strings.TrimSpace(page.SourceURI)
		}
		for key, value := range page.Tags {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			tags[key] = value
		}
		for key, state := range page.InheritanceState {
			key = strings.TrimSpace(key)
			if key == "" {
				continue
			}
			inheritance[key] = state
		}
		token = strings.TrimSpace(page.NextPageToken)
		if token == "" {
			s.addTagObservation(generation, resource, sourceKind, tags, inheritance, sourceURI)
			return nil
		}
	}
}

func (s *Source) accumulateTagWarning(
	scopeCfg ScopeConfig,
	generation *gcpcloud.Generation,
	sourceKind string,
	warning ProviderWarning,
	warnings map[tagWarningKey]gcpcloud.WarningObservation,
) {
	key := tagWarningKey{
		sourceKind:  sourceKind,
		warningKind: warning.WarningKind,
		outcome:     warning.Outcome,
	}
	delta := warning.HiddenCount
	if delta <= 0 {
		delta = 1
	}
	if existing, ok := warnings[key]; ok {
		existing.HiddenCount += delta
		existing.Retryable = existing.Retryable || warning.Retryable
		if strings.TrimSpace(existing.Reason) == "" {
			existing.Reason = warning.Reason
		}
		warnings[key] = existing
		return
	}
	obs := s.providerWarning(scopeCfg, generation, warning)
	obs.HiddenCount = delta
	obs.SourceRecordID = "tags:" + sourceKind + ":" + warning.WarningKind + ":" + warning.Outcome
	warnings[key] = obs
}

func (s *Source) addTagObservation(
	generation *gcpcloud.Generation,
	resource gcpcloud.ResourceObservation,
	sourceKind string,
	tags map[string]string,
	inheritance map[string]string,
	sourceURI string,
) {
	obs, ok := tagObservationFromPage(generation.Boundary(), resource, sourceKind, TagPage{
		Tags:             tags,
		InheritanceState: inheritance,
		SourceURI:        sourceURI,
	})
	if ok {
		generation.AddTagObservation(obs)
	}
}

func resourceList(resources map[string]gcpcloud.ResourceObservation) []gcpcloud.ResourceObservation {
	if len(resources) == 0 {
		return nil
	}
	keys := make([]string, 0, len(resources))
	for key := range resources {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	out := make([]gcpcloud.ResourceObservation, 0, len(keys))
	for _, key := range keys {
		out = append(out, resources[key])
	}
	return out
}

func resourceCollectionKey(resource gcpcloud.ResourceObservation) string {
	name := strings.TrimSpace(resource.Name)
	if name == "" {
		return ""
	}
	return name + "\x00" + strings.TrimSpace(resource.AssetType)
}
