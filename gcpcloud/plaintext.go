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
// group members always return false so they stay fingerprint-only. Matching
// is case-insensitive and fail-closed: only service accounts, workload
// identity pool principals, the public pseudo-members, domains, and legacy
// project role groups with a non-empty suffix qualify. Workforce identity
// pools and Google group principal sets name people, so they never qualify.
func IsNonPIIMemberPrincipal(member string) bool {
	trimmed := strings.TrimSpace(member)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if after, ok := strings.CutPrefix(lower, "deleted:"); ok {
		lower = after
	}
	switch lower {
	case "allusers", "allauthenticatedusers":
		return true
	}
	if IsSensitiveText(trimmed) {
		return false
	}
	// Workforce pools and goog group sets carry human identities even when
	// they wear a principal or principalSet scheme.
	if strings.Contains(lower, "workforcepools") || strings.HasPrefix(lower, "principalset://goog/group/") {
		return false
	}
	switch {
	case strings.HasPrefix(lower, "serviceaccount:"):
		return strings.TrimSpace(strings.TrimPrefix(lower, "serviceaccount:")) != ""
	case strings.HasPrefix(lower, "principal://"), strings.HasPrefix(lower, "principalset://"):
		return isWorkloadIdentityPrincipal(lower)
	case strings.HasPrefix(lower, "domain:"):
		return strings.TrimSpace(strings.TrimPrefix(lower, "domain:")) != ""
	case strings.HasPrefix(lower, "projectowner:"):
		return strings.TrimSpace(strings.TrimPrefix(lower, "projectowner:")) != ""
	case strings.HasPrefix(lower, "projecteditor:"):
		return strings.TrimSpace(strings.TrimPrefix(lower, "projecteditor:")) != ""
	case strings.HasPrefix(lower, "projectviewer:"):
		return strings.TrimSpace(strings.TrimPrefix(lower, "projectviewer:")) != ""
	default:
		return false
	}
}

// isWorkloadIdentityPrincipal reports whether a lower-cased principal or
// principalSet member names a workload identity pool subject under a numeric
// project: iam.googleapis.com/projects/<number>/locations/global/
// workloadIdentityPools/<pool>/... Anything else, including workforce pools,
// fails closed.
func isWorkloadIdentityPrincipal(lower string) bool {
	rest := lower
	if after, ok := strings.CutPrefix(rest, "principalset://"); ok {
		rest = after
	} else if after, ok := strings.CutPrefix(rest, "principal://"); ok {
		rest = after
	} else {
		return false
	}
	afterProjects, ok := strings.CutPrefix(rest, "iam.googleapis.com/projects/")
	if !ok {
		return false
	}
	projectNumber, remainder, found := strings.Cut(afterProjects, "/")
	if !found || projectNumber == "" {
		return false
	}
	for _, r := range projectNumber {
		if r < '0' || r > '9' {
			return false
		}
	}
	pool, ok := strings.CutPrefix(remainder, "locations/global/workloadidentitypools/")
	return ok && strings.TrimSpace(strings.Trim(pool, "/")) != ""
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

// dnsTypeSuppressesPlaintext reports whether a record type carries free
// text that must stay fingerprint-only. TXT and SPF values routinely carry
// verification tokens and sender policy text, so both fail closed.
func dnsTypeSuppressesPlaintext(recordType string) bool {
	switch strings.ToUpper(strings.TrimSpace(recordType)) {
	case "TXT", "SPF":
		return true
	default:
		return false
	}
}

// plaintextDNSRecordName returns the plaintext record name, or nil when the
// record type suppresses plaintext or the name itself looks sensitive. The
// fingerprint is always emitted, so suppression loses no join evidence.
func plaintextDNSRecordName(recordType, recordName string) *string {
	if dnsTypeSuppressesPlaintext(recordType) || IsSensitiveText(recordName) {
		return nil
	}
	name := recordName
	return &name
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
	if dnsTypeSuppressesPlaintext(recordType) {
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
	// Split off an optional trailing digest first. A digest is the only
	// place an "@" may appear in an image reference: any "@" left in the
	// prefix is userinfo (with or without a password colon) or a bare
	// email address, and both fail closed.
	prefix := trimmed
	digest := ""
	hasDigest := false
	for _, marker := range []string{"@sha256:", "@sha512:"} {
		if at := strings.LastIndex(prefix, marker); at >= 0 {
			digest = prefix[at+len(marker):]
			prefix = prefix[:at]
			hasDigest = true
			break
		}
	}
	if hasDigest && !isHexDigest(digest) {
		return false
	}
	if strings.Contains(prefix, "@") || prefix == "" || IsSensitiveText(prefix) {
		return false
	}
	return strings.ContainsAny(prefix, "/.:")
}

// isHexDigest reports whether value is non-empty lowercase or uppercase hex,
// the only shape a sha256 or sha512 digest suffix may take.
func isHexDigest(value string) bool {
	if value == "" {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') && (r < 'A' || r > 'F') {
			return false
		}
	}
	return true
}
