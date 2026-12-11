# Authentication, request headers and user agent

The provider reads authentication from the standard OpenAPI 3 security model: the schemes of
`components.securitySchemes`, and the root and per-operation `security` requirements. Request
headers come from `in: header` parameters. No extension is involved. The decision record is
[ADR 0015](../architecture/decisions/0015-authentication-security-schemes-headers-user-agent.md).


## Two modes

| Configuration | Behaviour |
|---|---|
| No credential (`credentials` empty, no `OPENAPI_…CREDENTIAL_…` variable) | As before: `token`, when set, is sent as `Authorization: Bearer <token>` on every request. The spec's `security` is ignored. |
| At least one credential | Spec-driven: each request carries what the `security` requirement of its operation selects. `token` stands in for every http bearer scheme without an entry in `credentials`. An operation without a requirement receives no credential at all, `token` included. |

Every request sends `User-Agent: terraform-provider-openapi/<version>`.


## Provider attributes

| Attribute | Type | Description |
|---|---|---|
| `token` | string, sensitive | Bearer token (unchanged) |
| `credentials` | map of string, sensitive | Key: security scheme name. Value: bearer token, API key, or `user:password` for basic |
| `headers` | map of string, sensitive | Key: header name (case-insensitive). Value: header value |

Environment fallbacks, per key, used only when the provider block does not set that key:

| Mode | Credential | Header |
|---|---|---|
| Single-spec (`OPENAPI_SPEC`) | `OPENAPI_CREDENTIAL_<NAME>` | `OPENAPI_HEADER_<NAME>` |
| Manifest (`OPENAPI_MANIFEST`) | `OPENAPI_<SERVICE>_CREDENTIAL_<NAME>` | `OPENAPI_<SERVICE>_HEADER_<NAME>` |

`<NAME>` is the scheme or header name in upper case with every character other than `A-Z` and
`0-9` replaced by `_`: scheme `api-key` reads `OPENAPI_CREDENTIAL_API_KEY`, header `X-Tenant`
reads `OPENAPI_HEADER_X_TENANT`. When two names map to the same variable (`api-key` and
`api_key`), that variable is ignored for both; set them in the provider block instead. In
manifest mode the global `OPENAPI_CREDENTIAL_*` and `OPENAPI_HEADER_*` variables are not read.


## Supported schemes

| Scheme | Credential value | Sent as |
|---|---|---|
| `type: http`, `scheme: bearer` | token | `Authorization: Bearer <token>` |
| `type: http`, `scheme: basic` | `user:password` (split at the first `:`) | `Authorization: Basic …` |
| `type: apiKey`, `in: header` | key | header `<name>: <key>` |
| `type: apiKey`, `in: query` | key | query parameter `?<name>=<key>` |
| `type: apiKey`, `in: cookie` | key | cookie `<name>=<key>` |
| `oauth2`, `openIdConnect`, `mutualTLS`, other `http` schemes | not supported | — |

An unsupported scheme does not stop the provider. Setting a credential for it is an error.
OAuth2 and OpenID Connect tokens, and refreshed tokens, are obtained outside the provider: for an
API whose spec declares only such schemes, leave `credentials` empty and set `token`, which is
then sent as a bearer token on every request.


## Bearer

```yaml
components:
  securitySchemes:
    bearerAuth:
      type: http
      scheme: bearer
security:
  - bearerAuth: []
```

```hcl
provider "openapi" {
  credentials = { bearerAuth = var.api_token }
}
```

`token = var.api_token` with `credentials` empty sends the same header on every request, which is
the behaviour of earlier versions.


## Basic

```yaml
components:
  securitySchemes:
    basicAuth:
      type: http
      scheme: basic
security:
  - basicAuth: []
```

```hcl
provider "openapi" {
  credentials = { basicAuth = "${var.api_user}:${var.api_password}" }
}
```


## API key in a header, query parameter or cookie

```yaml
components:
  securitySchemes:
    keyHeader:
      type: apiKey
      in: header
      name: X-API-Key
    keyQuery:
      type: apiKey
      in: query
      name: api_key
    session:
      type: apiKey
      in: cookie
      name: session
security:
  - keyHeader: []
```

```hcl
provider "openapi" {
  credentials = {
    keyHeader = var.api_key
  }
}
```

A query string key is redacted from every URL the provider places in an error or a log.

## Redirects

With only `token` configured, redirects are followed as in earlier versions. Once a credential or
a header is configured:

* a redirect to another origin (scheme, host or port differ), including https to http, is
  refused with an error; set `url` to the final API location;
* a redirect within the same origin is followed (at most 10) without a `Referer` header.


## Alternatives: AND and OR

Each entry of a `security` list is an alternative (OR). The schemes of one entry are all
required together (AND). The provider applies the first alternative whose schemes are all
supported and all have a credential.

```yaml
security:
  - keyHeader: []   # alternative 1: header key AND cookie
    session: []
  - basicAuth: []   # alternative 2: basic
  - {}              # alternative 3: anonymous
```

* `keyHeader` and `session` configured: both are sent.
* Only `basicAuth` configured: alternative 1 lacks `session`, so basic is sent.
* Nothing satisfiable before `{}`: the request is sent without credentials.
* An alternative in which two schemes write the same header, query parameter or cookie name
  (case-insensitive; bearer and basic both write `Authorization`) is never satisfiable.

Without `{}`, a requirement that nothing satisfies stops the operation before any request:

```text
Error: Unable to create widget
operation create (POST /api/v1/widgets/) requires authentication, but no security requirement
of the OpenAPI spec can be satisfied: alternative 1 [keyHeader AND session]: no credential for
"session"; alternative 2 [basicAuth]: no credential for "basicAuth". Set a credential for the
schemes of one alternative in the provider credentials attribute or in
OPENAPI_CREDENTIAL_<NAME>. No API request was made
```


## Per-operation security

Operation-level `security` replaces the root requirement; `security: []` declares none.

```yaml
security:
  - bearerAuth: []          # every operation, unless it overrides
paths:
  /widgets/:
    get:
      security: []          # list: anonymous
    post: {}                # create: bearer
  /widgets/{id}/:
    get:
      security: []          # read and delete polling: anonymous
    patch: {}               # update: bearer
    delete: {}              # delete: bearer
```

```hcl
provider "openapi" {
  credentials = { bearerAuth = var.api_token }
}
```

Reads go out without `Authorization`; create, update and delete carry the bearer token.


## Request headers

`in: header` parameters of a path item and of its operations declare headers; an operation
parameter replaces a path item parameter of the same (case-insensitive) name. `Accept`,
`Content-Type` and `Authorization` parameters are ignored, as OAS3 prescribes.

```yaml
paths:
  /widgets/:
    post:
      parameters:
        - name: X-Tenant
          in: header
          required: true
          schema: { type: string }
        - name: X-Trace
          in: header
          schema: { type: string }
```

```hcl
provider "openapi" {
  headers = {
    "X-Tenant" = "acme"
    "X-Trace"  = "terraform"
  }
}
```

* A configured header is sent only on the operations that declare it.
* Once any header is configured, a `required: true` header without a value stops the operation
  before the request, naming the header, the operation and its `OPENAPI_…HEADER_…` variable.
  Without any header configured, required headers are not enforced, as in earlier versions.
* Header values are treated as secrets: they are redacted from errors and logs.


## Manifest mode

Each provider alias binds to one service; scheme and header names resolve against that
service's spec only, and only that service's variables are read.

```yaml
# services.yaml
version: "1.0"
services:
  alpha:
    spec: ./alpha.yaml   # securitySchemes: key (apiKey in header X-API-Key); header X-Tenant
  beta:
    spec: ./beta.yaml    # securitySchemes: key (http bearer); header X-Region
```

```hcl
# OPENAPI_ALPHA_URL, OPENAPI_ALPHA_CREDENTIAL_KEY and OPENAPI_ALPHA_HEADER_X_TENANT
# configure alpha.
provider "openapi" {
  alias   = "alpha"
  service = "alpha"
}

provider "openapi" {
  alias       = "beta"
  service     = "beta"
  credentials = { key = var.beta_token }
  headers     = { "X-Region" = "eu" }
}
```

The `key` credential of `alpha` never reaches `beta`, and `OPENAPI_CREDENTIAL_KEY` is ignored.

Service names whose variables could overlap are refused at startup: a service named like
`<other>_credential…` or `<other>_header…` would read `OPENAPI_<OTHER>_CREDENTIAL_…` or
`OPENAPI_<OTHER>_HEADER_…`, the credentials and headers of `<other>`.


## Errors

| Situation | When | Diagnostic |
|---|---|---|
| `credentials` key is not a scheme of the spec (of the bound service) | Provider configure | `Unknown Security Scheme`, listing the known scheme names |
| Credential for an unsupported scheme (attribute or variable) | Provider configure | `Unsupported Security Scheme` |
| Basic credential without `:` | Provider configure | `Invalid Basic Credential`; the value is not shown |
| Empty or null credential or header value | Provider configure | `Empty Credential`, `Empty Header Value`, `Null … Value` |
| `headers` key declared by no operation of the (bound) spec | Provider configure | `Undeclared Header`, listing the declared header names |
| Same header twice with different case | Provider configure | `Duplicate Header` |
| A header with the name of a configured apiKey header scheme | Provider configure | `Header Conflicts With a Credential` |
| Redirect to another origin, with credentials or headers configured | During the request | Redirect refused; no URL shown |
| Service names with overlapping variables (manifest) | Startup | Names both services |
| Credentials or headers unknown at configure time | Provider configure | `Unknown … Value` |
| No alternative of the operation's requirement satisfiable | Before the request | Names the operation and, per alternative, the missing or unsupported schemes |
| Required header without a value, with headers configured | Before the request | Names the header, the operation and the variable |

Diagnostics name schemes, headers and variables, never values.
