# Operate

## How it gets run

The host runs one claim per process invocation. It starts `./collector --sdk-stdio`, writes one `collector-sdk/v1alpha1` JSON request (carrying the activation `config` shape from [config.example.json](../../config.example.json)) to stdin, and reads one result from stdout. The host owns admission, identity, storage, and recovery. This binary never commits facts itself.

```bash
go run ./cmd/collector --sdk-stdio < request.json > result.json
```

Without `--sdk-stdio`, the binary collects one fixture file claim. Fixture and unit tests make no live Google Cloud call.

Installing it first? See [Seed and install](seed-and-install.md). Setting up least-privilege GCP credentials? See [GCP read-only IAM](../reference/gcp-readonly-iam.md).

## What to watch

Each run writes one health line to stderr with liveness, last success time and digest, failure count and reason, retry depth, and the effective limits. Health text carries no credentials or payloads. The manifest declares the metric prefix `eshu_dp_gcp_cloud_`; the stderr health line is the operator signal emitted by every invocation.

## Dependencies

| Dependency | Version or contract | Where it's pinned |
|---|---|---|
| `github.com/eshu-hq/eshu-sdk/collector` | Pinned in [go.mod](../../go.mod) | [go.mod](../../go.mod) |
| `github.com/eshu-hq/eshu-sdk/factschema` | Pinned in [go.mod](../../go.mod) | [go.mod](../../go.mod) |
| Host protocol | `collector-sdk/v1alpha1`, `process` adapter | [manifest.yaml](../../manifest.yaml) |
| Eshu core compatibility | `>=0.0.5 <0.2.0` | [manifest.yaml](../../manifest.yaml) |
| Producer identity | `collector-gcp-cloud`, version `0.1.4` | [manifest.yaml](../../manifest.yaml) |

For host protocol details shared across all Eshu collectors, see the [Collector Authoring Guide](https://github.com/eshu-hq/eshu/blob/main/docs/public/guides/collector-authoring.md) and [Wire Up a Collector](https://github.com/eshu-hq/eshu-sdk/blob/main/docs/guides/wire-up-a-collector.md).
