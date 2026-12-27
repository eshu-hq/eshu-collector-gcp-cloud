# Troubleshoot

Start with the symptom you have. Most of these end at a config value or IAM binding, so keep [Configuration](../reference/configuration.md) and [GCP read-only IAM](../reference/gcp-readonly-iam.md) handy.

- Terminal result about credentials (`multi-credential-activations-unsupported`)? Your scopes name different `credential_ref` values. One claim uses one ADC identity, so split the activation by credential.
- Permission denied (`403`) or `partial_permission` warnings? Confirm the collector identity holds `roles/cloudasset.viewer` on the claimed organization, folder, or project (and `roles/resourcemanager.tagViewer` if `direct_tags_enabled` or `effective_tags_enabled` is enabled). For local user ADC (`gcloud auth application-default login`), also set `scopes[].quota_project_id` to a project where the user holds `roles/serviceusage.serviceUsageConsumer` and `cloudasset.googleapis.com` is enabled.
- Partial results with a collection warning, or rare `page-budget-exceeded` failures? The result document outgrew `maxPageBytes`, so facts truncate to fit. Shard the scope by asset family, content family, or location bucket before raising the limit.
- Empty result you didn't expect? Check the `cursor_decision` line on stderr. `unchanged` means the scan matched the host scope cursor (or `freshness.previousDigest` when no cursor was injected), and the fact-free `unchanged` result is on purpose. A full emit still happens at least every 24 hours.
- Scope reports terminal instead of partial? That's by design. A scope that can't be scanned fails closed, and no claim reports complete for a scope it didn't read.

## Still stuck?

Re-read the failure flow in [Diagrams](../diagrams/README.md#3-when-something-goes-wrong) and check which branch your run took. If the result looks complete but wrong, compare it against [Facts](../reference/facts.md) before suspecting the source.
