# Terraform Provider OpenAPI (Dynamic)

A dynamic Terraform provider that generates resource types at runtime from an OpenAPI 3
specification. Point it at any OAS3 spec and it exposes every discoverable resource as a Terraform
resource and data source, with support for custom extensions (`x-immutable`, `x-computed`, …).


## Requirements

* Terraform >= 1.8
* `OPENAPI_SPEC` pointing at your OAS3 spec before running `terraform init`, or
  `OPENAPI_MANIFEST` pointing at a [service manifest](#multiple-apis-service-manifest) listing
  several specs


## Environment variables

| Variable | Required | Description |
|---|---|---|
| `OPENAPI_SPEC` | one of | Path or HTTPS URL to the OpenAPI 3 spec (single-spec mode) |
| `OPENAPI_MANIFEST` | one of | Path or HTTPS URL to a service manifest (manifest mode); see [below](#multiple-apis-service-manifest) |
| `OPENAPI_URL` | yes* | Base URL of the API (e.g. `https://api.example.com/v1`) |
| `OPENAPI_TOKEN` | no | Bearer token sent as `Authorization: Bearer …` |
| `OPENAPI_CREDENTIAL_<NAME>` | no | Credential of security scheme `<NAME>`; see [authentication.md](guides/authentication.md) |
| `OPENAPI_HEADER_<NAME>` | no | Value of header parameter `<NAME>`; see [authentication.md](guides/authentication.md) |
| `OPENAPI_INSECURE` | no | Set to `true` to skip TLS certificate verification |
| `OPENAPI_<SERVICE>_URL` / `_TOKEN` / `_INSECURE` | manifest mode | Per-service replacements of `OPENAPI_URL`, `OPENAPI_TOKEN` and `OPENAPI_INSECURE` |
| `OPENAPI_<SERVICE>_CREDENTIAL_<NAME>` / `_HEADER_<NAME>` | manifest mode | Per-service replacements of the credential and header variables |
| `OPENAPI_PREFIX` | no | Resource type name prefix (default `openapi` -> `openapi_<name>`) |
| `OPENAPI_UNTYPED_MODE` | no | How fields with no OAS type are handled (default `json`; see [typing.md](guides/typing.md)) |
| `OPENAPI_OK_LOG_LEVEL` | no | Log level for successful API calls (default `TRACE`) |
| `OPENAPI_KO_LOG_LEVEL` | no | Log level for failed API calls (default `ERROR`) |

Set exactly one of `OPENAPI_SPEC` and `OPENAPI_MANIFEST`; setting both or neither stops the
provider at startup. \*Unless `url` is set in the provider block. In manifest mode
`OPENAPI_URL`, `OPENAPI_TOKEN`, `OPENAPI_INSECURE`, `OPENAPI_CREDENTIAL_*` and `OPENAPI_HEADER_*`
are ignored. `<NAME>` is the scheme or header name in upper case with every character other than
`A-Z` and `0-9` replaced by `_`.


## Provider configuration

```hcl
provider "openapi" {
  url          = "https://api.example.com/v1"
  token        = var.api_token  # or OPENAPI_TOKEN
  insecure     = false
  prefix       = "openapi"      # must match OPENAPI_PREFIX
  untyped_mode = "json"         # must match OPENAPI_UNTYPED_MODE
}
```

All attributes are optional in the provider block if the corresponding environment variable is set.

| Attribute | Type | Environment fallback | Description |
|---|---|---|---|
| `url` | string | `OPENAPI_URL` | Base URL of the API |
| `token` | string, sensitive | `OPENAPI_TOKEN` | Bearer token; sent on every request unless a credential is configured |
| `credentials` | map of string, sensitive | `OPENAPI_CREDENTIAL_<NAME>` per key | Credentials by security scheme name; selects authentication per operation from the spec |
| `headers` | map of string, sensitive | `OPENAPI_HEADER_<NAME>` per key | Values of `in: header` parameters, sent only on declaring operations |
| `insecure` | bool | `OPENAPI_INSECURE` | Skip TLS verification |
| `service` | string | — | Manifest service this configuration is bound to |
| `prefix` | string | `OPENAPI_PREFIX` | Must match the registered prefix |
| `untyped_mode` | string | `OPENAPI_UNTYPED_MODE` | Must match the registered mode |
| `ok_api_calls_log_level` / `ko_api_calls_log_level` | string | `OPENAPI_OK_LOG_LEVEL` / `OPENAPI_KO_LOG_LEVEL` | API call log levels |

In manifest mode the fallbacks are `OPENAPI_<SERVICE>_…` for `url`, `token`, `insecure`,
`credentials` and `headers`.

### Authentication

Without `credentials`, `token` is sent as `Authorization: Bearer` on every request, as in earlier
versions. With at least one credential, each request carries what the OpenAPI `security`
requirement of its operation selects: HTTP bearer, HTTP basic, or an API key in a header, query
parameter or cookie, with AND/OR alternatives and per-operation overrides. `headers` fills
`in: header` parameters. Every request sends `User-Agent: terraform-provider-openapi/<version>`.

```hcl
provider "openapi" {
  credentials = {
    bearerAuth = var.api_token     # components.securitySchemes.bearerAuth (http bearer)
    basicAuth  = "svc:${var.pw}"   # http basic: user:password
  }
  headers = {
    "X-Tenant" = "acme"            # an `in: header` parameter of some operations
  }
}
```

See [authentication.md](guides/authentication.md).

`service` binds the configuration to a service of the manifest; it is rejected in single-spec
mode. See [Multiple APIs](#multiple-apis-service-manifest).

`prefix` and `untyped_mode` are special: resource schemas are built at init time from environment
variables before the provider block is evaluated. Declaring them here lets Terraform detect a
mismatch at configure time instead of silently using the wrong schema.


## Multiple APIs: service manifest

`OPENAPI_MANIFEST` loads several independent OpenAPI 3 contracts into one provider. Each provider
alias is bound to one service with `service` and gets its own URL, token and client. The full
reference, error list and migration steps are in [multi-spec.md](guides/multi-spec.md).

| Manifest key | Required | Rules |
|---|---|---|
| `version` | yes | The quoted string `"1.0"` |
| `services.<name>` | yes, at least one | Name matches `^[a-z][a-z0-9_]*$` |
| `services.<name>.spec` | yes | Local path (relative to the manifest) or HTTP(S) URL |
| `services.<name>.prefix` | no | Defaults to the service name; `""` keeps single-spec type names |

Unknown keys are errors. Downloads time out after 30 seconds.

```yaml
# services.yaml, exported as OPENAPI_MANIFEST
version: "1.0"
services:
  compute:
    spec: ./compute.yaml
  network:
    spec: ./network.yaml
    prefix: net
```

```hcl
# OPENAPI_COMPUTE_URL / _TOKEN and OPENAPI_NETWORK_URL / _TOKEN supply url and token.
provider "openapi" {
  alias   = "compute"
  service = "compute"
}

provider "openapi" {
  alias   = "network"
  service = "network"
}

resource "openapi_compute_vm" "web" {
  provider = openapi.compute
  name     = "web"
}

resource "openapi_net_firewall" "web" {
  provider = openapi.network
  name     = "web"
  vm_id    = openapi_compute_vm.web.id # cross-service reference
}
```

Several aliases may bind to the same service, for example `dev` and `prod` with
`service = "compute"` and different `url` and `token` values. `service` may be omitted only when
the manifest declares a single service.

| Object | Single-spec mode | Manifest mode | Manifest mode, `prefix: ""` |
|---|---|---|---|
| Resource | `openapi_<singular>` | `openapi_<prefix>_<singular>` | `openapi_<singular>` |
| Data source | `openapi_<plural>` | `openapi_<prefix>_<plural>` | `openapi_<plural>` |
| Catalog data source | `openapi_manifest` | `openapi_manifest` | `openapi_manifest` |

(`openapi` is `OPENAPI_PREFIX`.) Errors stop Terraform before any API request:

* invalid manifest, duplicate type names (both owners named as `service/resource`), or both or
  neither mode variables set: startup error;
* unknown `service`, missing `service` with several services, or `service` in single-spec mode:
  provider configuration error;
* a resource used through an alias of another service: `Resource Bound to Another Service`,
  naming the alias fix (`provider = openapi.<alias>`).

Limitations: every alias sees the union schema, so a wrong alias is caught at plan time, not by
`terraform validate`; every provider process loads every spec; renaming a service or a prefix
renames its types and needs the [remove-then-import migration](guides/multi-spec.md#migrating-from-single-spec-mode);
a debug/reattach session cannot serve several provider configurations.


## Resource discovery

At startup the provider reads the spec and walks all paths. A **collection path** (`/vlans/`)
paired with an **item path** (`/vlans/{id}/`) becomes `resource "openapi_vlan"` and
`data "openapi_vlans"`. The GET `200` response schema drives the Terraform schema; the POST
request body determines which fields are writable.

* Multi-segment paths (`/linux-vm/instances/{id}/`) become `openapi_linux_vm_instance`.
* Nested paths (`/projects/{project}/variables/` + `/{key}/`) become
  `openapi_project_variable`, with a required `project` attribute; see
  [nested-resources.md](guides/nested-resources.md).
* A common path prefix shared by all paths (e.g. `/api/v1/`) is stripped before naming.
* Resources without a GET `/{id}/` 200 response are silently skipped.
* A `put` or `patch` on the item path enables Update; without either, any field change forces
  replacement. The request body sent to PATCH/PUT contains only the writable fields (those present
  in the POST body and not marked `x-immutable`).
* A `get` on the collection path enables the data source; without it, no data source is generated.

### Singular vs plural naming

The last path segment is inflected automatically:

* **Resources** use the **singular** form: `/vlans/{id}/` -> `resource "openapi_vlan"`
* **Data sources** use the **plural** form: `/vlans/` -> `data "openapi_vlans"`

Hyphens in path segments are replaced with underscores.

### Discovery controls

Three extensions adjust discovery from the spec. `x-tf-exclude: true` hides a resource,
`x-tf-name` replaces the derived resource name and `x-tf-field-name` replaces an attribute
name while the API keeps the OAS property name:

```yaml
/api/v1/cdns/:
  x-tf-name: content_delivery_network   # openapi_content_delivery_network(s)
  …
/api/v1/secrets/:
  x-tf-exclude: true                     # no openapi_secret, no openapi_secrets
  …
# in the item schema
displayName:
  type: string
  x-tf-field-name: label                 # label = "…" in HCL, "displayName" on the wire
```

```hcl
resource "openapi_content_delivery_network" "edge" {
  label = "edge-1"
}
```

Invalid values and name collisions stop the provider at startup. See
[discovery-controls.md](guides/discovery-controls.md).

See [discoverability.md](guides/discoverability.md) for the built-in manifest data source and
debug tips.


## Field mapping

| OAS3 property | Terraform behaviour |
|---|---|
| camelCase name (e.g. `photoUrls`) | Converted to `snake_case` (`photo_urls`) |
| `x-tf-field-name: <name>` | Attribute named `<name>`; the API keeps the OAS name |
| `readOnly: true` | `Computed: true` — server-managed, never sent in requests |
| present in POST body | `Optional` / `Required` depending on OAS3 `required` |
| absent from POST body | `Computed: true` |
| `default:` | `Optional + Computed` with a static default; see [defaults.md](guides/defaults.md) |
| no declared `type:` | `jsontypes.Normalized` string or startup error; see [typing.md](guides/typing.md) |
| `x-computed: true` | `Computed: true`; plan shows `(known after apply)` on every write |
| `x-unordered: true` | API may return items in any order; combined with `uniqueItems` drives Set vs sorted-List (see [x-unordered.md](architecture/extensions/implemented/x-unordered.md)) |
| `x-immutable: true` | Stable after creation: prior value preserved in plan, changing forces replace |
| `x-immutable: true` + `x-tf-on-change: error` | Changing it fails the plan instead; replacement only with `terraform apply -replace` |
| `x-sensitive: true` | Value redacted in plan and state |
| `x-sensitive: false` | Opt out of auto-sensitive detection (e.g. `num_tokens` contains `token` but is not a secret) |
| name contains `password`, `secret`, `token`, `api_key`, … | Auto-marked sensitive unless `x-sensitive: false` |


## Typing

OAS3 types are mapped to Terraform attribute types at startup. Fields with no declared `type:`
are treated as untyped and handled according to the `untyped_mode` setting.

See [typing.md](guides/typing.md) for the full type mapping and untyped field modes.


## Validation

OAS3 schema constraints (`maxLength`, `minLength`, `pattern`, `minimum`, `maximum`, `enum`) are
automatically translated into Terraform validators applied at plan time. Enum values expressed via
`$ref`, `allOf`, or `oneOf` are all recognised.

See [validators.md](guides/validators.md) for the full list and enum pattern details.


## Timeouts

Per-operation timeouts are set via `x-timeout` on each OAS3 operation. For resources, users can
override any value in the `timeouts` block; user-supplied values must be valid durations greater
than zero. The fallback is 20 minutes (Terraform's standard default).

The collection-path GET timeout (`/resources/` GET) applies to data source reads; the item-path
GET timeout (`/resources/{id}/` GET) applies to resource Read and to each polling GET during
delete.

See [architecture/extensions/implemented/x-timeout.md](architecture/extensions/implemented/x-timeout.md)
for the full specification.


## OAS3 extensions

| Extension | Scope | Description |
|---|---|---|
| `x-computed` | field | Server sets or updates this field independently of user input |
| `x-unordered` | field | API may return items in any order; combined with `uniqueItems` drives Set vs sorted-List |
| `x-immutable` | field | Stable after creation: prior value kept in plan, change forces replace |
| `x-tf-on-change` | field | `error` on an `x-immutable` field: a change fails the plan instead of replacing; see [x-tf-on-change.md](architecture/extensions/implemented/x-tf-on-change.md) |
| `x-sensitive` | field | Field value is redacted in plan and state |
| `x-timeout` | operation | Default timeout for the corresponding Terraform action (list/create/read/update/delete) |
| `x-tf-exclude` | resource | Hides a resource: no resource, data source or catalog entry |
| `x-tf-name` | resource | Replaces the path-derived resource name |
| `x-tf-field-name` | field | Replaces the snake_case attribute name |
| `x-primary-key` | schema | Names the property identifying the resource, or the composite import ID format of a nested resource; see [primary-key.md](guides/primary-key.md) |

Full extension documentation, naming rationale, and the undecided extension `x-tf-status` are
in [architecture/extensions/index.md](architecture/extensions/index.md). Coming from the Dikhan
provider? [migrating-from-dikhan.md](guides/migrating-from-dikhan.md) maps its `x-terraform-*`
extensions and plugin configuration to this provider.

`uniqueItems: true` on an array (standard OAS keyword, no extension needed) adds a
uniqueness validator to the list; combined with `x-unordered: true` it selects a Set instead.


## Example: create-only resource (no update)

When an item path declares no `put` or `patch`, every field is implicitly immutable: any change
triggers a destroy-then-recreate cycle, equivalent to putting `x-immutable: "true"` on every
field individually.

```yaml
paths:
  /vlans/:
    post:
      requestBody:
        content:
          application/json:
            schema:
              properties:
                name:    { type: string }
                vlan_id: { type: integer }
  /vlans/{id}/:
    get:
      responses:
        "200":
          content:
            application/json:
              schema:
                properties:
                  id:      { type: integer }
                  name:    { type: string }
                  vlan_id: { type: integer }
    delete: {}
```

The provider exposes only a resource; no data source is generated because the collection path
has no `get` operation:

```hcl
# no patch/put: any change forces replacement
resource "openapi_vlan" "core" {
  name    = "core-network"
  vlan_id = 100
}
```


## Example: full CRUD with extensions and data source

A more complete spec using `x-immutable`, `x-sensitive`, `x-computed`, and `x-timeout`:

```yaml
paths:
  /vms/:
    get:
      x-timeout: "30s"  # list: bounds the data source read
    post:
      x-timeout: "30m"  # create: VM provisioning can be slow
      requestBody:
        content:
          application/json:
            schema:
              properties:
                name:    { type: string }
                image:   { type: string, x-immutable: "true" }
                api_key: { type: string, x-sensitive: "true" }

                # "token" in the name triggers auto-sensitive; x-sensitive: false opts out
                num_tokens: { type: integer, x-sensitive: "false" }
  /vms/{id}/:
    get:
      x-timeout: "10s"  # read: also used for each delete polling GET
      responses:
        "200":
          content:
            application/json:
              schema:
                properties:
                  id:         { type: integer }
                  name:       { type: string }
                  image:      { type: string, x-immutable: "true" }
                  api_key:    { type: string, x-sensitive: "true" }
                  num_tokens: { type: integer, x-sensitive: "false" }
                  created_at: { type: string, x-computed: "true" }
    patch:
      x-timeout: "15m"  # update: name and api_key are writable; image forces replace
    delete:
      x-timeout: "10m"  # delete: includes polling until gone
```

The provider exposes:

```hcl
resource "openapi_vm" "web" {
  name       = "web-01"
  image      = "ubuntu-24.04"  # immutable: changing this forces replacement
  api_key    = var.vm_api_key  # sensitive: redacted in plan and state
  num_tokens = 100             # not sensitive despite "token" in the name

  # override x-timeout spec defaults when needed
  timeouts {
    create = "45m"
  }
}

# created_at is set by the server and read-only in Terraform (x-computed)
output "created_at" {
  value = openapi_vm.web.created_at
}

# data source: lists all VMs using the collection GET (x-timeout: 30s)
data "openapi_vms" "all" {}

output "vm_names" {
  value = [for v in data.openapi_vms.all.items : v.name]
}
```
