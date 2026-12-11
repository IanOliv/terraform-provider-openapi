# CP-03 — Reverse engineering and change map

Tracking issue: #5 (Multi-Spec Manifest Engine). Baseline commit: `4157b72`.

This report is grounded in the code as it stands at the baseline commit. It describes the current
single-spec pipeline, the exact seams the multi-spec engine has to cut, and the pre-existing
limitations the ADR (CP-04) must address.


## 1. Current pipeline

| Stage | Where | What happens |
| --- | --- | --- |
| Process start | `main.go:20` | `provider.New(version)` is called once; address is hardcoded to `registry.terraform.io/republique-et-canton-de-geneve/openapi`. |
| Env read | `internal/provider/provider.go:252-269` | `OPENAPI_PREFIX` (default `openapi`), `OPENAPI_SPEC` (required), `OPENAPI_UNTYPED_MODE`. Any problem is `fmt.Fprintln(os.Stderr)` + `os.Exit(1)`. |
| Spec load | `internal/spec/loader.go:15,32` | `LoadModel` → `readSource`: `http.Get` for `http(s)://` (default client, no timeout), otherwise `os.ReadFile` relative to the process working directory. Parsed with libopenapi `BuildV3Model`. |
| Discovery | `internal/spec/discover.go:22` | `DiscoverResources` strips the common path prefix (`paths.go:64`), groups list/item paths by underscore-joined segments, builds one `ResourceSpec` per group with an item path and a readable `GET` 200/201 schema. |
| Naming | `internal/spec/discover.go:64`, `paths.go:47,56` | `SingularName` / `PluralName` via `inflection` on the last word. |
| Field model | `internal/spec/field_spec.go:12` | `buildFieldSpecs` → `FieldSpec` tree (types, computed/required/immutable/sensitive, validators, defaults). |
| Startup validation | `internal/provider/provider.go:279-309` | `x-timeout` durations and `untyped_mode=error` are checked inline in `New`, again with `os.Exit(1)`. |
| Registration | `internal/provider/provider.go:198,221` | `Resources()` → one `DynamicResource` per spec; `DataSources()` → built-in `ManifestDataSource` plus one `DynamicDataSource` per spec with a list path. |
| Type names | `resource.go:39`, `datasource.go:40`, `manifest.go:44` | `<prefix>_<singular>`, `<prefix>_<plural>`, `<prefix>_manifest`. |
| Configure | `internal/provider/provider.go:115-195` | Checks `prefix` / `untyped_mode` against the env-derived values, resolves `url`, `token`, `insecure`, log levels (HCL over env), builds one `*Client` and hands the same pointer to `ResourceData` and `DataSourceData`. |
| Resource wiring | `resource.go:52-70`, `datasource.go:53-71` | Type-asserts `req.ProviderData.(*Client)`. |
| CRUD | `resource.go:73,114,156,215` → `client.go` | Paths come from the `ResourceSpec` (`ListPath`, `ResolvedItemPath`); the client only knows a base URL and a bearer token. |
| Import | `resource.go:248` | `ImportStatePassthroughID` on `IDField`; no provider-specific identity. |
| Logging | `client.go:200-268`, `utils.go:18,63` | `logCall` prints URL, method, redacted request and response bodies (`redactJSON`, key-name based). Headers are never logged. |


## 2. Symbols that change, and why

| Symbol | Change for multi-spec |
| --- | --- |
| `provider.New` (`provider.go:251`) | Split into a pure `load(env) (*catalog, error)` plus a thin wrapper that keeps the `os.Exit(1)` behaviour. Today it cannot be unit-tested or given two specs. Decides legacy (`OPENAPI_SPEC`) vs manifest (`OPENAPI_MANIFEST`) mode. |
| `OpenAPIProvider.specs []*spec.ResourceSpec` (`provider.go:30`) | Becomes a catalog of entries `{service, typeName, dataSourceTypeName, *ResourceSpec}` in deterministic order. |
| `spec.LoadModel` / `readSource` (`loader.go`) | Needs a base directory for relative paths (manifest-relative), an HTTP timeout, and reuse for fetching the manifest itself. |
| `spec.DiscoverResources` (`discover.go:22`) | Must return a deterministic order (see 3.1). Signature can stay; it is called once per service. |
| `OpenAPIProviderModel` + `Schema` (`provider.go:33,55`) | New optional `service` attribute. |
| `OpenAPIProvider.Configure` (`provider.go:115`) | Validates `service` against the catalog, builds the client, and passes `{service, client}` instead of a bare `*Client`. |
| `DynamicResource` / `DynamicDataSource` (`resource.go:19`, `datasource.go:22`) | Carry the full type name and owning service; `Configure` rejects a provider instance bound to another service, before any request. |
| `ManifestDataSource` (`manifest.go`) | Lists entries across services; needs a `service` column. Its name clashes with the new "manifest" term (see 3.4). |
| `provider_acc_test.go` | `TestMain` and the factory assume one server and one env-driven spec; multi-service tests need two or more mock APIs. |

Reusable without change: `internal/spec/field_spec.go`, `sensitive.go`, `paths.go`,
`internal/provider/schema_resource.go`, `schema_datasource.go`, `schema_validators.go`, `state.go`,
`client.go` CRUD methods, and the CRUD bodies in `resource.go`.


## 3. Current limitations relevant to the design

1. **Non-deterministic discovery order.** `DiscoverResources` collects groups in a Go map and
   ranges over it (`discover.go:33,51`), so the order of `specs` changes between runs. It leaks
   into the registration order and into the `resources` list of `<prefix>_manifest`
   (`manifest.go:109`), which is an ordered list attribute. Deterministic registration is an
   acceptance criterion; sort by name.
2. **Silent intra-spec collisions.** Paths that normalise to the same group key (for example
   `/a-b/` and `/a_b/`) overwrite each other in the map (`discover.go:39-47`); two groups that
   singularise to the same name produce duplicate type names that only fail inside the framework.
   There is no explicit collision diagnostic anywhere.
3. **Fail-fast by `os.Exit`.** Every startup error path exits the process from inside `New`. This
   is the reason acceptance tests wrap the factory lazily (`provider_acc_test.go:33-40`). Manifest
   validation and collision errors need an error-returning core to be testable.
4. **Terminology clash.** `<prefix>_manifest` already exists as a data source listing discovered
   types. The ADR must name the new file/variable so the two are not confused, and decide how the
   data source behaves in multi-spec mode.
5. **One global prefix and one global untyped mode**, both env-only and verified in `Configure`
   against the HCL value (`provider.go:127-150`). Per-service prefixes have no equivalent check.
6. **No ownership metadata.** `ResourceSpec` has no service field and resources receive a bare
   `*Client`, so nothing today can stop a resource from being served by the wrong endpoint.
7. **Unredacted response body in errors.** `client.go:211` builds `HTTP %d: %s` from
   `resp.String()`; that error is surfaced in diagnostics by the CRUD methods without passing
   through `redactJSON` (only the log line is redacted). Relevant to "no credential leakage in
   diagnostics".
8. **Spec loading cost and robustness.** Terraform starts one provider process per provider
   configuration, and every process runs `New`. With N services and M aliases this is N×(M+1)
   loads, with no HTTP timeout and no cache. Client isolation between aliases is naturally
   guaranteed by the process model as long as no client is stored in package-level state.
9. **Provider type name is fixed to `openapi`** (`provider.go:50`) while resource names use
   `OPENAPI_PREFIX`. The illustrative names in #5 (`openapi_compute_vm`) fit the pattern
   `<prefix>_<service prefix>_<singular>`.
10. **ADR 0007** already states that multi-endpoint setups are handled with provider aliases and
    different `url` values. The multi-spec ADR extends that decision, it does not reverse it.


## 4. Pre-existing issues found, out of scope for #5

* Schema descriptions mention `OPENAPI_OK_API_CALLS_LOG_LEVEL` / `OPENAPI_KO_API_CALLS_LOG_LEVEL`
  (`provider.go:83,89`) while the code and `docs/index.md` use `OPENAPI_OK_LOG_LEVEL` /
  `OPENAPI_KO_LOG_LEVEL` (`provider.go:174,179`).
* `docs/architecture/decisions/0007-…` is titled `# 8.`; the next free ADR number is 0012.
* The `Tests` workflow runs unit tests for `./internal/provider/` only; `internal/spec` tests run
  in CI only through the acceptance workflow (`make testacc` runs `go test ./...`).
* `GNUmakefile` declares `.PHONE: test` instead of `.PHONY`.


## 5. Open questions for CP-04

1. Manifest mode naming: `<prefix>_<service prefix>_<singular>`; is an empty service prefix allowed
   (needed to migrate a legacy single-spec state into a manifest without renaming resources)?
2. Both `OPENAPI_SPEC` and `OPENAPI_MANIFEST` set: reject, or let one win?
3. `service` omitted in manifest mode: reject always, or default when the manifest has exactly one
   service?
4. Env fallbacks (`OPENAPI_URL`, `OPENAPI_TOKEN`) in manifest mode: a single global token silently
   reused by every alias is a cross-service leak; per-service variables or HCL-only?
5. Mismatch detection point: resource `Configure` (earliest, zero requests) and whether
   `ValidateConfig` can add anything given the provider meta-argument is not visible to providers.
6. Multi-service acceptance tests: Go `httptest` mock APIs (no Python dependency) versus more
   Django instances.
7. Fork identity for CP-07: provider address and Go module path still point at the upstream
   organisation.


## 6. Baseline verification

Run on the untouched baseline commit `4157b72` with Go 1.25.8, golangci-lint v2.5.0,
Terraform v1.14.0 and Python 3.13. No pre-existing failures.

| Command | Result | Notes |
| --- | --- | --- |
| `go build ./...` | pass | |
| `go vet ./...` | pass | |
| `gofmt -s -l .` | pass | no unformatted files |
| `go test ./... -count=1` | pass | 294 passing test and subtest results, 5 acceptance tests skipped without `TF_ACC` |
| `go test ./... -count=1 -cover` | tooling error on the root package only | `internal/provider` 40.7%, `internal/spec` 94.4%; the root package has no tests and fails with `go: no such tool "covdata"` |
| `golangci-lint run --timeout 10m ./...` | pass | 0 issues |
| `go generate ./...` + `git diff --exit-code` | pass | the repository has no `//go:generate` directives |
| `make testacc` | pass | `TestAccWidget_basic`, `_update`, `_disappears`, `_importState`, `_nullSize` |

To rerun the acceptance tests, put a `terraform` binary on `PATH` and run `make testacc`; the
target sets `OPENAPI_SPEC`, `OPENAPI_URL` and `TF_ACC` and manages the Django mock server itself.
`CHECKPOINT_DISABLE=1` avoids Terraform's version check in restricted networks.

Coverage gap to keep in mind for CP-05: `internal/provider` is at 40.7% in unit tests because
`New`, `Configure` and the CRUD methods are only exercised by acceptance tests.
