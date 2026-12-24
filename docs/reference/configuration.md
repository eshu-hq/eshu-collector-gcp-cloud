# Configuration

[`config.example.json`](../../config.example.json) at the repo
root is the starting shape. It is the host request `config`
object — the JSON value the Eshu host sends in the
`collector-sdk/v1alpha1` request's `config` field — showing one
project scope across the `RESOURCE`, `IAM_POLICY`, and
`RELATIONSHIP` content families. Copy it and adjust the scope,
credential reference, and limits for your activation. A request
with `source.input` takes the fixture-file path; a request
without it must carry the live fields below.

| Name | Required | Default | What it does |
|---|---|---|---|
| `collector_instance_id` | Yes for live | None | Instance that owns scope policy |
| `scopes` | Yes for live, at least one | None | Bounded Google Cloud scopes this instance may scan |
| `scopes[].parent_scope_kind` | Yes | None | `organization`, `folder`, or `project` |
| `scopes[].parent_scope_id` | Yes | None | Organization number, folder number, or project ID |
| `scopes[].credential_ref` | Yes | None | Name of the read-only credential; never a secret value |
| `scopes[].asset_type_family` | No | `mixed` | Asset family shard for the scope |
| `scopes[].content_family` | No | `resource` | Single CAI content family shard (legacy form) |
| `scopes[].content_families` | No | `resource` | Multiple CAI content families (`RESOURCE`, `IAM_POLICY`, `RELATIONSHIP`); expands to one shard per family and takes precedence over `content_family` |
| `scopes[].direct_tags_enabled` | No | `false` | Read directly attached Resource Manager tags |
| `scopes[].effective_tags_enabled` | No | `false` | Read inherited and effective Resource Manager tags |
| `scopes[].quota_project_id` | No | Empty | Project sent as `x-goog-user-project` on CAI and tag requests |
| `scopes[].location_bucket` | No | `global` | Location shard |
| `source.input` | No | Flag default `testdata/complete.json` | Fixture file to read instead of Google Cloud |
| `source.sourceURI` | No | `https://example.invalid/source/gcp-cloud` | Credential-free source address recorded on facts |
| `source.redactionKeyEnv` | Yes for live | Must be `ESHU_GCP_REDACTION_KEY` | Name of the env var holding redaction key material |
| `freshness.previousDigest` | No | Empty | Prior digest; an unchanged scan returns a fact-free `unchanged` result |
| `limits.maxRecordsPerClaim` | No | `5000` | Maximum facts in one claim |
| `limits.maxPayloadBytes` | No | `65536` | Maximum bytes in one fact payload |
| `limits.claimTimeoutSeconds` | No | `300` | Maximum wall-clock seconds for one claim |
| `limits.maxPageBytes` | No | `4128768` (4 MiB minus 64 KiB headroom) | Maximum bytes in the one result document |

Local flags mirror these: `--input`, `--source-uri`,
`--parent-scope-kind`, `--parent-scope-id`, `--previous-digest`,
`--max-records`, `--max-payload-bytes`, `--claim-timeout-seconds`,
and `--max-page-bytes`. Zero selects the default; negative values
fail.

Want to see it run without a Google Cloud account? Point it at the
checked-in fixture:

```bash
go run ./cmd/collector --input testdata/complete.json
```

## Credentials and least privilege

Config names a credential with `credential_ref`; it never holds a
secret value. Live reads use Application Default Credentials (ADC,
Google Cloud's standard credential lookup). The collector itself
only reads; it never calls a write API.

### What the collector calls

Every live call is an HTTP GET. There are no other Google Cloud
calls:

| Call | Endpoint in code | Permission it needs |
|---|---|---|
| List assets (one page per request) | `GET https://cloudasset.googleapis.com/v1/{organizations\|folders\|projects}/{parent_scope_id}/assets` with `contentType`, `assetTypes`, and `pageSize`/`pageToken` query parameters | `cloudasset.assets.listResource` for `RESOURCE` and `RELATIONSHIP` content types, `cloudasset.assets.listIamPolicy` for `IAM_POLICY` |
| List directly attached tags (only when `direct_tags_enabled` is true) | `GET https://cloudresourcemanager.googleapis.com/v3/tagBindings?parent={full_resource_name}` | Per-resource `<service>.<resource>.listTagBindings` permissions (e.g. `resourcemanager.hierarchyNodes.listTagBindings` for organizations, folders, and projects, plus the matching per-service permissions such as `compute.instances.listTagBindings` or `storage.buckets.listTagBindings` for scanned asset types); bundled in `roles/resourcemanager.tagViewer` |
| List effective tags (only when `effective_tags_enabled` is true) | `GET https://cloudresourcemanager.googleapis.com/v3/effectiveTags?parent={full_resource_name}` | Per-resource `<service>.<resource>.listEffectiveTags` permissions (e.g. `resourcemanager.hierarchyNodes.listEffectiveTags` for organizations, folders, and projects, plus the matching per-service permissions such as `compute.instances.listEffectiveTags` or `storage.buckets.listEffectiveTags` for scanned asset types); bundled in `roles/resourcemanager.tagViewer` |
| Quota project header (only when `quota_project_id` is set) | `x-goog-user-project: {quota_project_id}` on the calls above | `serviceusage.services.use` on the quota project |

Content families beyond the three in the example
(`ORG_POLICY`, `ACCESS_POLICY`, `OS_INVENTORY`) are accepted by
the runtime validators; enable one only together with the
matching read-only `cloudasset.assets.list*` permission for
that content type. The example config sticks to `RESOURCE`,
`IAM_POLICY`, and `RELATIONSHIP`.

### The OAuth scope is not the authorization

ADC requests the `https://www.googleapis.com/auth/cloud-platform`
OAuth token scope, because `assets.list` accepts that scope (it
is pinned in code as `CloudAssetInventoryOAuthScope`). That
token scope is broad, so do not rely on it for least privilege:
**actual authorization is enforced by the scoped, read-only IAM
roles below**, granted only on the resources being scanned. The
collector's own code paths are GET-only regardless of the token
scope.

### Predefined roles to grant

| Role | Grant on | Required when |
|---|---|---|
| `roles/cloudasset.viewer` | The target organization, folder, or project named by the scope | Always |
| `roles/resourcemanager.tagViewer` | The target organization, folder, or project | Only when `direct_tags_enabled` or `effective_tags_enabled` is true |
| `roles/serviceusage.serviceUsageConsumer` | The `quota_project_id` project (a different resource than the target, so it is a separate binding) | Only when `quota_project_id` is set |

Do not grant the broad basic roles (`roles/owner`, `roles/editor`, `roles/viewer`) or any write role: none of
the calls above need one, and the collector never makes a write
call to be authorized.

### Minimal custom role instead

If you would rather grant one custom role than the predefined
viewers, this role carries exactly the permissions in the table
above and nothing else — no write or data-plane permissions:

```yaml
name: organizations/{organization}/roles/eshuCollectorReadOnly
title: Eshu GCP collector (read-only)
description: Read-only Cloud Asset Inventory and tag reads for the Eshu GCP collector.
includedPermissions:
  - cloudasset.assets.listResource
  - cloudasset.assets.listIamPolicy
  # Uncomment only on the quota project, only when quota_project_id is set:
  # - serviceusage.services.use
stage: GA
```

Bind the Cloud Asset Inventory permissions on each target
organization, folder, or project the scopes name. When tag
reads are enabled (`direct_tags_enabled` or
`effective_tags_enabled`), bind `roles/resourcemanager.tagViewer`
alongside the custom role — or grant the exact per-resource
`*.listTagBindings` / `*.listEffectiveTags` permissions for the
scanned asset types. Bind `serviceusage.services.use` separately
on the quota project when `quota_project_id` is set; one claim
carries at most one quota project.

Redaction key material comes only from the `ESHU_GCP_REDACTION_KEY`
environment variable; config names that variable, never its value.
One claim uses one ADC identity and one quota project, so scopes
naming different `credential_ref` values return a terminal result.

## Environment variables

Only these process environment variables are read by the
collector binary, its `seed` subcommand, or the Google ADC
library it uses. There are no others to set.

| Variable | Required | Read by | What it does |
|---|---|---|---|
| `ESHU_GCP_REDACTION_KEY` | Yes for live claims | The collector (`source.redactionKeyEnv` must name exactly this variable; the value is looked up at claim time) | Holds the redaction key material used to fingerprint sensitive values before facts leave the process. Config names the variable, never its value. The offline fixture path uses a built-in smoke key and does not read this variable. |
| `GOOGLE_APPLICATION_CREDENTIALS` | Only for ADC credentials-file setups | The Google ADC library (`google.DefaultTokenSource`), not collector code directly | Points ADC at a service-account or authorized-user credentials file. ADC setups backed by the metadata server or Workload Identity Federation need no variable. |
| `COLLECTOR_IMAGE_REF` | Only for the `seed` subcommand when `--image-ref` is omitted | The collector's `seed` command | Supplies the digest-pinned `@sha256:` image reference stamped into the seeded manifest. The `--image-ref` flag wins when both are set. |

## Claim budget

One claim is bounded by the limits above (defaults: 5,000 records,
65,536 payload bytes per fact, 300 seconds, 4,128,768 result
bytes). One input page document is capped at 32 MiB. A single fact
payload over the per-fact limit still fails terminal. A claim that
only goes over the record or page byte budget instead truncates to
a partial result that carries a `gcp_collection_warning` fact and
fits the page budget. If a scope keeps blowing the budget, shard
it by asset family, content family, or location bucket.

---

Looking for what comes out the other side? See [Facts](facts.md).
Stuck on a value? [Troubleshoot](../guides/troubleshoot.md) covers
the failures people hit most.
