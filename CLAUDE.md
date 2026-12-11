# terraform-provider-openapi (IanOliv fork)

Dynamic Terraform provider: reads an OpenAPI 3 contract at startup and exposes its REST
resources and data sources through the Terraform Plugin Framework. No code generation.
Fork of `republique-et-canton-de-geneve/terraform-provider-openapi` (module path unchanged).

## Layout

| Path | Role |
|---|---|
| `main.go` | `providerserver.Serve`, registry address |
| `internal/spec` | Spec loading (`loader.go`), resource discovery (`discover.go`, `paths.go`), field model (`field_spec.go`, `types.go`), `x-sensitive` |
| `internal/provider` | Provider config (`provider.go`), HTTP client (`client.go`), resource/data source CRUD (`resource.go`, `datasource.go`), schema building (`schema_*.go`), state mapping (`state.go`) |
| `internal/provider/manifest.go` | Existing `manifest` **data source** — not the multi-spec manifest |
| `testacc/server` | Django + DRF mock API (widgets) serving its own OAS3 schema |
| `docs/architecture/decisions` | ADRs (`NNNN-slug.md` + `index.md`) |
| `docs/guides`, `docs/index.md` | User documentation |

## Commands

```bash
go build ./...                  # build
make fmt                        # gofmt -s -w
make lint                       # golangci-lint v2 (.golangci.yml)
make test                       # unit tests (go test ./...)
make testacc                    # acceptance: starts mock server, needs terraform + python3
make testacc TESTARGS='-run TestAccWidget_basic'
```

Skills: `/verify`, `/testacc`, `/adr`, `/checkpoint`, `/release-check`. Agents: `code-tracer`,
`go-implementer`, `acc-test-runner`, `provider-reviewer`.

## Conventions

- Go version from `go.mod`. Code must pass `gofmt -s` and golangci-lint with zero issues.
- `godot` is enabled: every comment sentence ends with a period.
- `errcheck`, `forcetypeassert`, `usetesting` are enabled: check errors, use `v, ok :=`
  assertions, use `t.Context()` / `t.TempDir()` / `t.Setenv()` in tests.
- MPL-2.0 via the root `LICENSE` only; no per-file headers. Do not add or remove notices.
- Architecture decisions go in a new ADR; update `index.md` in the same commit.
- `CHANGELOG.md` uses `## Release vX.Y.Z (date)` with `### Features` and
  `### Fix and enhancements`.
- Never edit `go.sum` by hand; run `go mod tidy`. Small, reviewable commits.

## Current work: issues #5 (multi-spec manifest) and #6 (Dikhan parity)

Issue #5: one provider identity and one binary; several independent OpenAPI contracts loaded
from a manifest (`OPENAPI_MANIFEST`) before schema discovery; a union catalog of resources and
data sources with service ownership; provider aliases bound to a `service`, each with its
own URL, credentials and client. The issues and their comments are the source of truth.

Issue #6: phases 1-6 accepted, phase 7 (closure) delivered, awaiting review; see
`docs/architecture/parity/` (plan, final matrix), ADRs 0013-0017 and
`docs/guides/migrating-from-dikhan.md`. CP-07 publication needs owner approval.

Issue #5 checkpoints:
- [x] CP-01 Fork baseline
- [x] CP-02 Architecture approach selected (approach C)
- [x] CP-03 Reverse-engineer the existing Go implementation
- [x] CP-04 ADR and detailed technical design
- [x] CP-05 Multi-spec implementation
- [x] CP-06 Acceptance tests and compatibility validation
- [ ] CP-07 First fork release

Invariants for every change:

- Terraform aliases share one schema; never assume per-alias schemas.
- Fail closed, before any HTTP request, on unknown service, resource/service mismatch,
  name collision or invalid manifest. Diagnostics must be actionable.
- Credentials and endpoints never cross services and never appear in diagnostics or logs.
- Registration order is deterministic (sorted), independent of map iteration.
- Legacy `OPENAPI_SPEC` mode keeps its behaviour, resource names and state compatibility.
- Out of scope: issues #1 (Actions), #2 (API versioning), #3 (response validation),
  #4 (async state machine).

## Hard guardrails

- Never push to the upstream `republique-et-canton-de-geneve` repository; no force pushes.
- No public release, tag publication, merge to the default branch or visibility change
  without explicit owner approval.
- Issues #5 and #6: the owner authorised (2026-12-11) committing, ticking the checkbox and
  posting a comment at every completed checkpoint or phase. Other GitHub posts: ask; otherwise
  save the draft locally and report it.
- No secrets, tokens or real endpoints in the repository; tests use local mock APIs only.
- Never report a test, build or release as passing unless it actually ran and passed.
