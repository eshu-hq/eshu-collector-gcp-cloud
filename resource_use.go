// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

const (
	// defaultStdoutLimitBytes mirrors the host process runner's default
	// stdout cap: one bounded stdout write per satellite call. The page
	// bound derives from it, so results the satellite emits fit the host
	// intake that reads them.
	defaultStdoutLimitBytes = int64(4 * 1024 * 1024)
	// pageEnvelopeHeadroomBytes reserves wire space around the result for
	// the repeated claim and generation, statuses, and JSON framing.
	pageEnvelopeHeadroomBytes = int64(64 * 1024)
	// defaultMaxPageBytes is the documented single-shot document budget on
	// default caps. Operators who raise the host stdout_limit_bytes raise
	// limits.maxPageBytes to match. Unlike the AWS satellite there is no
	// v1alpha3 continuation: an over-budget document truncates to a
	// partial result with a collection warning instead of paging, and
	// fails terminal with class page-budget-exceeded only when even a
	// warning-only result cannot fit.
	defaultMaxPageBytes = int(defaultStdoutLimitBytes - pageEnvelopeHeadroomBytes)
)

// ResourceUse reports bounded cost for operator dashboards.
type ResourceUse struct {
	// MaxRecordsPerClaim bounds one claim's fact emission.
	MaxRecordsPerClaim int `json:"max_records_per_claim"`
	// MaxPayloadBytes bounds one emitted payload.
	MaxPayloadBytes int `json:"max_payload_bytes"`
	// ClaimTimeoutSeconds bounds one claim's wall time.
	ClaimTimeoutSeconds int `json:"claim_timeout_seconds"`
	// MaxPageBytes bounds the single-shot result document on stdout. It
	// must fit the host's stdout_limit_bytes minus envelope headroom; the
	// default assumes the host default (4 MiB).
	MaxPageBytes int `json:"max_page_bytes"`
}

// DefaultResourceUse is the starting bound. Tune it per source.
func DefaultResourceUse() ResourceUse {
	return ResourceUse{
		MaxRecordsPerClaim:  5000,
		MaxPayloadBytes:     65536,
		ClaimTimeoutSeconds: 300,
		MaxPageBytes:        defaultMaxPageBytes,
	}
}
