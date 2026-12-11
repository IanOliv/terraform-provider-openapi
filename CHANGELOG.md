# Changelog


## Release v0.2.0 (unreleased)

Entries marked **Behaviour change** can change the outcome of a configuration or spec that worked
with v0.1.3. Users of the Dikhan provider: see
[docs/guides/migrating-from-dikhan.md](docs/guides/migrating-from-dikhan.md).

### Features

Multi-spec manifest (issue #5):

* Add multi-spec manifest mode: `OPENAPI_MANIFEST` loads several independent OpenAPI 3
  contracts into one provider, with resource types named `<prefix>_<service prefix>_<name>`;
  see [docs/guides/multi-spec.md](docs/guides/multi-spec.md) and
  [ADR 0012](docs/architecture/decisions/0012-multi-spec-manifest-engine.md)
* Add the provider attribute `service` binding a provider configuration (alias) to one service,
  with per-service `OPENAPI_<SERVICE>_URL`, `_TOKEN` and `_INSECURE` fallbacks; the global
  `OPENAPI_URL`, `OPENAPI_TOKEN` and `OPENAPI_INSECURE` are not read in manifest mode
* Reject a resource or data source used through an alias bound to another service before any
  API request
* Add a computed `service` attribute to the entries of the `<prefix>_manifest` catalog data
  source (empty in single-spec mode)

Dikhan parity (issue #6):

* Add the discovery controls `x-tf-exclude` (hide a resource), `x-tf-name` (replace the
  path-derived resource name) and `x-tf-field-name` (replace an attribute name while the API
  keeps the OAS property name), in both modes; see
  [docs/guides/discovery-controls.md](docs/guides/discovery-controls.md) and
  [ADR 0013](docs/architecture/decisions/0013-discovery-controls.md)
* Add `x-primary-key` on the item schema to name the property that identifies a resource
  (single field, `string` or `integer`); it is used in the item path for read, update and delete
  and by `terraform import`, keeps its `x-tf-field-name`, and is required and replace-on-change
  when the client sets it. A property named `id` that is not the key becomes an ordinary
  attribute. Resources without the extension still use `id`; see
  [docs/guides/primary-key.md](docs/guides/primary-key.md) and
  [ADR 0008](docs/architecture/decisions/0008-primary-key-design.md)
* Add nested resources: a collection path and an item path below parent path parameters, at any
  depth (`/projects/{project}/variables/` + `/{key}/`), become `<prefix>_project_variable` and
  `<prefix>_project_variables`. Parents are required, replace-on-change string attributes named
  after the parameter (`parent_<name>` when the name is taken), never sent to or read from the
  API, and never bound to an item property; nested data sources take them as arguments; import
  uses `<parents>/<identity>` or the format of a braces `x-primary-key` such as
  `"{project}:{key}"`. Nested paths that cannot form a resource without an extension (no
  identity, mismatched collection path, …) are skipped with a warning. See
  [docs/guides/nested-resources.md](docs/guides/nested-resources.md) and
  [ADR 0014](docs/architecture/decisions/0014-nested-resources-and-composite-identity.md).
  **Behaviour change:** nested paths that were ignored before now become resources and data
  sources, which adds types to existing providers; a spec now fails at startup when a new nested
  type collides with an existing name (the message names the nested path and suggests
  `x-tf-name` or `x-tf-exclude`) or when an extension on the nested paths is invalid
* Add authentication from the OpenAPI 3 security model: the provider attribute `credentials`
  (sensitive map keyed by `components.securitySchemes` name) supplies HTTP bearer, HTTP basic
  (`user:password`) and API key credentials (header, query parameter or cookie); each request
  carries the first satisfiable alternative of its operation's `security` requirement (AND within
  an alternative, OR across alternatives, operation-level overrides, `security: []` and `{}`
  honoured), and an unsatisfiable requirement fails before the request. Without any credential,
  `token` keeps being sent as a bearer token on every request and the spec's security is ignored.
  Fallbacks `OPENAPI_CREDENTIAL_<NAME>`, or `OPENAPI_<SERVICE>_CREDENTIAL_<NAME>` in manifest
  mode. See [docs/guides/authentication.md](docs/guides/authentication.md) and
  [ADR 0015](docs/architecture/decisions/0015-authentication-security-schemes-headers-user-agent.md)
* Add the provider attribute `headers` (sensitive map) for `in: header` parameters, sent only on
  the operations that declare them; once any header is configured, a missing required header
  fails before the request. Fallbacks `OPENAPI_HEADER_<NAME>`, or
  `OPENAPI_<SERVICE>_HEADER_<NAME>` in manifest mode
* Send `User-Agent: terraform-provider-openapi/<version>` on every request. **Behaviour
  change:** existing configurations now send this header; it is their only visible change from
  the authentication work (ADR 0015)
* Add `x-tf-on-change` on `x-immutable` properties: `replace` (default) keeps planning a
  replacement, `error` makes a change a plan error naming the attribute, with no request; the
  replacement must then be requested with `terraform apply -replace`. Any difference on an
  existing resource counts, null on either side included; list elements are compared by
  position and sets as a whole. Checked again before the update request when the value is
  unknown at plan time; works at nested depth. See
  [x-tf-on-change.md](docs/architecture/extensions/implemented/x-tf-on-change.md) and
  [ADR 0016](docs/architecture/decisions/0016-reject-on-update-policy.md)
* Reject `x-terraform-refresh-token-url`, OAuth2 and OpenID Connect flows: tokens are obtained
  outside the provider and passed through `token` or `credentials` (ADR 0015). Record the other
  Dikhan capabilities that are not implemented, with reasons, in
  [ADR 0017](docs/architecture/decisions/0017-dikhan-parity-capabilities-not-implemented.md)
* Add the Dikhan migration guide
  [docs/guides/migrating-from-dikhan.md](docs/guides/migrating-from-dikhan.md) and the final
  [parity matrix](docs/architecture/parity/dikhan-parity-matrix.md)

### Fix and enhancements

* Pick the list from a wrapped list response deterministically: when the response object holds
  several arrays, the one under the first key in sorted order is used instead of a random one
Discovery and naming:

* Register resources and data sources in a deterministic order (by service, then singular name);
  the `<prefix>_manifest` entries follow the same order instead of a random one
* Fail at startup with an explicit message naming both owners when two resources or data
  sources produce the same type name, instead of an error from the plugin framework
* Fail at startup when two properties of one object map to the same attribute name, for example
  `fooBar` and `foo_bar`, instead of silently keeping only one of them. **Behaviour change** for
  specs that had such pairs
* Fail at startup on an invalid or misplaced discovery-control value instead of ignoring it;
  collision messages also suggest a distinct `x-tf-name`. **Behaviour change** for specs that
  carried such values
* Fail at startup with an explicit message when `x-primary-key` is not a string, names no
  property, or names a property that is not a `string` or `integer`. **Behaviour change** for
  specs that carried such a value, which was ignored before
* Stop replacing an item path with a deeper path declared after it: `/widgets/{id}/history/`
  no longer becomes the item path of `widgets`. Deeper paths now form nested resources or are
  skipped (ADR 0014). **Behaviour change**
* Fail at startup when two distinct paths compete for the collection or item path of one flat
  resource, such as `/a-b/{id}/` and `/a_b/{id}/`, instead of keeping the last one.
  **Behaviour change**
* Never strip a path parameter as part of the common path prefix: a spec whose paths all started
  with e.g. `/projects/{project}/` sent `{project}` literally; those paths now form nested
  resources. **Behaviour change**

Requests and identity:

* Nested resources escape every path parameter value and refuse an empty value or one containing
  `/` before the request; flat resources keep placing their identity in the path exactly as
  before
* Keep the planned value of a user-set `x-primary-key` when the create response omits it, and
  fail the create with an explicit message when an identity is still missing, instead of storing
  a resource that can never be read
* Return an error diagnostic instead of panicking when a CRUD or import operation runs without
  a configured API client

Secrets and isolation:

* Redact API error bodies before they reach diagnostics: sensitive JSON keys (matched
  case-insensitively, `_` and `-` ignored) and the configured token are replaced and the body is
  truncated to 4096 bytes. **Behaviour change:** error messages no longer show the raw response
  body; JSON bodies are re-encoded compactly
* Redact the same keys case-insensitively in API call logs, including nested header-like values
  such as `Authorization` and `Set-Cookie`
* Remove every configured credential and header value (and the basic password and its base64
  form, and the query-, path- and JSON-escaped forms of every value) from API error bodies,
  transport errors and API call logs, and redact query string API keys from every URL in an
  error or a log
* With credentials or headers configured, refuse redirects to another origin (scheme, host or
  port, https to http included) and drop `Referer` on same-origin redirects; with only `token`,
  redirects are unchanged
* Treat an alternative whose schemes write the same header, query parameter or cookie as
  unsatisfiable, and reject a configured header that collides with a configured apiKey header
* Refuse a second, different provider configuration in one provider process (debug or reattach
  sessions) instead of silently routing every resource to the last configured endpoint; a
  configuration differing only in `credentials` or `headers` counts as different
* Reject at startup a manifest whose service names make environment variables overlap
  (`foo` and `foo_credential…` or `foo_header…`)

Documentation and tests:

* Fix the log-level environment variable names in the provider schema descriptions
  (`OPENAPI_OK_LOG_LEVEL`, `OPENAPI_KO_LOG_LEVEL`)
* Add acceptance tests against in-process `httptest` mock APIs for manifest mode and single-spec
  mode, including `TestAccParity_twoServicesCombined`, which runs the issue #6 features together
  across two services in one state
* Fix the `x-tf-status` link of ADR 0009 and record in ADR 0006 that the ordering extension is
  `x-unordered`


## Release v0.1.3 (2026-05-13)

Diff: https://github.com/republique-et-canton-de-geneve/terraform-provider-openapi/compare/v0.1.2...v0.1.3

### Features

* Add acceptance test suite for the `widget` resource; see [Acceptance tests](README.md#acceptance-tests)
  for setup and local-run instructions
* Add GitHub Actions CI workflow running acceptance tests against Terraform 1.13, 1.14, and 1.15
  with all action steps pinned to commit SHAs

### Fix and enhancements

* Treat HTTP 404 as success on `DELETE`: a resource already absent is considered destroyed,
  preventing spurious errors on `terraform destroy` or the `disappears` test
* Fix `SA5011` staticcheck false positives in test files: add `return` after `t.Fatal` nil guards


## Release v0.1.2 (2026-05-12)

Diff: https://github.com/republique-et-canton-de-geneve/terraform-provider-openapi/compare/v0.1.1...v0.1.2

### Features

* Implement `x-unordered` extension for array fields: API may return items in any order without
  causing Terraform drift; combined with the standard OAS `uniqueItems` keyword it selects the
  appropriate Terraform type and validation strategy:
    * `x-unordered: true` alone → sorted `List` (elements sorted on read and at plan time)
    * `uniqueItems: true` alone → `List` with a `UniqueItems` validator that rejects duplicate elements
    * `x-unordered: true` + `uniqueItems: true` → Terraform `Set` (unordered and unique by construction)

### Fix and enhancements

* Refactor field-spec helpers into focused functions:
    * `isComputedField`
    * `isImmutableField`
    * `isWritableField`
    * `isUnorderedField`
    * `boolExtension`
* Move `toSnakeCase` to a dedicated `strings.go` file
* Add comprehensive unit tests for all new and refactored field-spec behaviour


## Release v0.1.1 (2026-05-11)

### Features

* Implement `x-timeout` extension: per-operation timeout defaults on OAS3 operations exposed
  as a `timeouts` block on each resource; values are applied as context deadlines on all HTTP calls
* Add `list` timeout read from the collection-path GET and applied to data source reads
* Validate `x-timeout` spec values at provider startup; non-positive or unparseable values
  cause an immediate error
* Validate user-supplied `timeouts` block values at plan time; values must be valid Go durations
  greater than zero (`positiveDuration` validator)


## Release v0.1.0 (2026-05-08)

Initial release.
