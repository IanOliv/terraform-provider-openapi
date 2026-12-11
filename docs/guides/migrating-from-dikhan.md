# Migrating from the Dikhan provider

This guide is for teams that manage APIs with
[`dikhan/terraform-provider-openapi`](https://github.com/dikhan/terraform-provider-openapi) and
want to move to this provider. It maps every Dikhan extension and plugin configuration feature
to its equivalent here, shows each one side by side, lists the differences that affect state and
ends with a checklist.

The two providers are separate Terraform providers with separate source addresses, so a
migration is a re-import, not an upgrade: existing Dikhan state is not read by this provider.

The comparison was made against the Dikhan sources at commit `53c0585`; the full, source-backed
comparison is the [parity matrix](../architecture/parity/dikhan-parity-matrix.md), and the
capabilities that are deliberately absent are explained in
[ADR 0017](../architecture/decisions/0017-dikhan-parity-capabilities-not-implemented.md).
The Dikhan snippets below are illustrative and written for this guide.


## Prerequisite: OpenAPI 3

Dikhan reads Swagger 2.0 only. This provider reads OpenAPI 3 only and fails at startup on a
Swagger 2.0 document ([ADR 0005](../architecture/decisions/0005-oas3-only.md)). Convert the spec
first, with your API framework's OpenAPI 3 generator or a converter, then apply the mapping
below. The main structural changes that matter here:

| Swagger 2.0 | OpenAPI 3 |
|---|---|
| `definitions` | `components.schemas` |
| `securityDefinitions` | `components.securitySchemes` |
| `in: body` parameter | `requestBody.content.application/json.schema` |
| response `schema` | response `content.application/json.schema` |
| `host`, `basePath`, `schemes` | not read here: the base URL is the provider attribute `url` (or `OPENAPI_URL`) |


## Mapping

### Extensions

| Dikhan | Here | Notes |
|---|---|---|
| `x-terraform-exclude-resource` (root `post`) | [`x-tf-exclude: true`](../architecture/extensions/implemented/x-tf-exclude.md) | On the collection or item path item, or any of their operations |
| `x-terraform-resource-name` | [`x-tf-name`](../architecture/extensions/implemented/x-tf-name.md) | Value is the **singular** name; the data source takes the plural |
| `x-terraform-field-name` | [`x-tf-field-name`](../architecture/extensions/implemented/x-tf-field-name.md) | Value matches `^[a-z][a-z0-9_]*$` |
| `x-terraform-id` (on a property) | [`x-primary-key`](../architecture/extensions/implemented/x-primary-key.md) (on the item schema, naming the property) | `string` or `integer` property |
| `x-terraform-immutable` | `x-immutable: true` + [`x-tf-on-change: error`](../architecture/extensions/implemented/x-tf-on-change.md) | Rejected at plan time here, at apply time in Dikhan |
| `x-terraform-force-new` | [`x-immutable: true`](../architecture/extensions/implemented/x-immutable.md) | A change plans a replacement |
| `x-terraform-computed` | [`x-computed: true`](../architecture/extensions/implemented/x-computed.md) | Optional and computed when writable |
| `x-terraform-sensitive` | [`x-sensitive: true`](../architecture/extensions/implemented/x-sensitive.md) | Names such as `password` or `token` are also sensitive by default; `x-sensitive: false` opts out |
| `x-terraform-ignore-order`, `x-ignore-order` | [`x-unordered: true`](../architecture/extensions/implemented/x-unordered.md) | Different state: see [Ordering](#ordering) |
| `x-terraform-resource-timeout` | [`x-timeout`](../architecture/extensions/implemented/x-timeout.md) | Default 20 minutes here, 10 in Dikhan |
| `x-terraform-header` | none: standard `in: header` parameters | Values through the provider attribute `headers` |
| apiKey `securityDefinitions` and `security` | standard `components.securitySchemes` and `security` | Values through the provider attribute `credentials` |
| `x-terraform-authentication-scheme-bearer` | none: `type: http`, `scheme: bearer` | [Rejected](../architecture/extensions/rejected/x-terraform-authentication-scheme-bearer.md) |
| `x-terraform-refresh-token-url` | not supported | [ADR 0017 (b)](../architecture/decisions/0017-dikhan-parity-capabilities-not-implemented.md#b-token-refresh-and-oauth2) |
| `x-terraform-resource-poll-enabled`, `-poll-completed-statuses`, `-poll-pending-statuses`, `x-terraform-field-status` | not supported | Issue #4; [ADR 0017 (a)](../architecture/decisions/0017-dikhan-parity-capabilities-not-implemented.md#a-status-driven-asynchronous-polling) |
| `x-terraform-resource-host` | not supported | Provider aliases; [ADR 0017 (e)](../architecture/decisions/0017-dikhan-parity-capabilities-not-implemented.md#e-per-resource-host-override-and-multi-region) |
| `x-terraform-provider-multiregion-fqdn`, `x-terraform-provider-regions` | not supported | Provider aliases; [ADR 0017 (e)](../architecture/decisions/0017-dikhan-parity-capabilities-not-implemented.md#e-per-resource-host-override-and-multi-region) |
| `x-terraform-complex-object-legacy-config` | not applicable | Objects are nested attributes |

Dikhan spellings are not accepted as aliases: a spec with only `x-terraform-*` extensions loads,
but the extensions have no effect.

### Plugin configuration and environment

| Dikhan | Here |
|---|---|
| Spec from `OTF_VAR_<name>_SWAGGER_URL` or `services.<name>.swagger-url` | `OPENAPI_SPEC` (one spec) or `OPENAPI_MANIFEST` (several; [multi-spec.md](multi-spec.md)) |
| One binary per API through symlinks `terraform-provider-<name>` | One binary; several APIs through the service manifest and one provider alias per service |
| Type prefix from the binary name | `OPENAPI_PREFIX` (default `openapi`), plus the service prefix in manifest mode |
| `insecure_skip_verify` for the spec download | not supported: spec and manifest downloads always verify TLS |
| `OTF_INSECURE_SKIP_VERIFY` for API calls | provider attribute `insecure` or `OPENAPI_INSECURE` (`OPENAPI_<SERVICE>_INSECURE`) |
| `schema_configuration` (`default_value`, `cmd`, external file) | not supported: Terraform variables and `OPENAPI_*` variables; [ADR 0017 (c)](../architecture/decisions/0017-dikhan-parity-capabilities-not-implemented.md#c-values-from-a-plugin-configuration-file-external-commands-or-files) |
| `telemetry` (Graphite, HTTP endpoint) | not supported: `TF_LOG`; [ADR 0017 (d)](../architecture/decisions/0017-dikhan-parity-capabilities-not-implemented.md#d-telemetry) |
| `<resource>_instance` data source; collection data source with `filter` | list data source plus filtering in HCL; [ADR 0017 (f)](../architecture/decisions/0017-dikhan-parity-capabilities-not-implemented.md#f-single-instance-data-source) |
| Version suffix from the path (`cdns_v1`) | not supported (issue #2); use `x-tf-name` |
| Provider attribute per security definition and per header | `credentials` and `headers` maps |


## Side by side

Every OpenAPI 3 and HCL snippet below uses only behaviour covered by the acceptance tests named
with it. Type names are those of single-spec mode with the default prefix `openapi`.

### Hide a resource, rename a resource and an attribute, choose the identity

Dikhan (Swagger 2.0):

```yaml
paths:
  /buckets:
    x-terraform-resource-name: storage_buckets
    post:
      parameters:
        - in: body
          name: body
          schema: {$ref: "#/definitions/Bucket"}
  /buckets/{slug}:
    get: {…}
  /audits:
    post:
      x-terraform-exclude-resource: true
definitions:
  Bucket:
    properties:
      slug: {type: string, x-terraform-id: true}
      displayName: {type: string, x-terraform-field-name: label}
```

Here (OpenAPI 3):

```yaml
paths:
  /buckets/:
    x-tf-name: storage_bucket          # singular
    post:
      requestBody:
        content:
          application/json:
            schema: {$ref: "#/components/schemas/BucketWrite"}
  /buckets/{slug}/:
    get:
      responses:
        "200":
          content:
            application/json:
              schema: {$ref: "#/components/schemas/Bucket"}
  /audits/:
    x-tf-exclude: true
components:
  schemas:
    Bucket:
      type: object
      x-primary-key: slug              # on the item schema, names the property
      properties:
        id: {type: integer, readOnly: true}
        slug: {type: string}
        displayName: {type: string, x-tf-field-name: label}
```

```hcl
resource "openapi_storage_bucket" "b" {
  slug  = "assets"      # identity: used in /buckets/assets/ and by import
  label = "Assets"      # sent as displayName
}

data "openapi_storage_buckets" "all" {}
```

`terraform import openapi_storage_bucket.b assets`. Evidence:
`TestAccDiscoveryControls_legacyRenamedResource`, `TestAccPrimaryKey_clientAssignedKey`,
`TestAccDiscoveryControls_excludedTypesUnknown`, `TestAccParity_twoServicesCombined`.

### Nested resources

Dikhan (Swagger 2.0):

```yaml
paths:
  /projects/{project_id}/variables:
    post: {…}
  /projects/{project_id}/variables/{id}:
    get: {…}
```

```hcl
resource "openapi_projects_variables" "v" {
  projects_id = openapi_projects.p.id
}
```

Here (OpenAPI 3):

```yaml
paths:
  /projects/{project}/variables/:
    get: {…}
    post: {…}
  /projects/{project}/variables/{key}/:
    get: {…}
    patch: {…}
    delete: {…}
components:
  schemas:
    Variable:
      type: object
      x-primary-key: "{project}:{key}"   # optional: the import ID format
      properties:
        key: {type: string}
        value: {type: string}
```

```hcl
resource "openapi_project_variable" "v" {
  project = openapi_project.p.id   # parent: named after the path parameter
  key     = "APP_MODE"
  value   = "dev"
}
```

`terraform import openapi_project_variable.v 1:APP_MODE`; without the braces format the import ID
is `<parents>/<identity>` (`1/APP_MODE`). Evidence: `TestAccNested_oneLevel`,
`TestAccNested_twoLevel`, `TestAccParity_twoServicesCombined`. See
[nested-resources.md](nested-resources.md).

### Authentication and headers

Dikhan (Swagger 2.0):

```yaml
securityDefinitions:
  store_key: {type: apiKey, in: header, name: X-API-Key}
security:
  - store_key: []
paths:
  /buckets:
    post:
      parameters:
        - {in: header, name: X-Tenant, required: true, type: string, x-terraform-header: tenant}
```

```hcl
provider "openapi" {
  store_key = var.store_key
  tenant    = "tenant-a"
}
```

Here (OpenAPI 3):

```yaml
components:
  securitySchemes:
    store_key: {type: apiKey, in: header, name: X-API-Key}
security:
  - store_key: []
paths:
  /buckets/:
    parameters:
      - {name: X-Tenant, in: header, required: true, schema: {type: string}}
```

```hcl
provider "openapi" {
  url         = "https://store.example.test/api/v1"
  credentials = { store_key = var.store_key }    # or OPENAPI_CREDENTIAL_STORE_KEY
  headers     = { "X-Tenant" = "tenant-a" }      # or OPENAPI_HEADER_X_TENANT
}
```

HTTP basic is `credentials = { basic_scheme = "user:password" }` and HTTP bearer takes the token.
Evidence: `TestAccAuth_apiKeyHeader`, `TestAccAuth_basicCredential`,
`TestAccAuth_headerOnlyOnDeclaringOperations`, `TestAccParity_twoServicesCombined`. See
[authentication.md](authentication.md).

### Immutable fields: reject or replace

Dikhan (Swagger 2.0):

```yaml
properties:
  scope: {type: string, x-terraform-immutable: true}   # update refused
  zone:  {type: string, x-terraform-force-new: true}   # resource replaced
```

Here (OpenAPI 3):

```yaml
properties:
  scope:
    type: string
    x-immutable: true
    x-tf-on-change: error      # the plan fails; no request is made
  zone:
    type: string
    x-immutable: true          # the plan replaces the resource
```

A deliberate replacement of a resource with a rejected change is
`terraform apply -replace=<resource address>`. Evidence: `TestAccOnChange_rejectAndReplace`,
`TestAccParity_twoServicesCombined`.

### Several APIs

Dikhan serves one API per binary name. Here one provider serves several APIs from a manifest,
each provider alias bound to one service with its own URL and credentials:

```yaml
# OPENAPI_MANIFEST
version: "1.0"
services:
  store: {spec: ./store.yaml}
  ci:    {spec: ./ci.yaml}
```

```hcl
provider "openapi" {
  alias   = "store"
  service = "store"            # OPENAPI_STORE_URL, OPENAPI_STORE_CREDENTIAL_<NAME>, …
}

provider "openapi" {
  alias   = "ci"
  service = "ci"
}

resource "openapi_store_storage_bucket" "b" {
  provider = openapi.store
  slug     = "assets"
  label    = "Assets"
}

resource "openapi_ci_project" "p" {
  provider  = openapi.ci
  name      = "build"
  bucket_id = openapi_store_storage_bucket.b.id
}
```

Evidence: `TestAccManifest_twoServicesCrossReference`, `TestAccParity_twoServicesCombined`. See
[multi-spec.md](multi-spec.md).

### Reading one item

Dikhan's `openapi_<resource>_instance` and filtered collection data sources have no counterpart.
Filter the list data source instead:

```hcl
data "openapi_project_variables" "all" {
  project = openapi_project.p.id
}

locals {
  app_mode = one([for v in data.openapi_project_variables.all.items : v.value if v.key == "APP_MODE"])
}
```

`one()` fails when several items match and returns `null` when none does; Dikhan fails in both
cases. The list data source makes one `GET` and does not follow pagination. Evidence:
`TestAccParity_twoServicesCombined`.


## Differences that affect state

### Resource type names

* Here a resource type is the **singular** of the last path segment and the data source the
  plural: `/buckets/` gives `openapi_bucket` and `openapi_buckets`. Dikhan keeps the path segment
  (`openapi_buckets`) and appends a version segment (`_v1`).
* A nested type joins every literal segment, singularised: `openapi_project_variable`. Dikhan
  joins the parent and child names.
* In manifest mode the service prefix is inserted: `openapi_<service prefix>_<name>`.
* `x-tf-name` restores a chosen name, within the rules of
  [discovery-controls.md](discovery-controls.md).

### Identity and the `id` attribute

* There is no synthetic `id`. The identity is the property named by `x-primary-key`, else the
  property `id`, and it keeps its attribute name (`slug`, or a `x-tf-field-name`). A property
  named `id` that is not the identity is an ordinary attribute with its API type.
* Expressions such as `openapi_x.y.id` work only when the resource has an `id` property.
* A writable `x-primary-key` property is set by the user and replaces the resource when it
  changes.

### Import IDs

| Resource | Dikhan | Here |
|---|---|---|
| Flat | the id | the identity value |
| Nested | `<parent ids>/<id>` | `<parent values>/<identity>`, or the braces `x-primary-key` format such as `1:APP_MODE` |

Parent attributes are named after the path parameter here (`{project}` gives `project`,
`parent_project` when the item has its own `project` property). Dikhan names them
`<parent resource name>_id`.

### Immutable fields

* `x-tf-on-change: error` fails the **plan** when the value changes, including a change from or
  to null, with no request. Dikhan's `x-terraform-immutable` fails the **apply**, after reading
  the remote resource. A value unknown at plan time is checked again before the update request.
* `x-immutable` alone plans a replacement on a change, like Dikhan's `x-terraform-force-new`,
  and keeps the prior value in the plan instead of showing it as unknown.

### Ordering

* `x-unordered: true` stores the list **sorted**, in the plan and in state; with
  `uniqueItems: true` the attribute is a set. Dikhan's `x-terraform-ignore-order` keeps the
  order written in the configuration. Expressions that index such a list (`[0]`) can return a
  different element after migration.

### Authentication

* With only `token` set, the token is sent as a bearer token on every request and the spec's
  `security` is ignored, as in earlier versions of this provider. Set the API key or basic
  credential through `credentials` to have the spec's security applied.
* Among several alternatives of a `security` requirement the first one whose credentials are
  all configured is used; Dikhan uses the first one listed.
* A configured header is sent only on the operations that declare it.

### Timeouts

* The default timeout of an operation without `x-timeout` is 20 minutes here, 10 minutes in
  Dikhan.


## Checklist

1. Convert the spec to OpenAPI 3. A resource needs a collection path and an item path whose
   `get` answers `200` with a JSON object schema; `post` on the collection enables create.
2. Rename the extensions with the [mapping](#extensions). Remove the ones marked not supported,
   or keep them: they are ignored.
3. Replace `securityDefinitions` with `components.securitySchemes`, use `type: http` for bearer
   and basic, and drop `x-terraform-header` (keep the `in: header` parameters).
4. Replace the plugin configuration file: spec location in `OPENAPI_SPEC` or a manifest in
   `OPENAPI_MANIFEST`, secrets in Terraform variables or `OPENAPI_*CREDENTIAL_*` and
   `OPENAPI_*HEADER_*` variables, `insecure` for the API client.
5. List the type names the provider registers with the catalog data source
   `data "openapi_manifest" "all" {}` and update resource blocks, references and attribute names
   (`x-tf-field-name`, parent attributes, identity attribute).
6. Replace `_instance` and filtered data sources with list data sources filtered in HCL.
7. Move state in two applies, without touching the API objects, as in
   [multi-spec.md](multi-spec.md#migrating-from-single-spec-mode): first replace each Dikhan
   resource block with a `removed` block (`lifecycle { destroy = false }`) and apply; then write
   the resource for this provider with an `import` block, using the import ID formats above, and
   apply. A `moved` block cannot do it: this provider implements no move-state support.
8. Run `terraform plan`: it must show only the imports and no change. A change usually means a
   renamed attribute, a sorted list or a default that differs.
9. Remove the Dikhan provider from `required_providers` once its state is empty.
