# Least-privilege GCP IAM for `eshu-collector-gcp-cloud`

This collector queries only read-only metadata endpoints over `HTTP GET`. It never calls a Google Cloud write API and never reads data-plane contents (such as Cloud Storage object bytes, Secret Manager secret payloads, or BigQuery table rows).

## APIs queried and required IAM roles

Every live API call in `gcpruntime/` targets one of the three REST endpoints below. Grant only the roles required for the features enabled in your activation config ([config.example.json](../../config.example.json)).

| GCP API endpoint (method) | When called | Required IAM permission(s) | Predefined read-only IAM role | Where to bind |
|---|---|---|---|---|
| `GET cloudasset.googleapis.com/v1/{parent}/assets` | Always in live mode | One or more of `cloudasset.assets.listResource`, `cloudasset.assets.listIamPolicy`, `cloudasset.assets.listOrgPolicy`, `cloudasset.assets.listAccessPolicy`, `cloudasset.assets.listOSInventories` depending on the requested `contentType` | `roles/cloudasset.viewer` | Claimed organization, folder, or project |
| `GET cloudresourcemanager.googleapis.com/v3/tagBindings` | Only when `scopes[].direct_tags_enabled` is `true` | `resourcemanager.hierarchyNodes.listTagBindings` plus per-service `<service>.<resource>.listTagBindings` permissions for full resource `parent` names | `roles/resourcemanager.tagViewer` | Claimed organization, folder, or project |
| `GET cloudresourcemanager.googleapis.com/v3/effectiveTags` | Only when `scopes[].effective_tags_enabled` is `true` | `resourcemanager.hierarchyNodes.listEffectiveTags` plus per-service `<service>.<resource>.listEffectiveTags` permissions for full resource `parent` names | `roles/resourcemanager.tagViewer` | Claimed organization, folder, or project |
| `x-goog-user-project` header on CAI and tag requests | Only when `scopes[].quota_project_id` is non-empty (typically local user ADC) | `serviceusage.services.use` | `roles/serviceusage.serviceUsageConsumer` | Configured `quota_project_id` |

### Why per-service viewer roles are not required

All resource inventory, relationships, IAM policies, DNS records, and container or machine image references come from Cloud Asset Inventory (`cloudasset.googleapis.com/v1/{parent}/assets`). The collector does not call Compute Engine, GKE, Cloud Storage, Cloud SQL, Cloud DNS, or IAM service APIs directly.

- Do not bind primitive roles (`roles/viewer`, `roles/editor`, `roles/owner`).
- Do not bind data-plane roles (`roles/storage.objectViewer`, `roles/secretmanager.secretAccessor`, `roles/bigquery.dataViewer`).
- `roles/cloudasset.viewer` grants metadata-only Cloud Asset Inventory reads without data-plane access.

## Enable required Google Cloud APIs

Enable these APIs in the service account's project (or in `quota_project_id` when using user credentials):

- `cloudasset.googleapis.com` (required for live collection)
- `cloudresourcemanager.googleapis.com` (required only when `direct_tags_enabled` or `effective_tags_enabled` is `true`)

## Example IAM bindings

Replace `PROJECT_ID` (or use `gcloud resource-manager folders add-iam-policy-binding` / `gcloud organizations add-iam-policy-binding` for folder or organization scopes) and `COLLECTOR_SA_EMAIL` with your dedicated read-only service account:

```bash
# Required: read-only Cloud Asset Inventory access on the claimed scope
gcloud projects add-iam-policy-binding PROJECT_ID \
  --member="serviceAccount:COLLECTOR_SA_EMAIL" \
  --role="roles/cloudasset.viewer"

# Optional: only needed when direct_tags_enabled or effective_tags_enabled is true
gcloud projects add-iam-policy-binding PROJECT_ID \
  --member="serviceAccount:COLLECTOR_SA_EMAIL" \
  --role="roles/resourcemanager.tagViewer"
```

### Optional minimal custom role

Binding the predefined `roles/cloudasset.viewer` role covers all supported `assets.list` `contentType` values without manual permission tracking. If you still want a narrower custom role for Cloud Asset Inventory, create one containing only the permissions for your configured `scopes[].content_families`:

```yaml
# custom-role-cloudasset.yaml
title: Eshu Cloud Asset Reader
description: Minimal read-only Cloud Asset Inventory access for eshu-collector-gcp-cloud.
stage: GA
includedPermissions:
  - cloudasset.assets.listResource
  - cloudasset.assets.listIamPolicy
  # Include only if enabled in scopes[].content_families:
  # - cloudasset.assets.listOrgPolicy
  # - cloudasset.assets.listAccessPolicy
  # - cloudasset.assets.listOSInventories
```

```json
{
  "title": "Eshu Cloud Asset Reader",
  "description": "Minimal read-only Cloud Asset Inventory access for eshu-collector-gcp-cloud.",
  "stage": "GA",
  "includedPermissions": [
    "cloudasset.assets.listResource",
    "cloudasset.assets.listIamPolicy"
  ]
}
```

```bash
gcloud iam roles create eshuCloudAssetReader \
  --project=PROJECT_ID \
  --file=custom-role-cloudasset.yaml
```

- When `scopes[].direct_tags_enabled` or `scopes[].effective_tags_enabled` is `true`, bind the predefined `roles/resourcemanager.tagViewer` role rather than maintaining a partial custom-role permission list. Tag lookups pass full resource names (such as a Compute Engine instance) as `parent`, which require `resourcemanager.hierarchyNodes.listTagBindings`/`resourcemanager.hierarchyNodes.listEffectiveTags` plus per-service `<service>.<resource>.listTagBindings`/`listEffectiveTags` permissions bundled by `roles/resourcemanager.tagViewer`.

## OAuth2 token scope vs. IAM authorization

`gcpruntime.NewADCLiveClient` obtains an Application Default Credentials (ADC) access token with `catalog.CloudAssetInventoryOAuthScope` (GCP's `cloud-platform` OAuth2 scope, defined in `gcpcloud/catalog/gcp_runtime.go`), because the Cloud Asset Inventory REST API requires that OAuth2 scope on access tokens.

In Google Cloud, an OAuth2 token scope does not grant permissions by itself: effective access is always the intersection of the OAuth2 scope on the token and the IAM roles bound to the principal. Binding only `roles/cloudasset.viewer` (plus `roles/resourcemanager.tagViewer` when tags are enabled) ensures the principal cannot call write APIs or read data-plane contents. At the transport layer, `gcpruntime.LiveClient` only issues `HTTP GET` requests to the three paths in the table above.

## Credential delivery

- Prefer GKE Workload Identity or Workload Identity Federation over static service-account JSON keys. Workload Identity principals bill quota to their own project, so `scopes[].quota_project_id` stays empty.
- `scopes[].credential_ref` carries a logical credential name only, never key material.
- One claim uses one ADC identity; an activation whose scopes name different `credential_ref` values fails closed with `multi-credential-activations-unsupported`.

---

See [Deployment and Configuration](../deployment.md#configuration) for all scope fields and [Troubleshooting](../deployment.md#operations-budget-and-troubleshooting) if a live run reports `403` permission-denied warnings.
