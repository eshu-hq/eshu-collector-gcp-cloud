# eshu-collector-gcp-cloud

In a nutshell: this collector reads Google Cloud asset data and
hands Eshu evidence about what exists in a scope, how those
resources relate, and who can access them. Eshu can then answer
which Google Cloud resources it has seen and how they connect.
The collector only collects and returns evidence; it doesn't
store anything itself.

```mermaid
flowchart LR
    G[Google Cloud CAI, or a fixture file] --> C[This collector]
    C --> H[Eshu host process]
    H --> E[Eshu core]
```

In text: Google Cloud (or a fixture file) -> this collector ->
Eshu host process -> Eshu core.

## When to use it

Use it when Eshu needs evidence about Google Cloud resources under
one organization, folder, or project, including their
relationships, tags, DNS records, image references, and IAM
policies and identities.

## When not to use it

- Don't use it as a live Google Cloud browser or reporting tool.
  It returns facts to the Eshu host; it has no user interface.
- Don't mix credentials in one activation.
  Scopes that name different `credential_ref` values fail closed.
- Don't use it for other clouds or for Google Cloud data-plane
  contents (object data, secrets, or record payloads).

## How Eshu runs it

The host runs one claim per process invocation.
It starts `./collector --sdk-stdio`, writes one
`collector-sdk/v1alpha1` request to stdin, and reads one result
from stdout. The host owns admission and storage; this binary
never commits facts itself.

## Quickstart (no Google Cloud account needed)

```bash
go run ./cmd/collector --input testdata/complete.json
```

That collects one claim from the checked-in fixture and writes
one SDK result document to stdout. See
[Getting started](docs/getting-started/README.md) for what to
expect back.

## Configuration at a glance

The host request `config` object is the configuration; copy
[`config.example.json`](config.example.json) as the starting
shape. It shows one project scope across the `RESOURCE`,
`IAM_POLICY`, and `RELATIONSHIP` content families. Full field
reference: [Configuration](docs/reference/configuration.md).

Live reads are GET-only and authorized by scoped, read-only IAM
roles on the target scope — never by the broad OAuth token scope
alone (see [Credentials and least
privilege](docs/reference/configuration.md#credentials-and-least-privilege)):

| Role | Grant on | Required when |
|---|---|---|
| `roles/cloudasset.viewer` | Target org, folder, or project | Always |
| `roles/resourcemanager.tagViewer` | Target org, folder, or project | `direct_tags_enabled` or `effective_tags_enabled` is true |
| `roles/serviceusage.serviceUsageConsumer` | The `quota_project_id` project | `quota_project_id` is set |

Environment variables the collector and its seed command read:

| Variable | Required | What it does |
|---|---|---|
| `ESHU_GCP_REDACTION_KEY` | Live claims | Redaction key material; config names it via `source.redactionKeyEnv` and never holds its value |
| `GOOGLE_APPLICATION_CREDENTIALS` | Live claims using a credentials file | Standard ADC pointer read by the Google ADC library; metadata-server and Workload Identity Federation credentials need no variable |
| `COLLECTOR_IMAGE_REF` | `seed` only, when `--image-ref` is omitted | Digest-pinned image reference stamped into the seeded manifest |

## Documentation

Start at the [docs index](docs/README.md). Shortcuts people use most:

| Page | What you'll find there |
|---|---|
| [Getting started](docs/getting-started/README.md) | Run it once, see facts come back |
| [Configuration](docs/reference/configuration.md) | Every config field, credentials, and the claim budget |
| [Facts](docs/reference/facts.md) | The fact kinds it emits, mirroring the manifest |
| [Diagrams](docs/diagrams/README.md) | Every diagram, with captions and text versions |

## Related repos

- [eshu](https://github.com/eshu-hq/eshu), Eshu core
- [eshu-sdk](https://github.com/eshu-hq/eshu-sdk), collector and fact-schema contracts
- [eshu-deploy](https://github.com/eshu-hq/eshu-deploy), deployment charts and activations
- [Collector authoring](https://github.com/eshu-hq/eshu/blob/main/docs/public/guides/collector-authoring.md) and [community extension authoring](https://github.com/eshu-hq/eshu/blob/main/docs/public/extend/community-extension-authoring.md) in Eshu core
- [Collector and Reducer Readiness](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/collector-reducer-readiness.md), [Start Here](https://github.com/eshu-hq/eshu/blob/main/docs/public/start-here.md), and the 31-repo [Repository Map](https://github.com/eshu-hq/eshu/blob/main/REPOSITORIES.md).

## Development

Run `make ci` to check a change the way CI does.

## Contributing, security, and license

See [CONTRIBUTING.md](CONTRIBUTING.md) before opening a change.
There's no `SECURITY.md` in this repo.
Licensed under MIT; see [LICENSE](LICENSE).
