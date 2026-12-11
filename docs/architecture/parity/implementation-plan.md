# Dikhan parity: implementation plan (issue #6)

Source of facts: [dikhan-parity-matrix.md](dikhan-parity-matrix.md). This plan turns the matrix
into phases. Each phase ends with a commit, a comment on issue #6 and an acceptance check; the
next phase starts only when the previous one is accepted.


## What is implemented, and what is not

| # | Capability | Decision | Phase |
|---|---|---|---|
| 4 | Exclude a resource from discovery | Implement `x-tf-exclude` | 2 |
| 3 | Override the resource type name | Implement `x-tf-name`, under the collision rules of ADR 0012 | 2 |
| 5 | Override an attribute name | Implement `x-tf-field-name`; automatic snake_case stays the default | 2 |
| 2 | Custom resource identifier | Implement `x-primary-key`, single (phase 3) and composite (moved to phase 4), per ADR 0008 and ADR 0014 | 3, 4 |
| 10 | Nested subresources with parent IDs | Implement, multi-level; fixes the silent path overwrite found in the matrix | 4 |
| 7 | Authentication schemes | Implement OpenAPI 3 `securitySchemes`: HTTP bearer, HTTP basic, API key in header and query; global and per-operation `security` with AND/OR semantics | 5 |
| 6 | Operation-specific request headers | Implement from OpenAPI 3 header parameters | 5 |
| 14 | Provider `User-Agent` | Implement | 5 |
| 9 | Reject-on-update versus replace | Add an explicit reject policy; `x-immutable` keeps meaning replace | 6 |
| 1 | Status-driven asynchronous polling | Not in this issue. Issue #4 owns it (ADR 0009) | none |
| 8 | Token refresh exchange | Rejected (ADR 0015) | 5 |
| 11 | Property overrides from a plugin configuration file | Not implemented (ADR 0017) | 7 |
| 12 | Telemetry | Not implemented (ADR 0017) | 7 |
| 13 | Per-resource host override, multi-region | Stays excluded (ADR 0007); provider aliases and the service manifest cover the use case | 7 |
| 14 | Data source for a single instance | Not implemented; list data source filtered in HCL (ADR 0017) | 7 |


## Rules for every phase

* OpenAPI 3 semantics first; an extension only where the standard has no equivalent.
* Extension names follow ADR 0006: bare `x-` for API-intrinsic semantics, `x-tf-` for
  Terraform-specific mechanics. Dikhan spellings are not accepted as aliases.
* Existing behaviour is the default. A spec without the new extensions produces the same type
  names, attributes and state as before.
* Works in single-spec and manifest mode. Credentials stay bound to their service and never
  appear in diagnostics or logs.
* Independent implementation; no code copied from the Dikhan provider.


## Phases and acceptance

### Phase 1: parity matrix and plan

Outcome: accepted. Matrix and plan committed (`c89166d`).

* Deliver: the source-backed matrix and this plan.
* Accepted when: both are committed and the analysis is posted on the issue.

### Phase 2: discovery controls

Outcome: accepted. `x-tf-exclude`, `x-tf-name`, `x-tf-field-name`
([ADR 0013](../decisions/0013-discovery-controls.md)); golden files record the extension-free
discovery output.

* Deliver: `x-tf-exclude`, `x-tf-name`, `x-tf-field-name`; explicit startup errors when two
  paths or two attributes produce the same name; an ADR; extension reference pages; tests.
* Accepted when: unit tests cover each extension and each error; an acceptance test runs a
  renamed resource with a renamed attribute through create, update, import and destroy; an
  excluded resource is absent from the schema; a spec without the extensions yields the same
  catalog as before; the gate and the full acceptance suite pass; an independent review finds
  no open defect.

### Phase 3: resource identity

Outcome: accepted for the single-field form
([ADR 0008](../decisions/0008-primary-key-design.md)). Plan adjustment: the composite key moved
to phase 4, because its placeholders name parent path parameters that only nested resources
have.

* Deliver: `x-primary-key` for a single field and for a composite key; identity used for read,
  update, delete and import; state stability; ADR 0008 moved to accepted.
* Accepted when: acceptance tests cover a resource keyed by a field not named `id` and a
  composite-key resource, each through create, refresh, update, import and destroy; resources
  without the extension keep using `id`; gate, suite and review as in phase 2.

### Phase 4: nested subresources

Outcome: accepted, including the composite `x-primary-key` format moved from phase 3
([ADR 0014](../decisions/0014-nested-resources-and-composite-identity.md)). Shapes that need no
extension to be wrong are skipped with a warning instead of stopping the provider.

* Deliver: discovery of collection and item paths below one or more parent path parameters;
  parent identifiers as required, replace-on-change attributes; import with a composite
  identifier; an explicit error for unsupported shapes, replacing the silent overwrite.
* Accepted when: acceptance tests cover one-level and two-level nesting through create, refresh,
  update, import and destroy with a parent reference between resources; flat specs yield the
  same catalog as before; gate, suite and review as in phase 2.

### Phase 5: authentication, headers and user agent

Outcome: accepted ([ADR 0015](../decisions/0015-authentication-security-schemes-headers-user-agent.md));
token refresh, OAuth2 and OpenID Connect rejected there.

* Deliver: security schemes read from the spec; provider configuration for scheme credentials,
  bound to the service in manifest mode; per-operation requirements with AND/OR semantics;
  header parameters; `User-Agent`; a recorded decision on token refresh and OAuth2.
* Accepted when: mock APIs assert the exact credentials and headers received per operation for
  bearer, basic, API key in header and in query, and a per-operation override; a missing
  credential fails before any request; no credential of one service reaches another service;
  secrets are absent from diagnostics and logs; the existing `token` configuration behaves as
  before; gate, suite and review as in phase 2.

### Phase 6: update policy

Outcome: accepted. `x-tf-on-change: error`
([ADR 0016](../decisions/0016-reject-on-update-policy.md)), enforced in `ModifyPlan` and again
before the update request.

* Deliver: an explicit reject-on-update policy for immutable fields, without changing the
  meaning of `x-immutable`.
* Accepted when: a change to a field with the reject policy fails at plan time with an
  actionable error and no request; `x-immutable` alone still plans a replacement; gate, suite
  and review as in phase 2.

### Phase 7: closure

Outcome: delivered; acceptance pending the owner's review.
[ADR 0017](../decisions/0017-dikhan-parity-capabilities-not-implemented.md), the final
[matrix](dikhan-parity-matrix.md), the
[migration guide](../../guides/migrating-from-dikhan.md) and the combined manifest-mode test
`TestAccParity_twoServicesCombined`.

* Deliver: decisions for every capability not implemented, with reasons; the final parity
  matrix; a migration guide for Dikhan users with OpenAPI YAML and Terraform HCL examples; a
  manifest-mode acceptance test combining the new features across two services.
* Accepted when: every row of the matrix has a final status with source and test evidence; the
  acceptance criteria of issue #6 are each evidenced or explicitly marked as owned elsewhere.
