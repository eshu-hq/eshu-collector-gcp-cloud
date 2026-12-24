# Documentation

These docs cover `eshu-collector-gcp-cloud`: what it collects, how to run and configure it, what GCP IAM permissions it requires, and how to operate it. Start with [Getting started](getting-started/README.md), then keep [Concepts](concepts/README.md) nearby if the Eshu terms are new.

| Page | What you'll find there |
|---|---|
| [Getting started](getting-started/README.md) | Run one fixture claim locally and inspect emitted facts |
| [Configuration](reference/configuration.md) | Every host config field, CLI flag, and claim budget ([config.example.json](../config.example.json)) |
| [GCP read-only IAM](reference/gcp-readonly-iam.md) | Exact APIs queried, least-privilege IAM roles, and OAuth2 scope vs. IAM boundaries |
| [Facts](reference/facts.md) | The 10 fact kinds emitted, mirroring [manifest.yaml](../manifest.yaml) |
| [Concepts](concepts/README.md) | Glossary, when to use it, and hard boundaries |
| [Architecture](architecture/README.md) | Where it sits, one claim start to finish, and trust boundary |
| [Diagrams](diagrams/README.md) | Every diagram in one place, with captions and text versions |
| [Seed and install](guides/seed-and-install.md) | Installing the collector binary and digest-pinned manifest |
| [Operate](guides/operate.md) | Running under `--sdk-stdio`, health signals, and dependencies |
| [Troubleshoot](guides/troubleshoot.md) | Common claim failures, empty results, and permission warnings |
| [Release](guides/release.md) | Local CI checks, tagging, and digest pinning |
| [Contributing](../CONTRIBUTING.md) | CI lanes, local checks, and coverage floor |

## Shared Eshu collector guides

Protocol contracts and SDK wiring shared across all Eshu collectors live upstream:

- [Collector Authoring Guide (`eshu-hq/eshu`)](https://github.com/eshu-hq/eshu/blob/main/docs/public/guides/collector-authoring.md)
- [Wire Up a Collector (`eshu-hq/eshu-sdk`)](https://github.com/eshu-hq/eshu-sdk/blob/main/docs/guides/wire-up-a-collector.md)
