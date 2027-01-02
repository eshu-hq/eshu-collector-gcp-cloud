# Deployment, Configuration, and Operations

Start from [config.example.json](../config.example.json). A request with
`source.input` takes the offline fixture-file path; without it, live Google
Cloud collection runs against the configured `scopes`.

## Quickstart

```bash
go run ./cmd/collector --input testdata/complete.json
```

Exits `0`, logs one `collector health:` JSON line to stderr, and writes a
`complete` `collector-sdk/v1alpha1` result to stdout with 8 facts (no Google
Cloud account or credentials required).

## Seed and install

```bash
collector seed --dest DIR --image-ref ghcr.io/eshu-hq/eshu-collector-gcp-cloud@sha256:<digest>
```

Without `--image-ref`, `COLLECTOR_IMAGE_REF` supplies the reference. Keep image
references digest-pinned (`@sha256:...`).

## Upgrading to v0.3.1

Release `v0.3.1` normalizes `metadata.id` from `collector-gcp-cloud` to
`dev.eshu.collector.gcp-cloud`. Existing component registrations, producer
grants, activations, and host-owned scope cursor state (`host_scope_cursor`)
keyed to `collector-gcp-cloud` are not migrated automatically: revoke and
uninstall the old `collector-gcp-cloud` entry, grant and install
`dev.eshu.collector.gcp-cloud` at `0.3.1`, and expect the first claim to run a
fresh baseline scan.

## Configuration

| Name | Required | Default | What it does |
|---|---|---|---|
| `collector_instance_id` | Yes (live) | None | Instance that owns scope policy |
| `scopes` | Yes (live) | None | Bounded Google Cloud scopes to scan |
| `scopes[].parent_scope_kind` | Yes | None | `organization`, `folder`, or `project` |
| `scopes[].parent_scope_id` | Yes | None | Organization number, folder number, or project ID |
| `scopes[].credential_ref` | Yes | None | Logical name of the read-only credential (never secret material) |
| `scopes[].asset_type_family` | No | `mixed` | Asset family shard for the scope |
| `scopes[].content_family` | No | `resource` | Single CAI content family shard (legacy) |
| `scopes[].content_families` | No | `resource` | One or more CAI families (`RESOURCE`, `IAM_POLICY`, `RELATIONSHIP`, `ORG_POLICY`, `ACCESS_POLICY`, `OS_INVENTORY`) |
| `scopes[].direct_tags_enabled` | No | `false` | Read directly attached Resource Manager tags (`tagBindings.list`) |
| `scopes[].effective_tags_enabled` | No | `false` | Read inherited/effective tags (`effectiveTags.list`) |
| `scopes[].quota_project_id` | No | Empty | Project sent as `x-goog-user-project` (for user ADC; leave empty for SA/WI) |
| `scopes[].location_bucket` | No | `global` | Location shard |
| `source.input` | No | `testdata/complete.json` | Fixture file path |
| `source.sourceURI` | No | `https://example.invalid/source/gcp-cloud` | Credential-free source address recorded on facts |
| `source.redactionKeyEnv` | Yes (live) | `ESHU_GCP_REDACTION_KEY` | Name of env var holding HMAC-SHA256 redaction key material |
| `freshness.previousDigest` | No | Empty | Prior digest (ignored when a valid `host_scope_cursor` is present) |
| `host_scope_cursor` | No | Absent | Host-injected scope cursor state (operators never set it) |
| `limits.maxRecordsPerClaim` | No | `5000` | Maximum facts per claim |
| `limits.maxPayloadBytes` | No | `65536` | Maximum bytes per fact payload |
| `limits.claimTimeoutSeconds` | No | `300` | Maximum wall-clock seconds per claim |
| `limits.maxPageBytes` | No | `4128768` | Maximum bytes in the result document (4 MiB minus 64 KiB) |

Local flags mirror the fixture and limit fields: `--input`, `--source-uri`,
`--parent-scope-kind`, `--parent-scope-id`, `--previous-digest`,
`--max-records`, `--max-payload-bytes`, `--claim-timeout-seconds`, and
`--max-page-bytes`.

See [GCP read-only IAM](reference/gcp-readonly-iam.md) for least-privilege
roles, custom role YAML/JSON, and OAuth2 scope vs. IAM boundaries. See
[Telemetry](reference/telemetry.md) for the `eshu_dp_gcp_cloud_*` metrics
in `Result.Telemetry`, OTLP spans, W3C propagation, and the stderr log
schema.

## Protocol and scope cursor (`host_scope_cursor`)

This collector accepts `collector-sdk/v1alpha1` requests only (`v1alpha3`
request envelopes are rejected by `cmd/collector/main.go`), while supporting
the additive host-owned scope cursor contract (`config.host_scope_cursor` in /
optional top-level `cursor` out, following `v1alpha3` cursor semantics).

The collector strips `host_scope_cursor` before decoding config. Malformed or
oversized values log `cursor_decision: ignored_invalid` and run a full scan
(never terminal). Clean cursors use the content digest with metadata guards
`config_fingerprint` (SHA-256 of non-secret scope/source/limit config),
`digest_version` (`gcp-cloud-cursor-v2`), and `full_at` (< 24 h).

| Outcome | Facts | `cursor` on stdout | `cursor_decision` |
|---|---|---|---|
| Clean `complete`, digest & guards match, `full_at` < 24 h | None (`unchanged`) | Stored cursor unchanged | `unchanged` |
| Clean `complete`, miss/mismatch/backstop | All | New digest and fresh guards | `miss`, `advanced`, or `backstop_forced` |
| `partial`, or `complete` with warning/empty digest | All | `{"cursor_value": "gcp-cloud-unconfirmed"}` (no metadata) | `advanced` (`unconfirmed_degraded`) |
| `retryable` or `terminal` | None | None | None |

## Facts emitted

Mirrors `spec.emittedFacts` in [manifest.yaml](../manifest.yaml) (15 fact kinds,
reported confidence — 10 legacy `gcp_*` kinds plus 5 additive canonical
`cloud.*` kinds):

- `gcp_cloud_resource`
- `gcp_cloud_relationship`
- `gcp_tag_observation`
- `gcp_iam_policy_observation`
- `gcp_dns_record`
- `gcp_image_reference`
- `gcp_collection_warning`
- `gcp_iam_principal`
- `gcp_iam_trust_policy`
- `gcp_iam_permission_policy`
- `cloud.resource`
- `cloud.relationship`
- `cloud.dns_record`
- `cloud.tag_observation`
- `cloud.warning`

## Operations, budget, and troubleshooting

- **Single credential identity:** Scopes with different `credential_ref` values
  fail terminally with `multi-credential-activations-unsupported`.
- **Claim budget:** Input pages are capped at 32 MiB. A single oversized fact
  fails terminally; exceeding the record or page-byte cap truncates to a
  `partial` result with a `gcp_collection_warning`. Shard large scopes by
  `asset_type_family`, `content_families`, or `location_bucket`.
- **403 warnings:** Verify `roles/cloudasset.viewer` is bound on the claimed
  scope and `cloudasset.googleapis.com` is enabled. For tag 403s, verify
  `roles/resourcemanager.tagViewer` and `cloudresourcemanager.googleapis.com`.
- **Health signal:** Each run writes one `collector health:` JSON line to
  stderr with no secrets or payloads.

## Dependencies

| Dependency | Version or contract | Where pinned |
|---|---|---|
| `github.com/eshu-hq/eshu-sdk/collector` | `v0.6.1` | [go.mod](../go.mod) |
| `github.com/eshu-hq/eshu-sdk/factschema` | `v0.5.0` | [go.mod](../go.mod) |
| `github.com/eshu-hq/eshu-sdk/otel` | `v0.1.0` | [go.mod](../go.mod) |
| Host protocol | `collector-sdk/v1alpha1` (`host_scope_cursor` extension), `process` adapter | [manifest.yaml](../manifest.yaml) |

## Release

Run `make ci` before tagging (runs `make lint`, `make test`, and `make race`).
Tag `v<manifest version>` on protected `main` to build, sign, and publish with
SBOM and provenance attestations.
