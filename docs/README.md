# Documentation

Welcome! These docs explain the GCP Cloud collector in friendly
terms: what it does, how to run it, and how to look after it. New
here? Start with [Getting started](getting-started/README.md),
then keep [Concepts](concepts/README.md) nearby while the
vocabulary is new.

| Section | What you'll find there |
|---|---|
| [Getting started](getting-started/README.md) | Run it once, see facts come back |
| [Concepts](concepts/README.md) | What this is, why it exists, and its boundaries |
| [Architecture](architecture/README.md) | Where it sits and how one claim flows |
| [Diagrams](diagrams/README.md) | Every diagram in one place, with text versions |
| [Configuration](reference/configuration.md) | Every config field, credentials, IAM roles, environment variables, claim budget |
| [Facts](reference/facts.md) | The fact kinds it emits, mirroring the manifest |
| [Seed and install](guides/seed-and-install.md) | Installing the component or pinning its image |
| [Operate](guides/operate.md) | It's running (or about to) and you need to watch it |
| [Troubleshoot](guides/troubleshoot.md) | A claim failed, came back empty, or looks wrong |
| [Release](guides/release.md) | Cutting a new version |
| [Contributing](../CONTRIBUTING.md) | CI lanes, local checks, and opening a PR |

The example activation lives at
[`config.example.json`](../config.example.json) in the repo root.

## Upstream Eshu docs

This collector follows the canonical contracts in Eshu core:

- [Collector authoring](https://github.com/eshu-hq/eshu/blob/main/docs/public/guides/collector-authoring.md)
- [Community extension authoring](https://github.com/eshu-hq/eshu/blob/main/docs/public/extend/community-extension-authoring.md)
