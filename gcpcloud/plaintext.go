// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package gcpcloud

import (
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-collector-gcp-cloud/gcpcloud/catalog"
)

// sensitiveTextMarkers are substrings that mark a value or key as likely
// carrying credential material. They fail closed: a match keeps the value
// fingerprint-only.
var sensitiveTextMarkers = []string{
	"secret", "token", "password", "passwd", "credential", "api_key", "apikey",
	"api-key", "private_key", "privatekey", "verification", "verify_code",
	"auth_key", "access_key", "client_secret", "bearer ",
}

// IsSensitiveText reports whether value plausibly carries credential material.
func IsSensitiveText(value string) bool {
	lower := strings.ToLower(value)
	for _, marker := range sensitiveTextMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// IsSensitiveKeyName reports whether a label or attribute key name plausibly
// names credential material.
func IsSensitiveKeyName(key string) bool {
	return IsSensitiveText(key)
}

// IsNonPIIMemberPrincipal reports whether an IAM member names only a
// non-personal principal that may be emitted in plaintext. Personal user and
// group members always return false so they stay fingerprint-only.
func IsNonPIIMemberPrincipal(member string) bool {
	trimmed := strings.TrimSpace(member)
	if trimmed == "" {
		return false
	}
	if after, ok := strings.CutPrefix(trimmed, "deleted:"); ok {
		trimmed = after
	}
	switch trimmed {
	case "allUsers", "allAuthenticatedUsers":
		return true
	}
	if IsSensitiveText(trimmed) {
		return false
	}
	switch {
	case strings.HasPrefix(trimmed, "serviceAccount:"):
		return strings.TrimSpace(strings.TrimPrefix(trimmed, "serviceAccount:")) != ""
	case strings.HasPrefix(trimmed, "principalSet://"):
		return true
	case strings.HasPrefix(trimmed, "principal://iam.googleapis.com/"):
		return true
	case strings.HasPrefix(trimmed, "domain:"):
		return strings.TrimSpace(strings.TrimPrefix(trimmed, "domain:")) != ""
	case strings.HasPrefix(trimmed, "projectOwner:"), strings.HasPrefix(trimmed, "projectEditor:"), strings.HasPrefix(trimmed, "projectViewer:"):
		return true
	default:
		return false
	}
}

// NonPIIMemberPrincipals returns the sorted, de-duplicated, bounded subset of
// members that may be emitted in plaintext. user: and group: members are
// never included.
func NonPIIMemberPrincipals(members []string) []string {
	seen := map[string]struct{}{}
	for _, member := range members {
		trimmed := strings.TrimSpace(member)
		if trimmed == "" || !IsNonPIIMemberPrincipal(trimmed) {
			continue
		}
		seen[trimmed] = struct{}{}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for member := range seen {
		out = append(out, member)
	}
	sort.Strings(out)
	if len(out) > catalog.MaxIAMPolicyMembers {
		out = out[:catalog.MaxIAMPolicyMembers]
	}
	return out
}

// plaintextDNSTargets returns plaintext targets in the same order as the
// sorted raw target list, or nil when plaintext is unsafe. TXT records stay
// fingerprint-only because free text can carry verification values, and any
// sensitive-looking target suppresses plaintext for the whole record so
// target order still matches the fingerprints.
func plaintextDNSTargets(recordType string, sortedRaw []string) []string {
	if len(sortedRaw) == 0 {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(recordType), "TXT") {
		return nil
	}
	for _, target := range sortedRaw {
		if IsSensitiveText(target) {
			return nil
		}
	}
	out := make([]string, len(sortedRaw))
	copy(out, sortedRaw)
	return out
}

// looksLikeImageReference reports whether a candidate string is a plausible
// container image reference rather than credential or free-text material.
func looksLikeImageReference(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || len(trimmed) > 512 {
		return false
	}
	if strings.ContainsAny(trimmed, " \t\r\n") || IsSensitiveText(trimmed) {
		return false
	}
	if strings.Contains(trimmed, "://") {
		return false
	}
	// Reject userinfo-style credentials embedded in a host segment.
	if at := strings.Index(trimmed, "@"); at >= 0 && !strings.Contains(trimmed, "@sha256:") {
		if strings.Contains(trimmed[:at], ":") {
			return false
		}
	}
	return strings.ContainsAny(trimmed, "/.:") || strings.Contains(trimmed, "@sha256:")
}
