# eshu-collector-gcp-cloud

This collector reads Google Cloud asset metadata from Cloud Asset Inventory (CAI) — or a local fixture file — and returns typed evidence facts to the Eshu host process: what resources exist in a bounded scope, how they relate, their tags, DNS records, image references, and IAM policies and identities. It only collects and returns evidence; it never writes to Eshu storage or Google Cloud.

In Eshu's context graph, these facts supply the Google Cloud inventory, IAM, and image-reference evidence that downstream reducers join with source repositories, container registries, and vulnerability advisories across the software supply chain (see [Supply-Chain Traceability](https://github.com/eshu-hq/eshu/blob/main/docs/public/supply-chain-traceability.md) and [Collector and Reducer Readiness](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/collector-reducer-readiness.md) for current GCP posture promotion status).

```mermaid
flowchart LR
    G[Google Cloud CAI, or a fixture file] --> C[This collector]
    C --> H[Eshu host process]
    H --> E[Eshu core]
```

Text version: Google Cloud (or a fixture file) -> this collector -> Eshu host process -> Eshu core.

## Quickstart

Run one claim against the checked-in fixture (no Google Cloud account or credentials required):

```bash
go run ./cmd/collector --input testdata/complete.json
```

This exits `0`, logs one `collector health:` JSON line to stderr, and writes a `complete` `collector-sdk/v1alpha1` result to stdout containing 8 facts (`2` `gcp_cloud_resource`, `2` `cloud.resource`, `2` `gcp_tag_observation`, and `2` `cloud.tag_observation`, with HMAC-redacted tag values and startup-script secrets stripped).

To test the host stdio contract locally with the same fixture, see [Deployment](docs/deployment.md#quickstart). For live Google Cloud activations, start from [config.example.json](config.example.json) and bind the least-privilege read-only IAM roles documented in [GCP read-only IAM](docs/reference/gcp-readonly-iam.md) (`roles/cloudasset.viewer`, plus opt-in `roles/resourcemanager.tagViewer` when Resource Manager tags are enabled).

## When to use it

Use it when Eshu needs evidence about Google Cloud resources under one organization, folder, or project, including their relationships, tags, DNS records, image references, and IAM policies and identities.

## When not to use it

- Don't use it as a live Google Cloud browser or reporting tool. It returns facts to the Eshu host; it has no user interface.
- Don't mix credentials in one activation. Scopes that name different `credential_ref` values fail closed.
- Don't use it for other clouds or for Google Cloud data-plane contents (object data, secret payloads, or table rows).

## How Eshu runs it

The host runs one claim per process invocation. It starts `./collector --sdk-stdio`, writes one `collector-sdk/v1alpha1` JSON request (carrying the activation `config` object from [config.example.json](config.example.json)) to stdin, and reads one result from stdout. It also supports the additive host-owned scope cursor extension (`host_scope_cursor` in / optional top-level `cursor` out, following `v1alpha3` cursor semantics while keeping the `collector-sdk/v1alpha1` request version) so unchanged clean scans skip redundant fact emission. The host owns admission and storage; this binary never commits facts itself.

## Required permissions and least-privilege IAM roles

In live mode, `gcpruntime.LiveClient` sends only `HTTP GET` requests to metadata endpoints; it never calls Google Cloud write APIs or reads data-plane contents (Cloud Storage objects, Secret Manager payloads, or BigQuery table rows).

```mermaid
flowchart LR
    ADC["Google ADC / Workload Identity"] --> Token["OAuth2 token (cloud-platform scope)"]
    Token -->|"HTTP GET"| CAI["Cloud Asset Inventory"]
    Token -->|"HTTP GET (opt-in)"| CRM["Resource Manager Tags"]
    CAI --> Out["Emit redacted facts"]
    CRM --> Out
```

Bind only the predefined read-only IAM roles matching the features enabled in your activation config:

| Role | Scope | When required | API endpoint / header |
|---|---|---|---|
| `roles/cloudasset.viewer` | Claimed organization, folder, or project | Always in live mode | `GET cloudasset.googleapis.com/v1/{parent}/assets` |
| `roles/resourcemanager.tagViewer` | Claimed organization, folder, or project | Only when `scopes[].direct_tags_enabled` or `scopes[].effective_tags_enabled` is `true` | `GET cloudresourcemanager.googleapis.com/v3/tagBindings`, `GET cloudresourcemanager.googleapis.com/v3/effectiveTags` |
| `roles/serviceusage.serviceUsageConsumer` | Configured `scopes[].quota_project_id` | Only when `scopes[].quota_project_id` is non-empty (typically local user ADC) | `x-goog-user-project` header |

Enable `cloudasset.googleapis.com` (and `cloudresourcemanager.googleapis.com` when tags are enabled) in the service account's project or `quota_project_id`. Do not bind primitive roles (`roles/viewer`, `roles/editor`, `roles/owner`) or data-plane roles (`roles/storage.objectViewer`, `roles/secretmanager.secretAccessor`, `roles/bigquery.dataViewer`). `gcpruntime.NewADCLiveClient` requests GCP's `cloud-platform` OAuth2 scope (`catalog.CloudAssetInventoryOAuthScope`) as required by Cloud Asset Inventory `assets.list`; effective access is always the intersection of the OAuth2 scope and the bound IAM roles.

For exact per-endpoint IAM permissions, optional custom-role guidance, and `gcloud` binding examples, see [GCP read-only IAM](docs/reference/gcp-readonly-iam.md).

## Environment variables

| Variable | Required | Used by | Purpose |
|---|---|---|---|
| `ESHU_GCP_REDACTION_KEY` | Yes (live mode) | `cmd/collector --sdk-stdio` | Non-blank HMAC-SHA256 key material for fingerprinting tag and label values; referenced by name via `source.redactionKeyEnv` |
| `COLLECTOR_IMAGE_REF` | No | `collector seed` | Digest-pinned image reference (`name@sha256:<64 hex>`) stamped into `manifest.yaml` when `--image-ref` is omitted |
| `GOOGLE_APPLICATION_CREDENTIALS` | No (live mode) | Google ADC (`gcpruntime`) | Path to a Workload Identity Federation config or service-account credential file when not using GKE/GCE metadata |
| `GCE_METADATA_HOST` | No (live mode) | Google ADC (`gcpruntime`) | Overrides the Compute Engine / GKE metadata server host used by Application Default Credentials |
| `TRACEPARENT`, `TRACESTATE` | No | `cmd/collector` telemetry | W3C trace context fallback when the request carries no `trace_context`; see [Telemetry](docs/reference/telemetry.md) |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | No | `cmd/collector` telemetry | OTLP endpoint for direct span export; unset disables it |

Parent scopes (`scopes[].parent_scope_kind`, `scopes[].parent_scope_id`) and quota projects (`scopes[].quota_project_id`) come explicitly from the activation config, not `CLOUDSDK_*` variables. Offline fixture runs (`--input` or `source.input`) require none of these variables.

## Documentation

| Page | What you'll find there |
|---|---|
| [Deployment guide](docs/deployment.md) | Quickstart, install, config, facts, `host_scope_cursor`, troubleshooting, and release |
| [GCP read-only IAM](docs/reference/gcp-readonly-iam.md) | Exact API endpoints, least-privilege IAM roles, and custom role YAML/JSON |
| [Telemetry](docs/reference/telemetry.md) | `eshu_dp_gcp_cloud_*` metrics, spans, W3C propagation, and stderr log schema |
| [Contributing](CONTRIBUTING.md) | Local `make ci` checks and repo rules |

See also the central [Eshu documentation](https://github.com/eshu-hq/eshu/blob/main/docs/public/index.md) for platform architecture, deployment, and cross-collector guides.

## Related repos and platform guides

- [eshu](https://github.com/eshu-hq/eshu) — Eshu core, [Eshu Documentation](https://github.com/eshu-hq/eshu/blob/main/docs/public/index.md), [Start Here](https://github.com/eshu-hq/eshu/blob/main/docs/public/start-here.md), [Supply-Chain Traceability](https://github.com/eshu-hq/eshu/blob/main/docs/public/supply-chain-traceability.md), [Collector Authoring Guide](https://github.com/eshu-hq/eshu/blob/main/docs/public/guides/collector-authoring.md), [Collector and Reducer Readiness](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/collector-reducer-readiness.md), and [Repository Map](https://github.com/eshu-hq/eshu/blob/main/REPOSITORIES.md)
- [eshu-sdk](https://github.com/eshu-hq/eshu-sdk) — collector and fact-schema contracts, [Wire Up a Collector](https://github.com/eshu-hq/eshu-sdk/blob/main/docs/guides/wire-up-a-collector.md)
- [eshu-deploy](https://github.com/eshu-hq/eshu-deploy) — deployment charts and activations

## Development

Run `make ci` to run lint, tests, and the race detector the same way CI does.
Run the offline producer fixture conformance check directly with:

```bash
go test ./... -run TestProducerFixtureConformance -count=1
```

## Contributing and license

See [CONTRIBUTING.md](CONTRIBUTING.md) before opening a change.
Licensed under MIT; see [LICENSE](LICENSE).
