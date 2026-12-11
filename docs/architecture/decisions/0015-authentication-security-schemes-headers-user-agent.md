# 15. Authentication from OpenAPI security schemes, request headers and user agent

Date: 2026-12-11


## Status

Accepted


## Context

Until now the provider had one credential, `token`, sent as `Authorization: Bearer` on every
request whatever the spec declared. Issue #6 (phase 5 of the Dikhan parity plan) asks for the
authentication an OpenAPI 3 contract can describe, for operation-specific request headers and
for a `User-Agent`.

OpenAPI 3 already has the vocabulary: `components.securitySchemes` declares named schemes, root
`security` and per-operation `security` list requirements (OR across the alternatives of the
list, AND within one alternative), and `in: header` parameters declare request headers. No
extension is needed (ADR 0006: an extension only where the standard has no equivalent).

Constraints carried over: credentials stay bound to their service in manifest mode (ADR 0012),
they never appear in diagnostics or logs, every check fails closed before any HTTP request, and
legacy configurations behave exactly as before.


## Decision

### Spec model

* Supported schemes: `http` with `scheme: bearer`, `http` with `scheme: basic` (both
  case-insensitive), `apiKey` with `in: header`, `query` or `cookie` and a `name`.
* `oauth2`, `openIdConnect`, `mutualTLS`, other `http` schemes and malformed `apiKey` schemes are
  recorded as unsupported. An unsupported scheme is never an error by itself.
* Each operation of a resource (list, create, read, update, delete) carries its effective
  requirement. Operation-level `security` replaces the root one; `security: []` declares none;
  an empty requirement object `{}` means anonymous access is acceptable. Delete polling uses the
  read operation's requirement.
* `in: header` parameters of the path item and the operation are collected; the operation wins by
  case-insensitive name. `Accept`, `Content-Type` and `Authorization` are skipped, as OAS3
  prescribes. The name and `required` are kept.
* A resource whose operations declare neither security nor headers has no authentication model,
  so the recorded discovery output of existing specs is unchanged.

### Provider configuration

Two optional, sensitive map attributes:

* `credentials`: key is a security scheme name; value is the bearer token, the API key, or
  `user:password` for basic (split at the first `:`).
* `headers`: key is a header name, case-insensitive.

Per key and with lower priority than the provider block, values come from
`OPENAPI_CREDENTIAL_<NAME>` and `OPENAPI_HEADER_<NAME>` in single-spec mode, and only from
`OPENAPI_<SERVICE>_CREDENTIAL_<NAME>` and `OPENAPI_<SERVICE>_HEADER_<NAME>` in manifest mode.
`<NAME>` is the name in upper case with every character other than `A-Z` and `0-9` replaced by
`_`. The environment cannot be enumerated through the injected lookup function, so one variable
is looked up per scheme and per declared header of the bound service. When two names map to the
same variable, that variable is ignored for both.

In manifest mode a service whose upper-cased name equals or starts with `<OTHER>_CREDENTIAL` or
`<OTHER>_HEADER` of another service is a startup error naming both services: service
`foo_credential` would read `OPENAPI_FOO_CREDENTIAL_TOKEN` as its token, which is also the
credential of scheme `token` of service `foo`. The fixed variables `_URL`, `_TOKEN` and
`_INSECURE` cannot overlap by themselves, because a longer service name always adds a segment
before them; the free-form `_CREDENTIAL_<NAME>` and `_HEADER_<NAME>` families are the only
overlap.

### Compatibility switch

With no credential configured (attribute empty and no variable set), the behaviour is exactly the
previous one: `token`, when set, is sent as a bearer token on every request and the spec's
security is ignored. Spec-driven authentication is active only when at least one credential is
configured. In that mode `token` is the credential of every http bearer scheme without an
explicit entry.

### Request selection

For every request the effective requirement of its operation is evaluated:

* no requirement: no credential is sent, `token` included;
* otherwise the first alternative whose schemes are all supported and all have a credential is
  applied in full (header, query parameter, cookie, basic or bearer);
* an alternative in which two schemes write the same header, query parameter or cookie name
  (compared case-insensitively; bearer and basic both write `Authorization`) cannot be
  satisfied, so the result never depends on map order;
* `{}` sends the request anonymously, only when no earlier alternative is satisfiable;
* nothing satisfiable: an error before the request, naming the operation (`create (POST /path)`)
  and, for each alternative, the missing, unsupported or undeclared scheme names. Values are
  never named.

A configured header is sent only on operations that declare it. Once at least one header is
configured, a `required: true` header without a value is an error before the request, naming the
header, the operation and the variable. Without any header configured, required headers are not
enforced, which keeps the previous behaviour for specs declaring headers that a gateway adds.

### Validation at configure time

Before any request: a `credentials` key that is not a scheme of the bound service's spec (the
error lists the known names), a key naming an unsupported scheme, an empty value, a basic value
without `:` (not echoed), a `headers` key that no operation of the bound service declares (the
error lists the declared names), and unknown or null values are errors. A variable naming an
unsupported scheme or holding a malformed basic value is an error naming the variable. A
configured header with the name of the header of an apiKey scheme that has a credential is an
error too. In manifest mode scheme and header names resolve against the bound service only.

### Redirects

With nothing configured but `token`, redirects behave exactly as before (the Go HTTP client
default). Once a credential or a header is configured, a redirect to another origin (scheme, host
or port differ), which includes an https to http downgrade, is refused with an error that names
no URL; the Go client would otherwise forward API key headers and configured headers, as it only
strips `Authorization` and `Cookie`. Same-origin redirects are followed, at most 10, with the
`Referer` header removed so that a query string API key is not repeated.

### User agent

Every request sends `User-Agent: terraform-provider-openapi/<version>`. It is not configurable.

### Secrets

The token, every credential and header value, the basic password, the base64 form of the basic
pair, and the query-escaped, path-escaped and JSON-escaped forms of every value form a scrub list applied to API error bodies,
transport error strings and API call logs. The value of every query parameter carrying an API key
is redacted in any URL placed in an error or a log, including the URL quoted by a transport
error. The provider attributes are sensitive. The shared-process guard compares a digest of the
credentials and headers, so two configurations differing only there are told apart.

### Token refresh and OAuth2: not implemented

Refresh-token exchange (Dikhan's `x-terraform-refresh-token-url`) and OAuth2 or OpenID Connect
flows are rejected. They need a token endpoint, client secrets kept by the provider, expiry and
renewal handling during long applies, and per-flow configuration that the spec alone does not
carry. Tokens are obtained outside the provider (CI secret store, `terraform` variable, an
external data source or a wrapper script) and passed through `token` or `credentials`. For an API
whose spec declares only an `oauth2` scheme, leave `credentials` empty and set `token`: the
compatibility switch sends it as a bearer token on every request.

### Code structure

* `internal/spec/security.go`: scheme classification, effective requirements and header
  parameters; `ResourceSpec.Auth`.
* `internal/provider/auth.go`: request selection, scrub list, environment names.
* `internal/provider/auth_config.go`: provider attribute and environment resolution and
  validation.
* `internal/provider/client.go`: each client method selects the authentication of its operation
  from the resource's operations recorded in the request context, before the first request.


## Consequences

* Specs using standard security schemes work without extensions, and one provider configuration
  can call operations with different requirements, including anonymous reads.
* Existing configurations are unchanged: without credentials the token is sent as before, and
  without headers configured no header is added or required. The only visible change for them is
  the `User-Agent` header.
* Configuring one credential switches the whole provider configuration to spec-driven mode, in
  which operations without a requirement receive no credential at all. Specs that omit `security`
  while the API needs a token must declare it, or keep using `token` alone.
* Required headers are enforced only once some header is configured; this is a deliberate
  trade-off for compatibility.
* OAuth2, OpenID Connect and mutual TLS are not applied; mutual TLS would need client certificate
  configuration and is left to a separate decision.
* The scrub list replaces every occurrence of every configured value, so a short header value may
  over-redact unrelated text in errors and logs.
