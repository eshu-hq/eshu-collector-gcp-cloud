// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpruntime

import (
	"fmt"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud"
	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
)

// Config is the declarative GCP cloud collector runtime configuration. It names
// the collector instance, the bounded parent scopes to scan, and the read-only
// credential references by NAME only. It never carries credential material,
// secret values, or live endpoint authentication.
type Config struct {
	// CollectorInstanceID is the configured runtime instance that owns target
	// policy and credential environment. It is required.
	CollectorInstanceID string
	// PollInterval is the source poll cadence. Zero selects the catalog-leaf
	// DefaultPollInterval.
	PollInterval time.Duration
	// Scopes is the bounded set of parent scopes the instance is authorized to
	// scan. It must be non-empty.
	Scopes []ScopeConfig
}

// ScopeConfig declares one bounded GCP collector scope: a Cloud Asset Inventory
// parent scope plus the asset, content, and location shard identity. It carries
// the read-only credential reference by name only.
type ScopeConfig struct {
	// ScopeID is the stable Eshu scope id for the shard. It is derived from the
	// parent scope and shard family when empty.
	ScopeID string
	// ParentScopeKind is the bounded CAI parent scope kind.
	ParentScopeKind gcpcloud.ParentScopeKind
	// ParentScopeID is the provider parent identifier (organization number,
	// folder number, or project id). It is source evidence, never a telemetry
	// label.
	ParentScopeID string
	// AssetTypeFamily is the bounded asset family for the shard. Defaults to
	// "mixed" when empty.
	AssetTypeFamily string
	// ContentFamily is the bounded CAI content family for the shard. Defaults to
	// "resource" when empty.
	ContentFamily string
	// ContentFamilies lists multiple CAI content families for one target. When
	// set it takes precedence over ContentFamily and the scope expands to one
	// shard per family; ContentFamily is retained as the first family.
	ContentFamilies []string
	// QuotaProjectID is sent as x-goog-user-project on CAI and tag requests.
	QuotaProjectID string
	// LocationBucket is the bounded location bucket for the shard. Defaults to
	// "global" when empty.
	LocationBucket string
	// GenerationID is the collector- or coordinator-assigned id for one bounded
	// scan. When empty the source derives a deterministic per-poll generation id.
	GenerationID string
	// FencingToken fences the scope's generation so a stale scan cannot replace
	// current facts. It must be positive.
	FencingToken int64
	// CredentialRef names the read-only credential the PageProvider resolves out
	// of band. It is a name only; no secret material is stored here. It is
	// required so the runtime never falls back to ambient credentials silently.
	CredentialRef string
	// DirectTagsEnabled opts this scope into Resource Manager tagBindings.list
	// calls for directly attached tags.
	DirectTagsEnabled bool
	// EffectiveTagsEnabled opts this scope into Resource Manager
	// effectiveTags.list calls for inherited/effective tags.
	EffectiveTagsEnabled bool
}

// Validate checks the config has the minimum declarative identity to run.
func (c Config) Validate() error {
	if strings.TrimSpace(c.CollectorInstanceID) == "" {
		return fmt.Errorf("gcp collector instance id is required")
	}
	if len(c.Scopes) == 0 {
		return fmt.Errorf("gcp collector requires at least one configured scope")
	}
	for i, scope := range c.Scopes {
		if err := validateScopeFamilies(scope); err != nil {
			return fmt.Errorf("gcp collector scope %d: %w", i, err)
		}
	}
	seen := make(map[string]struct{})
	for i, resolved := range c.resolvedScopes() {
		if err := resolved.validate(); err != nil {
			return fmt.Errorf("gcp collector scope %d: %w", i, err)
		}
		if _, dup := seen[resolved.ScopeID]; dup {
			return fmt.Errorf("gcp collector scope %d: duplicate scope_id", i)
		}
		seen[resolved.ScopeID] = struct{}{}
	}
	return nil
}

// ResolvedScopes returns the configured scopes with bounded shard families and a
// derived scope id filled in. Callers that build a PageProvider use it so the
// provider serves the same scope identity the Source observes.
func (c Config) ResolvedScopes() []ScopeConfig {
	return c.resolvedScopes()
}

// validateScopeFamilies rejects blank or unsupported content families,
// unsupported asset_type_family values, and an explicit scope id combined with
// multiple families. It reads the raw configured values, because defaults would
// silently drop blank entries.
func validateScopeFamilies(scope ScopeConfig) error {
	if trimmed := strings.TrimSpace(scope.AssetTypeFamily); trimmed != "" && !ValidAssetTypeFamily(trimmed) {
		return fmt.Errorf("unsupported asset_type_family")
	}
	raw := scope.ContentFamilies
	if len(raw) == 0 && strings.TrimSpace(scope.ContentFamily) != "" {
		raw = []string{scope.ContentFamily}
	}
	for _, entry := range raw {
		for _, part := range strings.Split(entry, ",") {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				return fmt.Errorf("content_families must not contain blank entries")
			}
			if !ValidContentFamily(trimmed) {
				return fmt.Errorf("unsupported content_family %q", trimmed)
			}
		}
	}
	if strings.TrimSpace(scope.ScopeID) != "" && len(normalizeContentFamilies(scope)) > 1 {
		return fmt.Errorf("explicit scope_id cannot be combined with multiple content_families")
	}
	return nil
}

// resolvedScopes returns the configured scopes with defaults applied so the
// source and provider observe identical scope identity.
func (c Config) resolvedScopes() []ScopeConfig {
	resolved := make([]ScopeConfig, 0, len(c.Scopes))
	for i := range c.Scopes {
		base := c.Scopes[i].withDefaults()
		// Tag APIs read per-resource state, so one shard per target owns
		// them: the resource shard when present, else the first shard.
		// Other shards carry the flags off so a multi-family target
		// fetches tags once instead of once per family.
		tagShard := 0
		for j, family := range base.ContentFamilies {
			if NormalizeContentFamily(family) == "resource" {
				tagShard = j
				break
			}
		}
		for j, family := range base.ContentFamilies {
			shard := base
			shard.ContentFamily = family
			if len(base.ContentFamilies) > 1 && j != tagShard {
				shard.DirectTagsEnabled = false
				shard.EffectiveTagsEnabled = false
			}
			shard.ScopeID = DeriveScopeID(shard.ParentScopeKind, shard.ParentScopeID, shard.AssetTypeFamily, shard.ContentFamily, shard.LocationBucket)
			// An explicit ScopeID is honored only for a single-family scope.
			if len(base.ContentFamilies) == 1 && strings.TrimSpace(c.Scopes[i].ScopeID) != "" {
				shard.ScopeID = strings.TrimSpace(c.Scopes[i].ScopeID)
			}
			resolved = append(resolved, shard)
		}
	}
	return resolved
}

// NormalizeContentFamily returns the bounded lower-snake form of a CAI content family.
func NormalizeContentFamily(family string) string {
	return strings.ToLower(strings.ReplaceAll(strings.TrimSpace(family), "-", "_"))
}

// ValidContentFamily reports whether family is a supported CAI content family.
func ValidContentFamily(family string) bool {
	switch strings.ToUpper(NormalizeContentFamily(family)) {
	case "RESOURCE", "IAM_POLICY", "RELATIONSHIP", "ORG_POLICY", "ACCESS_POLICY", "OS_INVENTORY":
		return true
	default:
		return false
	}
}

// ValidAssetTypeFamily reports whether family belongs to the closed vocabulary
// of bounded GCP Cloud Asset Inventory asset families supported by this
// collector ("mixed" or one of the supported GCP service families). Keeping
// this set finite guarantees telemetry labels and scope logs never carry
// unbounded host-controlled values such as project IDs or resource paths.
func ValidAssetTypeFamily(family string) bool {
	switch strings.TrimSpace(family) {
	case "mixed",
		"alloydb",
		"apigateway",
		"apikeys",
		"appengine",
		"artifactregistry",
		"bigquery",
		"bigqueryconnection",
		"bigquerydatatransfer",
		"bigtableadmin",
		"certificatemanager",
		"cloudbuild",
		"cloudfunctions",
		"cloudkms",
		"cloudresourcemanager",
		"cloudscheduler",
		"cloudtasks",
		"composer",
		"compute",
		"container",
		"dataflow",
		"dataform",
		"dataplex",
		"dataproc",
		"developerconnect",
		"dns",
		"eventarc",
		"file",
		"firebase",
		"firebaserules",
		"firestore",
		"iam",
		"identitytoolkit",
		"logging",
		"memcache",
		"orgpolicy",
		"pubsub",
		"recaptchaenterprise",
		"redis",
		"run",
		"secretmanager",
		"sourcerepo",
		"spanner",
		"sqladmin",
		"storage",
		"vpcaccess",
		"workflows":
		return true
	default:
		return false
	}
}

func normalizeContentFamilies(scope ScopeConfig) []string {
	// Legacy single content_family keeps its configured case, because the
	// derived scope id embeds the family verbatim and existing scope ids
	// must not move when a config predates content_families.
	if len(scope.ContentFamilies) == 0 {
		if legacy := strings.TrimSpace(scope.ContentFamily); legacy != "" && !strings.Contains(legacy, ",") {
			return []string{legacy}
		}
	}
	raw := scope.ContentFamilies
	if len(raw) == 0 && strings.TrimSpace(scope.ContentFamily) != "" {
		raw = []string{scope.ContentFamily}
	}
	if len(raw) == 0 {
		raw = []string{"resource"}
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(raw))
	for _, f := range raw {
		for _, part := range strings.Split(f, ",") {
			n := NormalizeContentFamily(part)
			if n == "" {
				continue
			}
			if _, dup := seen[n]; dup {
				continue
			}
			seen[n] = struct{}{}
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		out = []string{"resource"}
	}
	return out
}

// withDefaults returns a copy of the scope with bounded shard families and a
// derived scope id filled in. It never mutates credential or parent identity.
func (s ScopeConfig) withDefaults() ScopeConfig {
	out := s
	out.AssetTypeFamily = firstNonEmpty(strings.TrimSpace(s.AssetTypeFamily), "mixed")
	out.ContentFamilies = normalizeContentFamilies(s)
	out.ContentFamily = out.ContentFamilies[0]
	out.QuotaProjectID = strings.TrimSpace(s.QuotaProjectID)
	out.LocationBucket = firstNonEmpty(strings.TrimSpace(s.LocationBucket), "global")
	out.ParentScopeID = strings.TrimSpace(s.ParentScopeID)
	out.CredentialRef = strings.TrimSpace(s.CredentialRef)
	out.GenerationID = strings.TrimSpace(s.GenerationID)
	if strings.TrimSpace(out.ScopeID) == "" {
		out.ScopeID = DeriveScopeID(out.ParentScopeKind, out.ParentScopeID, out.AssetTypeFamily, out.ContentFamily, out.LocationBucket)
	} else {
		out.ScopeID = strings.TrimSpace(out.ScopeID)
	}
	return out
}

// validate checks a defaults-applied scope has the durable identity the
// envelope builder requires.
func (s ScopeConfig) validate() error {
	switch {
	case !s.ParentScopeKind.Valid():
		return fmt.Errorf("invalid parent_scope_kind %q", s.ParentScopeKind)
	case s.ParentScopeID == "":
		return fmt.Errorf("parent_scope_id is required")
	case s.CredentialRef == "":
		return fmt.Errorf("credential_ref is required (read-only credential name)")
	case s.FencingToken <= 0:
		return fmt.Errorf("fencing_token must be positive")
	case s.ScopeID == "":
		return fmt.Errorf("scope_id could not be derived")
	case len(s.ContentFamilies) == 0:
		return fmt.Errorf("content_families must list at least one family")
	default:
		return nil
	}
}

// DeriveScopeID builds the stable Eshu scope id for a bounded GCP shard in the
// contract form gcp:<parent_kind>:<parent_id>:<asset_family>:<content_family>:<location_bucket>.
func DeriveScopeID(kind gcpcloud.ParentScopeKind, parentID, assetFamily, contentFamily, locationBucket string) string {
	return strings.Join([]string{
		catalog.CollectorKind,
		string(kind),
		strings.TrimSpace(parentID),
		strings.TrimSpace(assetFamily),
		strings.TrimSpace(contentFamily),
		strings.TrimSpace(locationBucket),
	}, ":")
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
