# Telemetry

This collector emits OpenTelemetry metrics, spans, and canonical JSON logs
for every claim. Telemetry never carries resource names, project IDs, label
values, IAM members, URLs, or credential names; every label below is a
bounded enum.

## Bootstrap and hybrid export

Both execution paths (offline file mode and live `--sdk-stdio` mode) call
`BootstrapCollector` from `github.com/eshu-hq/eshu-sdk/otel` before
collection (`cmd/collector/telemetry.go`). The bootstrap provides:

- An in-process meter. `gcpcloud.NewMetrics` registers the eight GCP
  instruments on it, and the resulting `*gcpcloud.Metrics` is wired into
  `gcpruntime.Source.Metrics`. After the claim, the meter snapshot is
  converted into bounded deltas and attached to `Result.Telemetry`
  (`counters` and `histograms`) for host-side cumulative replay.
- Optional OTLP span export. When an OTLP endpoint is configured, spans
  flush with a bounded, non-fatal shutdown (500 ms default). Exporter
  failure never fails the claim or delays exit past the bound.
- A canonical structured logger writing JSON to stderr, wired into
  `gcpruntime.Source.Logger`. Stdout carries exactly one
  `collector.Result` JSON document and nothing else.

Telemetry therefore reaches operators through two channels: metrics via
in-band `Result.Telemetry` deltas the host replays, and spans exported
directly over OTLP when an endpoint is set.

## Metrics

All names use the `eshu_dp_gcp_cloud_` prefix declared in
[manifest.yaml](../../manifest.yaml) (`spec.telemetry.metricsPrefix`).

| Metric | Type | Labels | Meaning |
|---|---|---|---|
| `eshu_dp_gcp_cloud_claims_total` | counter | `collector_kind`, `status` | Claim lifecycle events by bounded status (`succeeded`, `partial`, `failed`) |
| `eshu_dp_gcp_cloud_api_calls_total` | counter | `collector_kind`, `operation`, `scope_kind`, `kind`, `resource_scope`, `status_class` | Cloud Asset Inventory API calls by operation, parent scope kind, asset/content family, and status class |
| `eshu_dp_gcp_cloud_pages_total` | counter | `collector_kind`, `scope_kind` | Response pages observed per parent scope kind |
| `eshu_dp_gcp_cloud_page_token_resumes_total` | counter | `collector_kind`, `scope_kind` | Continuation-token resumes per parent scope kind |
| `eshu_dp_gcp_cloud_facts_emitted_total` | counter | `collector_kind`, `fact_kind`, `scope_kind` | Facts emitted by fact kind and parent scope kind |
| `eshu_dp_gcp_cloud_warnings_total` | counter | `collector_kind`, `kind`, `outcome` | Partial, unsupported, stale, quota, and redaction warnings by kind and outcome |
| `eshu_dp_gcp_cloud_attribute_extractions_total` | counter | `collector_kind`, `kind`, `outcome` | Per-asset-type typed-depth extractions by asset family and outcome (`extracted`, `empty`) |
| `eshu_dp_gcp_cloud_freshness_lag_seconds` | histogram (seconds) | `collector_kind`, `scope_kind` | Provider update/read time to observation lag; buckets 1s to 86400s |

`scope_kind` is the bounded CAI parent kind (`organization`, `folder`, or
`project`), never the parent ID.

## Spans and W3C propagation

| Span | Scope |
|---|---|
| `gcp_cloud.collect` | One per claim, root of the collection |
| `gcp_cloud.scope_scan` | One per drained scope under the collect span |

The claim context joins the host trace before collection starts.
`BootstrapCollector` extracts W3C Trace Context from the request
`trace_context` (`traceparent` / `tracestate`) first, and falls back to the
`TRACEPARENT` / `TRACESTATE` process environment variables when the
request carries none. Scope logs emitted under the claim context carry the
same `trace_id`, so stderr lines correlate with host spans.

## Structured logs (stderr)

Logs are canonical JSON, one object per line, on stderr only. Fields
include `timestamp`, `severity_text`, `severity_number`, `message`,
`service_name` (`eshu-collector-gcp-cloud`), `service_namespace` (`eshu`),
`component` (`collector`), `runtime_role` (`collector`), and `trace_id` /
`span_id` when a trace is active. The per-scope line
(`gcp collector scope collected`) adds bounded counts only:
`parent_scope_kind`, `asset_type_family`, `content_family`, `page_count`,
`resource_count`, and `warning_count`. The separate `collector health:`
line continues to carry the health/resource snapshot.

## Environment variables

| Variable | Required | Purpose |
|---|---|---|
| `TRACEPARENT` | No | W3C traceparent fallback when the request has no `trace_context` |
| `TRACESTATE` | No | W3C tracestate companion to `TRACEPARENT` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | No | OTLP endpoint for span export; unset disables direct export |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | No | `grpc` or `http/protobuf` for the OTLP exporter |
| `OTEL_EXPORTER_OTLP_INSECURE` | No | `true` disables TLS for a bare `host:port` OTLP endpoint |

## Redaction guarantees

Metric labels, span names, and log fields use bounded enums and counts
only. No instrument, span attribute, or log line carries a full resource
name, project ID, label or tag value, IAM member, endpoint URL, credential
reference value, or redaction-key material. Fact payloads keep their
existing HMAC fingerprinting; telemetry is an additional channel and
never receives payload content.
