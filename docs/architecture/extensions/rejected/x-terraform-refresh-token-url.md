# `x-terraform-refresh-token-url`


## Description

Implements a refresh-token exchange flow inside the provider: before each operation the provider
POSTs to a token endpoint and uses the returned session token. This solves short-lived tokens
expiring mid-run without requiring the operator to rotate `OPENAPI_TOKEN` manually.


## Decision

**Rejected.** See [ADR 0015](../../decisions/0015-authentication-security-schemes-headers-user-agent.md).

A token exchange, like the OAuth2 and OpenID Connect flows, needs a token endpoint, client
secrets kept by the provider, and expiry and renewal handling during long applies. The spec does
not carry that configuration. Tokens are obtained outside the provider and passed through the
`token` attribute or the `credentials` attribute of the matching OpenAPI 3 security scheme; see
[authentication.md](../../../guides/authentication.md).


## Prior art

dikhan only.
