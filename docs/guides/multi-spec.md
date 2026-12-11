# Multiple APIs with a service manifest

One provider binary can expose several independent OpenAPI 3 contracts in one Terraform
configuration and one state. A *service manifest* lists the contracts. Each provider alias is bound
to one service and has its own URL, token and HTTP client. The design is recorded in
[ADR 0012](../architecture/decisions/0012-multi-spec-manifest-engine.md).


## Modes

The provider picks its mode from the environment before Terraform reads any configuration.

| `OPENAPI_SPEC` | `OPENAPI_MANIFEST` | Mode |
|---|---|---|
| set | unset | Single-spec mode (unchanged behaviour, type names and state) |
| unset | set | Manifest mode |
| set | set | Startup error: unset one of them |
| unset | unset | Startup error naming both variables |

Startup errors are printed as `error: ...` and the provider exits with status 1 before any API
request.


## Manifest reference

```yaml
version: "1.0"
services:
  compute:
    spec: ./schemas/compute.yaml
  network:
    spec: ./schemas/network.yaml
    prefix: net
  database:
    spec: https://database.example.com/openapi.json
```

| Key | Required | Rules |
|---|---|---|
| `version` | yes | The string `"1.0"`. Quote it: an unquoted `1.0` is a number and is rejected. |
| `services` | yes | Map of at least one service. |
| `services.<name>` | — | Service name, matching `^[a-z][a-z0-9_]*$`. |
| `services.<name>.spec` | yes | Local path or `http(s)://` URL of an OpenAPI 3 document (YAML or JSON). |
| `services.<name>.prefix` | no | Defaults to the service name. Matches `^[a-z][a-z0-9_]*$` or is `""`. |

* The manifest may be YAML or JSON and is read from a local path or an HTTP(S) URL.
* Unknown keys at any level, duplicate keys and multi-document files are errors.
* A relative `spec` resolves against the directory of the manifest file, never the working
  directory. When the manifest is a URL, a relative `spec` resolves against that URL.
* URL schemes are matched case-insensitively. Only `http` and `https` are accepted.
* Downloads time out after 30 seconds. The manifest download is capped at 1 MiB and each spec
  download at 32 MiB.
* Error messages never include a URL's user-info, query string or fragment.


## Environment variables in manifest mode

| Variable | Description |
|---|---|
| `OPENAPI_MANIFEST` | Path or URL of the service manifest |
| `OPENAPI_<SERVICE>_URL` | Fallback for `url` of a provider bound to `<service>` |
| `OPENAPI_<SERVICE>_TOKEN` | Fallback for `token` |
| `OPENAPI_<SERVICE>_INSECURE` | Fallback for `insecure` (`true` to skip TLS verification) |
| `OPENAPI_<SERVICE>_CREDENTIAL_<NAME>` | Fallback for the `credentials` key `<NAME>`, a security scheme of the service's spec |
| `OPENAPI_<SERVICE>_HEADER_<NAME>` | Fallback for the `headers` key `<NAME>`, a header parameter of the service's spec |
| `OPENAPI_PREFIX`, `OPENAPI_UNTYPED_MODE`, `OPENAPI_OK_LOG_LEVEL`, `OPENAPI_KO_LOG_LEVEL` | Global, as in single-spec mode |

`<SERVICE>` is the service name in upper case: service `my_api` reads `OPENAPI_MY_API_URL`.
Values in the provider block win over the environment.

The global `OPENAPI_URL`, `OPENAPI_TOKEN`, `OPENAPI_INSECURE`, `OPENAPI_CREDENTIAL_<NAME>` and
`OPENAPI_HEADER_<NAME>` are **not read** in manifest mode. A single global credential would
otherwise reach every service's endpoint.

A service whose upper-cased name equals or starts with `<OTHER>_CREDENTIAL` or `<OTHER>_HEADER`
of another service is refused at startup (for example `foo` and `foo_credential`), because
`OPENAPI_FOO_CREDENTIAL_TOKEN` would be both the token of `foo_credential` and the credential of
scheme `token` of `foo`.

`<NAME>` is the scheme or header name in upper case with every character other than `A-Z` and
`0-9` replaced by `_`. Scheme and header names are resolved against the bound service's spec
only: a `credentials` or `headers` key of another service is an error. See
[authentication.md](authentication.md).


## Type names

`P` is `OPENAPI_PREFIX` (default `openapi`) and `S` is the service prefix.

| Object | Single-spec mode | Manifest mode | Manifest mode, `prefix: ""` |
|---|---|---|---|
| Resource | `P_<singular>` | `P_S_<singular>` | `P_<singular>` |
| Data source | `P_<plural>` | `P_S_<plural>` | `P_<plural>` |
| Catalog data source | `P_manifest` | `P_manifest` | `P_manifest` |

Types are registered in a fixed order: services by name, then resources by singular name.

Two resources with the same type name, two data sources with the same name, or a data source named
`P_manifest` stop the provider at startup. The message names both owners as `service/resource`
and suggests setting a distinct `prefix` or a distinct
[`x-tf-name`](discovery-controls.md). For example, service `a` with resource `b_c` and service
`a_b` with resource `c` both produce `openapi_a_b_c`.


## Example: two services, cross-service reference

```yaml
# services.yaml
version: "1.0"
services:
  compute:
    spec: ./compute.yaml
  network:
    spec: ./network.yaml
    prefix: net
```

```shell
export OPENAPI_MANIFEST=$PWD/services.yaml
export OPENAPI_COMPUTE_URL=https://compute.example.com
export OPENAPI_COMPUTE_TOKEN=...
export OPENAPI_NETWORK_URL=https://network.example.com
export OPENAPI_NETWORK_TOKEN=...
```

```hcl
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
  vm_id    = openapi_compute_vm.web.id # reference across services
}
```

`service` may be omitted only when the manifest declares exactly one service.


## Example: one service, two environments

Several provider configurations may bind to the same service:

```hcl
provider "openapi" {
  alias   = "dev"
  service = "compute"
  url     = "https://compute.dev.example.com"
  token   = var.dev_token
}

provider "openapi" {
  alias   = "prod"
  service = "compute"
  url     = "https://compute.example.com"
  token   = var.prod_token
}

resource "openapi_compute_vm" "canary" {
  provider = openapi.dev
  name     = "canary"
}
```


## Catalog data source

`data "openapi_manifest"` lists every entry of every service in registration order. Each entry has
a `service` attribute, empty in single-spec mode. See
[discoverability.md](discoverability.md).


## Errors

| Situation | When | Diagnostic |
|---|---|---|
| Both or neither of `OPENAPI_SPEC` / `OPENAPI_MANIFEST` set | Startup | `error: ...` naming the variables |
| Invalid manifest, unreadable spec, name collision | Startup | `error: ...` naming the rule, service or both owners |
| Two service names whose environment variables overlap (`foo`, `foo_credential…`, `foo_header…`) | Startup | `error: ...` naming both services |
| `service` not declared in the manifest | Provider configure | `Unknown Service`, listing the known services |
| `service` omitted with several services | Provider configure | `Missing Service`, listing the known services |
| `service` set in single-spec mode | Provider configure | `Service Not Supported Without a Manifest` |
| Resource or data source used through an alias of another service | Resource configure, before any request | `Resource Bound to Another Service` / `Data Source Bound to Another Service`, naming the type, both services and the `provider = openapi.<alias>` fix |
| No URL | Provider configure | `Missing OpenAPI API URL`, naming `OPENAPI_<SERVICE>_URL` |
| `credentials` or `headers` key unknown to the bound service's spec | Provider configure | `Unknown Security Scheme` / `Undeclared Header`, listing the names of that service |
| Several provider configurations in one provider process | Provider configure | `Provider Process Already Configured` |

API error bodies in diagnostics are redacted (sensitive JSON keys and the configured token) and
truncated to 4096 bytes. Service-binding diagnostics name services, never URLs or tokens.


## Migrating from single-spec mode

### Keep the type names: empty prefix

Declare the existing spec as the only service with `prefix: ""`. The type names, and therefore the
state, stay the same:

```yaml
version: "1.0"
services:
  main:
    spec: ./openapi.yaml
    prefix: ""
```

Then replace `OPENAPI_SPEC` with `OPENAPI_MANIFEST`, and `OPENAPI_URL` / `OPENAPI_TOKEN` /
`OPENAPI_INSECURE` with `OPENAPI_MAIN_URL` / `OPENAPI_MAIN_TOKEN` / `OPENAPI_MAIN_INSECURE`.
`terraform plan` then shows no changes. Other services can be added later with their own
prefixes.

### Adopt a prefix: remove, then import

A prefix renames the resource types, for example `openapi_vm` becomes `openapi_compute_vm`.
Terraform cannot carry the state across that rename for this provider:

* a `moved` block between two resource types fails with `Unable to Move Resource State`, because
  the provider does not implement move-state support;
* `terraform state mv` refuses with `resource types don't match`;
* a manifest-mode provider has no schema for the old type names, so the old addresses must be gone
  from the state before switching modes.

Migrate in two applies, without touching the API objects:

1. Still in single-spec mode, replace each resource block with a `removed` block and apply
   (or run `terraform state rm`):

   ```hcl
   removed {
     from = openapi_vm.web

     lifecycle {
       destroy = false
     }
   }
   ```

2. Switch to `OPENAPI_MANIFEST`, write the resource under its new name with an `import` block, and
   apply:

   ```hcl
   import {
     to = openapi_compute_vm.web
     id = "42" # the API id of the object
   }

   resource "openapi_compute_vm" "web" {
     provider = openapi.compute
     name     = "web"
   }
   ```

Renaming a service or changing its prefix later needs the same procedure.


## Limitations

* Every alias sees the union schema of all services. A resource attached to an alias of another
  service is rejected when Terraform configures the resource, during plan, not during
  `terraform validate`.
* Every provider process loads every spec of the manifest: with N services and M provider
  configurations that is N × (M + 1) loads, without a cache. Prefer local spec files when startup
  time matters.
* Terraform normally starts one provider process per provider configuration, which keeps the
  clients of different aliases apart. A debug or reattach session (`go run . -debug` with
  `TF_REATTACH_PROVIDERS`) serves every alias from one process: the provider then refuses any
  second, different configuration with `Provider Process Already Configured`. Use a single
  provider configuration in that setup.
* The provider source address and Go module path still reference the upstream organisation.
