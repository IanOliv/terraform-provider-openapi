# OAS3 Extensions

This provider recognises a set of OpenAPI vendor extensions (`x-`) that give spec authors
fine-grained control over how fields and resources and workflows are exposed in Terraform.


## Naming

See [ADR 0006](../decisions/0006-extension-naming-bare-vs-x-tf.md) for the full decision record.
In summary, extensions fall into two categories:

* **Bare names** (`x-immutable`, `x-sensitive`, `x-computed`, `x-unordered`, `x-primary-key`,
  `x-timeout`): semantics that are API-intrinsic and tool-agnostic. These names have community
  convergence (ReDoc, open OAS issues, or no prior conflicting usage) and are meaningful to any
  consumer of the spec, not just Terraform.

* **`x-tf-` prefix** (`x-tf-exclude`, `x-tf-name`, `x-tf-field-name`, `x-tf-on-change`,
  `x-tf-status`): semantics that are specific to how this
  provider maps the API to Terraform's resource model. Another tool reading the same spec would
  have no use for these extensions. Dikhan's `x-terraform-*` spellings are not accepted as
  aliases.


## Summary

| Behavior | Extension | Scope | Status | dikhan equivalent | Prior art / equivalents |
|---|---|---|---|---|---|
| Primary key (single field, or composite import format of a nested resource) | [`x-primary-key`](implemented/x-primary-key.md) | schema | implemented | `x-terraform-id` | Django `primary_key=True` · database PRIMARY KEY |
| Field holding async operation status | [`x-tf-status`](undecided/x-tf-status.md) | schema | undecided (issue #4) | `x-terraform-field-status`, `x-terraform-resource-poll-enabled`, `-poll-completed-statuses`, `-poll-pending-statuses` | Azure `x-ms-long-running-operation` |
| Exclude resource from the provider | [`x-tf-exclude`](implemented/x-tf-exclude.md) | resource | implemented | `x-terraform-exclude-resource` | HashiCorp codegen `ignores` config |
| Override resource type name in Terraform | [`x-tf-name`](implemented/x-tf-name.md) | resource | implemented | `x-terraform-resource-name` | Speakeasy `x-speakeasy-name-override` |
| ~~Per-resource base URL override~~ | [`x-terraform-resource-host`](rejected/x-terraform-resource-host.md) | resource | rejected | `x-terraform-resource-host` | — |
| Recommended default timeout per resource action | [`x-timeout`](implemented/x-timeout.md) | operation | implemented | `x-terraform-resource-timeout` | — |
| Optional field whose default is set by the server | [`x-computed`](implemented/x-computed.md) | field | implemented | `x-terraform-computed` | — |
| Field cannot be changed after creation | [`x-immutable`](implemented/x-immutable.md) | field | implemented | `x-terraform-immutable`, `x-terraform-force-new` | 640+ usages · ReDoc · OAS [#2720] · Azure `x-ms-mutability: ["create"]` |
| Reject a change of an immutable field instead of replacing the resource | [`x-tf-on-change`](implemented/x-tf-on-change.md) | field | implemented | `x-terraform-immutable` (vs `x-terraform-force-new`) | — |
| Array field where ordering is insignificant | [`x-unordered`](implemented/x-unordered.md) | field | implemented | `x-terraform-ignore-order`, `x-ignore-order` | — |
| Array field whose elements must be distinct (standard OAS keyword, not an extension) | `uniqueItems: true`, see [`x-unordered`](implemented/x-unordered.md) | field | implemented | — | OAS3 / JSON Schema |
| Field value is redacted in plan and state | [`x-sensitive`](implemented/x-sensitive.md) | field | implemented | `x-terraform-sensitive` | No prior art found; name heuristics widely used instead |
| Override the Terraform attribute name of a property | [`x-tf-field-name`](implemented/x-tf-field-name.md) | field | implemented | `x-terraform-field-name` | — |
| ~~Refresh token exchange flow~~ | [`x-terraform-refresh-token-url`](rejected/x-terraform-refresh-token-url.md) | security | rejected | `x-terraform-refresh-token-url` | Tokens obtained outside the provider; see [ADR 0015](../decisions/0015-authentication-security-schemes-headers-user-agent.md) |
| ~~Bearer token formatting~~ | [`x-terraform-authentication-scheme-bearer`](rejected/x-terraform-authentication-scheme-bearer.md) | security | rejected | `x-terraform-authentication-scheme-bearer` | OAS3 `http/bearer` scheme is the standard |
| ~~Multi-region base URL parameterisation~~ | [`x-terraform-provider-multiregion-fqdn`](rejected/x-terraform-provider-multiregion-fqdn.md) | provider | rejected | `x-terraform-provider-multiregion-fqdn` + companions | Terraform provider aliases |

Sorted by scope (schema, resource, operation, field, security, provider), then alphabetically.

Statuses: **implemented** pages are under [`implemented/`](implemented/), **undecided** under
[`undecided/`](undecided/) (today only `x-tf-status`, owned by issue #4 and ADR 0009), **rejected** under
[`rejected/`](rejected/). No extension is planned or deprecated today.

Dikhan extensions without a row above have no extension here, by decision:

| Dikhan extension | Here |
|---|---|
| `x-terraform-header` | standard `in: header` parameters and the provider attribute `headers` ([ADR 0015](../decisions/0015-authentication-security-schemes-headers-user-agent.md)) |
| `x-terraform-complex-object-legacy-config` | not applicable: objects are nested attributes |

Dikhan spellings are never accepted as aliases; the mapping for users is in
[migrating-from-dikhan.md](../../guides/migrating-from-dikhan.md) and the decisions on what is
not implemented in [ADR 0017](../decisions/0017-dikhan-parity-capabilities-not-implemented.md).

Authentication and request headers need no extension: the provider reads the standard OpenAPI 3
`components.securitySchemes`, `security` and `in: header` parameters; see
[ADR 0015](../decisions/0015-authentication-security-schemes-headers-user-agent.md) and
[authentication.md](../../guides/authentication.md).

[#2720]: https://github.com/OAI/OpenAPI-Specification/issues/2720
