# Agent rules: eshu-collector-gcp-cloud

Standalone Google Cloud collector for Eshu. It speaks
`collector-sdk/v1alpha1` over stdio, emits typed evidence facts, and never
writes to Eshu storage or Google Cloud.

## Layout

- `cmd/collector/` - binary entrypoint: flag/file mode, `--sdk-stdio` host
  mode, live activation parsing, telemetry bootstrap, budget and cursor
  handling.
- `gcpruntime/` - collection runtime: scope draining, live CAI transport,
  SDK result conversion.
- `gcpcloud/` - asset parsing, per-type extractors, fact builders, metrics
  instruments. `gcpcloud/catalog/` holds bounded enum vocabularies.
- `redact/` - HMAC fingerprinting for label and member values.
- `internal/scopecursor/` - host scope-cursor encode/decision helpers.

## Rules

- Keep every Go file at or under 500 lines. Extract a helper file instead
  of growing `cmd/collector/main.go` or `cmd/collector/live.go`.
- Zero `replace` directives in `go.mod`. Depend only on published
  `eshu-sdk` modules, OpenTelemetry, OAuth2 (ADC), yaml, and the standard
  library; `boundary_test.go` enforces the import allowlist.
- Stdout is exactly one `collector.Result` JSON document. All logs,
  including canonical telemetry logs and the health line, go to stderr.
- Telemetry labels, span names, and log fields are bounded enums and
  counts only. Never log or label resource names, project IDs, label
  values, IAM members, URLs with credentials, or key material.
- Live mode is GET-only against metadata endpoints. Never add a Google
  Cloud write call or a data-plane read (object data, secret payloads,
  table rows).
- Fail closed on malformed config: a present-but-wrong-typed value is an
  error, never a silent default.
- Every non-test Go package keeps a `doc.go`. Fact kinds, schema versions,
  and the metrics prefix stay in sync with `manifest.yaml`.
- Write or update tests with every behavior change. Coverage must stay at
  or above the 90% floor in `.github/workflows/ci.yml`.

## Verification

Run before pushing:

```bash
make ci
go test ./... -race -count=1 -covermode=atomic -coverprofile=coverage.out
```

`make ci` runs vet, golangci-lint, formatting, `go mod tidy -diff`, the
500-line cap check, tests, and the race detector.
