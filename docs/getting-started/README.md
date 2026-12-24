# Getting started

In about a minute you can watch this collector turn Google Cloud Cloud Asset Inventory (CAI) data — from a checked-in fixture file or a live scope — into typed facts for Eshu. It only collects and returns evidence; the Eshu host validates and commits the result. Nothing is stored or mutated here.

## Run a fixture claim (CLI)

```bash
go run ./cmd/collector --input testdata/complete.json
```

That collects one claim from [testdata/complete.json](../../testdata/complete.json) with no Google Cloud account and no network calls. It exits `0`, prints one `collector health:` line to stderr, and writes a `complete` `collector-sdk/v1alpha1` JSON result containing 4 facts (`2` `gcp_cloud_resource` and `2` `gcp_tag_observation`). Fixture and unit tests never call Google Cloud either.

## Run a fixture claim over `--sdk-stdio`

The Eshu host invokes the binary with `--sdk-stdio` and writes one `collector-sdk/v1alpha1` request to stdin. You can exercise the exact host wire contract locally:

```bash
go run ./cmd/collector --sdk-stdio <<'EOF'
{
  "protocol_version": "collector-sdk/v1alpha1",
  "claim": {
    "component_id": "collector-gcp-cloud",
    "instance_id": "gcp-cloud-primary",
    "collector_kind": "gcp",
    "source_system": "gcp",
    "scope": {"id": "component:gcp-cloud-primary", "kind": "component"},
    "generation_id": "generation-1"
  },
  "config": {
    "source": {
      "input": "testdata/complete.json"
    }
  }
}
EOF
```

## Move to live Google Cloud collection

For live collection, omit `source.input` and supply the activation `config` shape shown in [config.example.json](../../config.example.json):

1. Grant your collector identity the least-privilege read-only roles in [GCP read-only IAM](../reference/gcp-readonly-iam.md) (`roles/cloudasset.viewer`, plus `roles/resourcemanager.tagViewer` only if you enable direct or effective Resource Manager tags).
2. Set `ESHU_GCP_REDACTION_KEY` in the collector process environment and keep `source.redactionKeyEnv` set to `"ESHU_GCP_REDACTION_KEY"`.
3. Provide Application Default Credentials (Workload Identity Federation or `GOOGLE_APPLICATION_CREDENTIALS`).

## What just happened?

The host runs one *claim* (one bounded request to collect one scope) per process invocation: one `collector-sdk/v1alpha1` request on stdin, one result full of typed *facts* on stdout. The diagrams and step-by-step flow live in [Diagrams](../diagrams/README.md) and [Architecture](../architecture/README.md).

## Where next?

- Every config field and limit: [Configuration](../reference/configuration.md) and [config.example.json](../../config.example.json)
- Least-privilege GCP IAM setup: [GCP read-only IAM](../reference/gcp-readonly-iam.md)
- Emitted fact kinds: [Facts](../reference/facts.md)
- Installing and operating: [Seed and install](../guides/seed-and-install.md) and [Operate](../guides/operate.md)
- New terms and boundaries: [Concepts](../concepts/README.md)
