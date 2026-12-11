# 12. Multi-spec manifest engine

Date: 2026-12-11


## Status

Accepted


## Context

The provider loads exactly one OpenAPI contract from `OPENAPI_SPEC` before Terraform configures
it, and registers one resource type per discovered resource. Consumers who manage several
independent REST APIs need them in one Terraform configuration and one state.

Terraform associates a single schema with a provider source address. Provider aliases share that
schema, so aliases cannot each register different resource types. Three approaches were evaluated
in issue #5: merging contracts externally (A), distributing several provider identities built from
one engine (B), and loading several contracts natively through a manifest (C). The repository
owner selected C. Strict schema isolation between aliases is not a requirement.

The reverse-engineering report in `docs/architecture/multi-spec/cp-03-change-map.md` lists the
constraints of the current code: discovery order depends on map iteration, startup errors call
`os.Exit` inside `New`, resources receive a bare client with no ownership information, and API
error bodies reach diagnostics without redaction.

ADR 0007 already designates provider aliases as the mechanism for multiple endpoints. This
decision extends it; it does not reverse it.


## Decision

### Modes

The provider runs in one of two modes, chosen from the environment before schema discovery.

| `OPENAPI_SPEC` | `OPENAPI_MANIFEST` | Mode |
|---|---|---|
| set | unset | Legacy single-spec. Behaviour, type names and state are unchanged. |
| unset | set | Manifest. |
| set | set | Startup error. Neither variable wins silently. |
| unset | unset | Startup error naming both variables. |

### Manifest file

The file referenced by `OPENAPI_MANIFEST` is called the *service manifest*. The existing
`<prefix>_manifest` data source keeps its name and is referred to as the *catalog data source*.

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

* The manifest is YAML or JSON, read from a local path or an HTTP(S) URL.
* `version` is required and must be the string `"1.0"`. Any other value is an error.
* `services` is required and must contain at least one entry.
* A service name matches `^[a-z][a-z0-9_]*$`.
* `spec` is required: a local path or an HTTP(S) URL to an OpenAPI 3 document in YAML or JSON.
* `prefix` is optional and defaults to the service name. It matches `^[a-z][a-z0-9_]*$` or is the
  empty string. The empty prefix exists so a legacy single-spec state can move into a manifest
  without renaming resources.
* Unknown keys at any level are errors.
* A relative `spec` path resolves against the directory of the manifest file, never the working
  directory. When the manifest itself is a URL, a relative `spec` resolves against that URL.
* HTTP(S) downloads of the manifest and of specs use a 30 second timeout. Legacy mode keeps its
  current loader behaviour.
* Error messages that mention a URL omit its user-info component.

### Type names

`P` is `OPENAPI_PREFIX` (default `openapi`), `S` is the service prefix.

| Object | Legacy mode | Manifest mode | Manifest mode, empty `S` |
|---|---|---|---|
| Resource | `P_<singular>` | `P_S_<singular>` | `P_<singular>` |
| Data source | `P_<plural>` | `P_S_<plural>` | `P_<plural>` |
| Catalog data source | `P_manifest` | `P_manifest` | `P_manifest` |

The illustrative names in issue #5 (`openapi_compute_vm`) follow this rule.

### Catalog, ordering and collisions

Discovery produces a catalog: an ordered list of entries, each holding the owning service, the
resource type name, the data source type name and the discovered `ResourceSpec`.

* Services are processed in ascending name order. Within a service, resources are ordered by
  singular name. `DiscoverResources` returns a sorted slice in both modes.
* Two entries with the same resource type name, two with the same data source type name, or a
  data source named like the catalog data source are startup errors. The message names both
  owners, as `service/resource`, and suggests setting a distinct `prefix`.
* The catalog data source lists every entry and gains a computed `service` attribute, which is
  the empty string in legacy mode.

### Provider configuration and service binding

The provider schema gains one optional attribute, `service`.

* Legacy mode: `service` must not be set. Setting it is a configuration error.
* Manifest mode: `service` names the service this provider configuration is bound to. It must
  exist in the manifest. It may be omitted only when the manifest declares exactly one service.
* Several provider configurations may bind to the same service, for example one per environment.

Each provider configuration builds its own HTTP client. Terraform runs one provider process per
provider configuration; no client, URL or token is stored in package-level state.

### Credentials and endpoints

Legacy mode keeps the `OPENAPI_URL`, `OPENAPI_TOKEN` and `OPENAPI_INSECURE` fallbacks.

Manifest mode does not read those three variables: a single global token reused by every alias
would send one service's credential to another service's endpoint. The fallbacks are per service,
with the service name in upper case:

* `OPENAPI_<SERVICE>_URL`
* `OPENAPI_<SERVICE>_TOKEN`
* `OPENAPI_<SERVICE>_INSECURE`

Values in the provider block win over the environment, as today. Log levels, `OPENAPI_PREFIX` and
`OPENAPI_UNTYPED_MODE` stay global because they are not service-specific secrets.

### Routing and fail-closed validation

The provider hands each resource and data source a binding, consisting of the bound service and
the client, instead of a bare client.

* `Configure` on a resource or data source compares the owning service of its catalog entry with
  the bound service. On mismatch it returns an error diagnostic naming the resource type, its
  owning service and the bound service, and stores no client. Terraform Plugin Framework returns
  that diagnostic before invoking any CRUD method, so no HTTP request is made.
* Every CRUD and read method returns an error when no client was stored, as defence in depth.
* A provider cannot see the `provider` meta-argument during `ValidateConfig`, so the mismatch is
  detected at configure time, which precedes every API call.

### Diagnostics

* API error bodies are redacted with the same key-based redaction used for logs and truncated to
  4096 bytes before they are placed in an error.
* Diagnostics never contain a token. Mismatch and unknown-service diagnostics name services, not
  URLs.

### Code structure

* `internal/spec/manifest.go`: manifest types, loading, validation and path resolution.
* `internal/provider/catalog.go`: catalog entry, catalog construction for both modes, naming and
  collision detection.
* `internal/provider/provider.go`: an error-returning constructor that takes an environment
  lookup function; `New` wraps it and keeps the current behaviour of printing the error and
  exiting with status 1.
* Schema building, state mapping, the field model and the client CRUD methods are reused as is.

### Tests

Multi-service acceptance tests use in-process Go `httptest` mock APIs with spec fixtures under
`testdata`. They need no Python server. Each mock API records the requests and authorization
headers it receives so tests can assert zero requests on a mismatch and no foreign credential.


## Consequences

* One binary and one provider source address serve several APIs in one state, with references
  between resources of different services.
* Every alias sees the union schema. A resource assigned to an alias of another service fails at
  configure time, not at validate time.
* Every provider process loads every spec in the manifest. With N services and M provider
  configurations this is N×(M+1) loads and no cache. Local spec files are recommended when
  startup time matters.
* Adding a service is additive. Renaming a service, or changing its prefix, renames its resource
  types. Terraform cannot move state between resource types of this provider: `moved` blocks fail
  because the provider implements no move-state support, and `terraform state mv` rejects
  differing types. The supported paths are the empty prefix, which keeps the type names, or a
  `removed` block followed by `import` in a second apply; `docs/guides/multi-spec.md` describes
  both and acceptance tests cover them.
* A provider process accepts one configuration. A second, different configuration in the same
  process, as happens in a debug or reattach session, is refused with an error instead of
  silently replacing the first binding.
* Downloads are capped at 1 MiB for the manifest and 32 MiB per spec. URLs in messages and logs
  omit user-info, query string and fragment.
* API error text additionally has every literal occurrence of the configured token removed, and
  sensitive keys are matched case-insensitively.
* Legacy users are unaffected unless their spec produced duplicate type names, which now fail
  with an explicit message instead of a framework error.
* In manifest mode the global `OPENAPI_URL` and `OPENAPI_TOKEN` variables are ignored, which is a
  deliberate difference from legacy mode.
* The provider source address and Go module path still reference the upstream organisation.
  Changing them would change the provider address stored in existing states and is left to a
  separate decision.
