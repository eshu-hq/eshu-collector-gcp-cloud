# Configuration

The host request `config` JSON object configures each claim (see [config.example.json](../../config.example.json) for a complete live activation example). A request with `source.input` takes the offline fixture-file path; a request without `source.input` runs live Google Cloud collection and must carry the live fields below.

| Name | Required | Default | What it does |
|---|---|---|---|
| `collector_instance_id` | Yes for live | None | Instance that owns scope policy |
| `scopes` | Yes for live, at least one | None | Bounded Google Cloud scopes this instance may scan |
| `scopes[].parent_scope_kind` | Yes | None | `organization`, `folder`, or `project` |
| `scopes[].parent_scope_id` | Yes | None | Organization number, folder number, or project ID |
| `scopes[].credential_ref` | Yes | None | Logical name of the read-only credential; never a secret value |
| `scopes[].asset_type_family` | No | `mixed` | Asset family shard for the scope |
| `scopes[].content_family` | No | `resource` | Single CAI content family shard (legacy form) |
| `scopes[].content_families` | No | `resource` | One or more CAI content families (`RESOURCE`, `IAM_POLICY`, `RELATIONSHIP`, `ORG_POLICY`, `ACCESS_POLICY`, `OS_INVENTORY`); expands to one shard per family and takes precedence over `content_family` |
| `scopes[].direct_tags_enabled` | No | `false` | Read directly attached Resource Manager tags (`tagBindings.list`) |
| `scopes[].effective_tags_enabled` | No | `false` | Read inherited and effective Resource Manager tags (`effectiveTags.list`) |
| `scopes[].quota_project_id` | No | Empty | Project sent as `x-goog-user-project` on CAI and tag requests (needed for user-credential ADC; leave empty for service-account / Workload Identity ADC) |
| `scopes[].location_bucket` | No | `global` | Location shard |
| `source.input` | No | Flag default `testdata/complete.json` | Fixture file to read instead of Google Cloud |
| `source.sourceURI` | No | `https://example.invalid/source/gcp-cloud` | Credential-free source address recorded on facts |
| `source.redactionKeyEnv` | Yes for live | Must be `ESHU_GCP_REDACTION_KEY` | Name of the env var holding HMAC-SHA256 redaction key material |
| `freshness.previousDigest` | No | Empty | Prior digest; an unchanged scan returns a fact-free `unchanged` result. Ignored when a valid `host_scope_cursor` is present |
| `host_scope_cursor` | No | Absent | Host-injected scope cursor state; see [Scope cursor](#scope-cursor). Operators never set it |
| `limits.maxRecordsPerClaim` | No | `5000` | Maximum facts in one claim |
| `limits.maxPayloadBytes` | No | `65536` | Maximum bytes in one fact payload |
| `limits.claimTimeoutSeconds` | No | `300` | Maximum wall-clock seconds for one claim |
| `limits.maxPageBytes` | No | `4128768` (4 MiB minus 64 KiB headroom) | Maximum bytes in the one result document |

Local CLI flags mirror the offline fixture and limit fields: `--input`, `--source-uri`, `--parent-scope-kind`, `--parent-scope-id`, `--previous-digest`, `--max-records`, `--max-payload-bytes`, `--claim-timeout-seconds`, and `--max-page-bytes`. Zero selects the default; negative values fail.

Want to see it run without a Google Cloud account? Point it at the checked-in fixture:

```bash
go run ./cmd/collector --input testdata/complete.json
```

## Credentials and least privilege

Config names a credential with `credential_ref`; it never holds a secret value. Live reads use Application Default Credentials (ADC) — prefer GKE Workload Identity or Workload Identity Federation over static key files — and only issue `HTTP GET` requests to Cloud Asset Inventory (`assets.list`) and, when enabled per scope, Resource Manager v3 tag listing (`tagBindings.list` and `effectiveTags.list`).

Grant the collector identity only the least-privilege read-only IAM roles matching the features you enable:

- `roles/cloudasset.viewer` on each claimed organization, folder, or project (required for CAI `assets.list`).
- `roles/resourcemanager.tagViewer` on the claimed scope only when `direct_tags_enabled` or `effective_tags_enabled` is `true`.
- `roles/serviceusage.serviceUsageConsumer` on `quota_project_id` only when `quota_project_id` is set (typically local user ADC).

See [GCP read-only IAM](gcp-readonly-iam.md) for the exact endpoint-to-permission table, optional custom role permissions, and `gcloud` binding examples.

OAuth2 token scope vs. IAM authorization: `gcpruntime.NewADCLiveClient` requests an ADC token using `catalog.CloudAssetInventoryOAuthScope` (GCP's `cloud-platform` OAuth2 scope, which Cloud Asset Inventory `assets.list` requires on access tokens). OAuth2 scopes never grant permissions on their own — effective access is the intersection of the OAuth2 scope and the IAM roles bound to the principal. Binding only the read-only IAM roles above (combined with `LiveClient`'s GET-only transport) prevents writes and data-plane reads.

Redaction key material comes only from the `ESHU_GCP_REDACTION_KEY` environment variable; config names that variable, never its value. One claim uses one ADC identity, so scopes naming different `credential_ref` values return a terminal result (`multi-credential-activations-unsupported`).

## Scope cursor

The host can inject its stored cursor for the claim scope as `host_scope_cursor` (eshu-hq/eshu#13386). The collector removes the key before reading any other config. A malformed or oversized cursor never fails the claim: the collector ignores it, logs `cursor_decision` `ignored_invalid` with a reason, and runs a full scan.

This is a content-digest cursor. Every claim still runs the full bounded collection. On a clean complete claim, the cursor value is the same content digest the result reports as its `freshness_hint`. Cursor metadata stores three guards: `config_fingerprint` (a SHA-256 of the effective non-secret scope, source URI, input, and limit settings; credential references are left out), `digest_version` (`gcp-cloud-cursor-v1`), and `full_at` (when the last full emission happened).

| Outcome | Facts | `cursor` on stdout | `cursor_decision` |
|---|---|---|---|
| Clean `complete`, cursor matches the digest, guards match, `full_at` under 24h old | None; `unchanged` with one `progress` status | Stored cursor, unchanged (keeps `full_at`) | `unchanged` |
| Clean `complete`, anything else (including recovery from `gcp-cloud-unconfirmed`) | All | Advances to the new digest, fresh guards, `full_at` now | `miss` (with `reason: unconfirmed_sentinel` or `guard_mismatch`), `advanced`, or `backstop_forced` |
| `partial`, or `complete` carrying any warning fact, warning or failure status, or empty digest | All (`generation.freshness_hint` omitted) | `{"cursor_value": "gcp-cloud-unconfirmed"}` (`hold` false; `etag`, `serial`, `watermark_at`, and `metadata` omitted) | `advanced` (`reason: unconfirmed_degraded`) |
| `retryable` or `terminal` | None | Never emitted | None |

Committed `partial` and degraded `complete` results overwrite the scope's active generation in Eshu core, so advancing the cursor to the unconfirmed sentinel `gcp-cloud-unconfirmed` clears any prior clean digest instead of holding it. A stored `gcp-cloud-unconfirmed` sentinel never matches a subsequent claim as `unchanged` (even if the next claim is also degraded), ensuring the next clean claim always emits in full and recovers the scope without waiting for the 24-hour backstop. Degraded and partial claims also omit `generation.freshness_hint` so a stale clean digest is never copied onto a degraded generation.

A valid host cursor takes precedence over `freshness.previousDigest`, so a matching previous digest can't skip the config guard or the 24-hour full-emit backstop. Without a valid cursor, `freshness.previousDigest` works as before. The collector never consumes delta hints and never reports a slice of the scope as `complete`.

## Claim budget

One claim is bounded by the limits above (defaults: 5,000 records, 65,536 payload bytes per fact, 300 seconds, 4,128,768 result bytes). One input page document is capped at 32 MiB. A single fact payload over the per-fact limit still fails terminal. A claim that only goes over the record or page byte budget instead truncates to a partial result that carries a `gcp_collection_warning` fact and fits the page budget. If a scope keeps blowing the budget, shard it by asset family, content family, or location bucket.

---

Looking for what comes out the other side? See [Facts](facts.md).
Stuck on a value or permission error? [Troubleshoot](../guides/troubleshoot.md) covers the failures people hit most.
