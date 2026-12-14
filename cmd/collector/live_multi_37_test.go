// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"testing"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpruntime"
)

func TestParseLiveScopeMultiFamiliesTagsQuota(t *testing.T) {
	t.Parallel()
	parsed, err := parseLiveConfig(map[string]any{
		"collector_instance_id": "gcp-cloud-primary",
		"scopes": []any{map[string]any{
			"parent_scope_kind": "organization", "parent_scope_id": "123", "credential_ref": "sa",
			"content_families":    []any{"RESOURCE", "IAM_POLICY", "RELATIONSHIP"},
			"direct_tags_enabled": true, "effective_tags_enabled": true, "quota_project_id": "quota-proj",
		}},
	})
	if err != nil {
		t.Fatalf("parseLiveConfig: %v", err)
	}
	if len(parsed.Scopes) != 1 {
		t.Fatalf("scopes = %d", len(parsed.Scopes))
	}
	s := parsed.Scopes[0]
	if len(s.ContentFamilies) != 3 || !s.DirectTagsEnabled || !s.EffectiveTagsEnabled || s.QuotaProjectID != "quota-proj" {
		t.Fatalf("scope = %#v", s)
	}
	cfg := gcpruntime.Config{CollectorInstanceID: "gcp-cloud-primary", Scopes: parsed.Scopes}
	if got := len(cfg.ResolvedScopes()); got != 3 {
		t.Fatalf("resolved = %d want 3", got)
	}
	// Backwards compat single content_family.
	parsed2, err := parseLiveConfig(map[string]any{
		"collector_instance_id": "gcp-cloud-primary",
		"scopes":                []any{map[string]any{"parent_scope_kind": "project", "parent_scope_id": "p", "credential_ref": "sa", "content_family": "resource"}},
	})
	if err != nil || len(parsed2.Scopes) != 1 || parsed2.Scopes[0].ContentFamily != "resource" {
		t.Fatalf("single parse = %#v err=%v", parsed2, err)
	}
	// Malformed types fail closed.
	for name, scope := range map[string]map[string]any{
		"families non-string": {"parent_scope_kind": "project", "parent_scope_id": "p", "credential_ref": "sa", "content_families": []any{1.0}},
		"tags non-bool":       {"parent_scope_kind": "project", "parent_scope_id": "p", "credential_ref": "sa", "direct_tags_enabled": "yes"},
	} {
		if _, err := parseLiveScope(scope); err == nil {
			t.Fatalf("%s: want error", name)
		}
	}
}

func TestNestedLiveHelpersStringForms(t *testing.T) {
	t.Parallel()
	got, err := nestedOptionalStringSlice(map[string]any{"content_families": "RESOURCE,IAM_POLICY"}, "content_families")
	if err != nil || len(got) != 2 {
		t.Fatalf("comma form = %v %v", got, err)
	}
	if got, err := nestedOptionalStringSlice(map[string]any{}, "content_families"); err != nil || got != nil {
		t.Fatalf("missing form = %v %v", got, err)
	}
	if v, present, err := nestedOptionalBool(map[string]any{"direct_tags_enabled": true}, "direct_tags_enabled"); err != nil || !present || !v {
		t.Fatalf("bool form = %v %v %v", v, present, err)
	}
	scope, err := parseLiveScope(map[string]any{"parent_scope_kind": "folder", "parent_scope_id": "99", "credential_ref": "sa", "content_families": "RESOURCE,RELATIONSHIP"})
	if err != nil || len(scope.ContentFamilies) != 2 {
		t.Fatalf("scope comma families = %#v %v", scope, err)
	}
}
