# 17. Dikhan parity: capabilities not implemented

Date: 2026-12-11


## Status

Accepted


## Context

Issue #6 compared this provider with the Dikhan provider (`dikhan/terraform-provider-openapi`,
read at commit `53c0585`) and implemented, in phases 2 to 6, the capabilities the comparison
called for: discovery controls (ADR 0013), resource identity (ADR 0008), nested resources
(ADR 0014), authentication, headers and user agent (ADR 0015) and the reject-on-update policy
(ADR 0016). The final state is in the
[parity matrix](../parity/dikhan-parity-matrix.md).

This record closes the issue by stating, for every Dikhan capability that is **not** implemented,
the decision and the reason, so that a user migrating from Dikhan, or a future contributor, does
not have to reconstruct them. Each subsection names what Dikhan does (with its source path in the
clone), what this provider offers instead, and when the decision should be revisited.

Two rules carried over from earlier records shape every decision: the spec is the single source
of truth for discovery and Terraform configuration is the source of truth for deployment
(ADR 0003, ADR 0007); credentials and endpoints never cross services and never appear in
diagnostics (ADR 0012, ADR 0015).


## Decision

### (a) Status-driven asynchronous polling

Dikhan polls a resource after a `202` until a status field reaches a completed value
(`x-terraform-resource-poll-enabled`, `-completed-statuses`, `-pending-statuses`,
`x-terraform-field-status`; `openapi/openapi_v2_resource.go:64-66`,
`openapi/resource_factory.go:349`).

**Not implemented in issue #6.** Issue #4 owns asynchronous polling and the resource state
machine; the design is [ADR 0009](0009-async-polling-design.md) (status Undecided) and the
draft extension is [`x-tf-status`](../extensions/undecided/x-tf-status.md). Duplicating it here
would fix the design before issue #4 decides it. Today a create must answer `201` or `200` and
an update `200` (`internal/provider/client.go:196,238`); a delete retries on `409` and then
polls the item with `GET` until `404` (`Client.Delete`, `internal/provider/client.go:295-347`).

### (b) Token refresh and OAuth2

Dikhan exchanges a refresh token at `x-terraform-refresh-token-url`
(`openapi/openapi_v2_security.go:9`).

**Rejected** by [ADR 0015](0015-authentication-security-schemes-headers-user-agent.md#token-refresh-and-oauth2-not-implemented),
with OAuth2 flows: they need a token endpoint, client secrets kept by the provider and renewal
during long applies, configuration that the spec does not carry. Tokens are obtained outside the
provider and passed through `token` or `credentials`. The extension page is
[rejected/x-terraform-refresh-token-url.md](../extensions/rejected/x-terraform-refresh-token-url.md).

### (c) Values from a plugin configuration file, external commands or files

Dikhan reads `terraform-provider-openapi.yaml` (or `OTF_VAR_<name>_PLUGIN_CONFIGURATION_FILE`).
Per service it holds the spec location, `insecure_skip_verify` for the spec download, and
`schema_configuration` entries that give a provider configuration property a `default_value`,
the output of a `cmd` run before the value is assigned, or a value read from an external file
(`docs/plugin_configuration_schema.md:65-100`, `openapi/plugin_config_services.go`). When the
command or the file fails, Dikhan logs the error and continues with an empty value
(`docs/plugin_configuration_schema.md:83,86`).

**Not implemented.**

* Running commands and reading files to inject provider values duplicates what Terraform
  already provides: input variables, `sensitive` variables, environment variables
  (`OPENAPI_*`, see [authentication.md](../../guides/authentication.md)) and data sources such
  as `external` or a secret manager's provider. Those are visible in the configuration and
  plan; a side file next to the binary is not.
* A provider that executes arbitrary commands at startup widens the attack surface of every
  Terraform run that loads it, and a value that silently falls back to empty is the opposite of
  the fail-closed rule of this provider.
* Loading several services from one file is covered by the service manifest
  (`OPENAPI_MANIFEST`, [ADR 0012](0012-multi-spec-manifest-engine.md)), which is read before
  schema discovery, validated strictly, and binds each provider alias to one service.

### (d) Telemetry

Dikhan can push counters to Graphite or to an HTTP endpoint (`telemetry.graphite`,
`telemetry.http_endpoint`; `openapi/plugin_config_telemetry*.go`).

**Not implemented.** The provider makes no network call other than to the API of the bound
service (`newClient`, `internal/provider/client.go:60`) and, at startup, to the spec and
manifest locations when they are URLs (`readSource`, `internal/spec/loader.go:37`;
`fetchSource`, `internal/spec/manifest.go:248`).
Sending metrics to a third endpoint would add a destination for data about the managed
infrastructure that the operator must secure. The supported observability path is Terraform's
own logging: the provider writes structured `tflog` entries (registration, API calls at the
levels set by `ok_api_calls_log_level` and `ko_api_calls_log_level`, with secrets redacted) that
`TF_LOG` and `TF_LOG_PATH` control. Revisit only with a concrete need, through OpenTelemetry
rather than a provider-specific exporter.

### (e) Per-resource host override and multi-region

Dikhan has `x-terraform-resource-host` and `x-terraform-provider-multiregion-fqdn` with
`x-terraform-provider-regions` (`openapi/openapi_v2_resource.go:69`,
`openapi/openapi_v2_backend_configuration.go:13-14`).

**Stays excluded** per [ADR 0007](0007-no-multiregion-no-per-resource-host.md). Provider aliases
with different `url` values cover several endpoints, and the service manifest (ADR 0012) covers
several APIs, each alias bound to one service with its own URL and credentials. A host chosen by
the spec would also let a spec author direct the credentials of a provider configuration to a
host the operator never configured; with aliases the operator chooses every destination.

### (f) Single-instance data source

Dikhan registers `<resource>_instance` (a `GET` of one item by `id`,
`openapi/data_source_instance_factory.go`) and a collection data source with `filter` blocks that
must match exactly one item (`openapi/data_source_factory.go:107-123`).

**Not implemented.** This provider registers, per resource with a collection `GET`, one list data
source `<prefix>_<plural>` (nested ones take the parent attributes as arguments) and the catalog
data source `<prefix>_manifest` (`OpenAPIProvider.DataSources`,
`internal/provider/provider.go:406-432`). The list data source makes one `GET` of the collection
and exposes every returned item in `items`; it has no filter argument and follows no pagination
(`DynamicDataSource.Read`, `internal/provider/datasource.go:89-166`; `Client.List`,
`internal/provider/client.go:248-261`).

The supported alternatives are:

* **Read one item:** filter the list data source in HCL, for example
  `one([for v in data.openapi_ci_project_variables.all.items : v if v.key == "APP_MODE"])`.
  `one()` fails when more than one item matches and returns `null` when none does. The
  acceptance test `TestAccParity_twoServicesCombined` uses this pattern. This works only when
  the collection response contains the wanted item, that is when the API returns it on the first
  page.
* **Manage an existing item:** an `import` block (or `terraform import`) with the identity of the
  item. `TestAccManifest_prefixMigrationRemovedImport` uses `import` blocks.

A single-item data source would need its own schema per resource (an identity argument and, for
nested resources, the parents) and its own identity rules; revisit when a user needs to read an
item that a list cannot return.

### (g) Resource name versioning from the path

Dikhan appends a version segment of the path to the type name (`/v1/cdns` gives `cdns_v1`;
`openapi/openapi_v2_resource.go:169-202`).

**Not implemented here.** API versioning is issue #2, which is out of scope for issue #6. Until
it is decided, two versions of one resource are told apart with `x-tf-name` (ADR 0013).

### (h) Mutual TLS and OpenID Connect

**Not implemented.** `openIdConnect` and `mutualTLS` security schemes are recorded as unsupported
(`DiscoverSecuritySchemes`, `internal/spec/security.go:105-117`); an operation whose only
alternatives use them fails before the request with a message naming the unsupported scheme
(`TestAccAuth_missingCredentialFailsBeforeRequests` shows it for `oauth2`). OpenID Connect is a
token flow and follows (b): obtain the token outside the provider and pass it through `token` or
`credentials`. Mutual TLS needs a client certificate and key per provider configuration, their
storage and rotation, and is left to a separate decision when an API requires it.

### (i) Dikhan extension spellings as aliases

**Not accepted**, per [ADR 0006](0006-extension-naming-bare-vs-x-tf.md) and ADR 0013: accepting
`x-terraform-*` next to the names of this provider would make two names mean the same thing
forever. The [migration guide](../../guides/migrating-from-dikhan.md) maps every Dikhan extension
and plugin configuration feature to its equivalent here, or to the subsection of this record that
explains its absence.


## Consequences

* Every Dikhan capability now has a recorded outcome: implemented (ADRs 0008, 0012 to 0016),
  owned by another issue ((a) issue #4, (g) issue #2) or not implemented with a reason (this
  record).
* Users migrating from Dikhan replace the plugin configuration file with Terraform variables or
  environment variables and the service manifest, telemetry with `TF_LOG`, `<resource>_instance`
  with a filtered list data source or an `import` block, and region or host extensions with
  provider aliases.
* No new extension or provider attribute is added by this record.
