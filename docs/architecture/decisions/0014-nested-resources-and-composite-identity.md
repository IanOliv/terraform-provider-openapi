# 14. Nested resources and composite identity

Date: 2026-12-11


## Status

Accepted


## Context

Many REST APIs address a resource below its parent: `/projects/{project}/variables/{key}/`.
Discovery grouped paths by their leading non-parameter segments and kept every deeper path out of
resource groups (ADR 0013), so such resources could not be managed. Issue #6, phase 4, asks for
them at any depth, with parent identifiers as required, replace-on-change attributes and import
through a composite identifier. ADR 0008 deferred the braces form of `x-primary-key`, whose
placeholders name path parameters that only nested resources have.

Constraints:

* Flat specs must keep their names, attributes and state; golden files record the discovery
  output of every committed fixture.
* Unsupported shapes must be explicit startup errors or clean skips, never silent corruption.
* Credentials and endpoints never appear in diagnostics. Path values are user data, but the
  provider names the parameter rather than echoing a value.
* Identity by query parameter (`?filter[environment_scope]=*`, as GitLab does) has no OpenAPI
  path template to substitute into and is out of scope.


## Decision

### Path shapes

After the common prefix is stripped, a path is split into literal runs separated by single
parameters, each parameter segment being exactly `{name}`.

| Shape | Example | Outcome |
|---|---|---|
| flat collection / item | `/vlans/`, `/vlans/{id}/` | unchanged (ADR 0013) |
| nested collection | `/projects/{project}/variables/` | collection path of a nested resource |
| nested item | `/projects/{project}/variables/{key}/` | item path of a nested resource |
| nested collection without item | `/projects/{project}/archive/` | skipped: action, as before |
| nested item without collection | `/projects/{project}/badges/{id}/` | skipped, unless a flat collection with the same literal segments exists (error below) |
| consecutive parameters | `/a/{x}/{y}/` | skipped |
| segment mixing text and a parameter, after the first parameter | `/a/{x}/v{n}/` | skipped |
| parameter first | `/{tenant}/widgets/` | skipped, as before |

Skipped paths were ignored before this decision and still are; turning them into errors would
stop specs that load today. Their `x-tf-exclude` and `x-tf-name` values are still validated.

The common path prefix never contains a parameter any more. Before, a spec whose every path
started with `/projects/{project}/` lost `{project}` to the prefix and sent it literally in
requests; such a spec now yields nested resources.

### Grouping and names

* A nested collection path and a nested item path belong together when they have the same full
  sequence of non-parameter segments (with `-` read as `_`). Two candidates for one role are a
  startup error, as for flat resources.
* The default singular name is every literal run singularised and joined by `_`:
  `/projects/{p}/variables/` gives `project_variable`, data source `project_variables`;
  `/projects/{p}/environments/{e}/secrets/` gives `project_environment_secret`.
* `x-tf-name` and `x-tf-exclude` work as on flat resources, in the same places (collection path
  item, item path item, collection `post`); a misplaced `x-tf-name` on a nested resource is an
  error. Type names follow ADR 0012; a nested name equal to a flat one is a startup collision
  error with the usual hints.

### Parent attributes

Every path parameter of the item path except the last is a parent parameter.

* If the item schema has a property with the parameter's OAS name, that property is the parent
  attribute: required and replace-on-change, still read from responses, sent in request bodies
  only when it is writable. It must be a `string` or `integer`.
* Otherwise a synthetic required string attribute named after the parameter (snake_case, other
  characters replaced by `_`) is added with replace-on-change. It is never sent in a request
  body and never read from a response: its value comes from the plan, the state or the import ID.
* Startup errors: a synthetic name that is not a valid Terraform name, is reserved (`timeouts`,
  `items`, Terraform meta-arguments) or is already used by another attribute; a parent property
  whose attribute is `timeouts` or `items`; a parent parameter named like the identity property;
  the same parameter twice in the item path.

### Identity

The leaf parameter is supplied by the identity property, resolved as in ADR 0008: `x-primary-key`,
else `id`. A nested resource with neither is a startup error naming the parameter and the two
remedies (`x-primary-key` or `x-tf-exclude`); the flat behaviour of ADR 0008 is unchanged. The
identity of a nested resource must be a `string` or `integer`, implicit `id` included.

### Collection and item path agreement

* The collection path must be the item path without its last segment. A collection path declaring
  other parameters, or the same ones elsewhere, is a startup error that names the expected path.
* A nested item path without a nested collection, while a flat collection path has the same
  literal segments (`/projects/variables/` with `/projects/{project}/variables/{key}/`), is a
  startup error: the collection lacks the parent parameters.

### Request paths

Every request path, flat or nested, is built by substituting parameter values into the template.
Each value is URL-path-escaped. A missing or empty value, or one containing `/`, is an error
before any request, naming the parameter, not the value. Nested data sources take each parent as
a required string argument and resolve the collection path the same way; synthetic parents are
not item attributes.

### Import ID

* Default for a nested resource: parent values, then the identity value, joined by `/` in path
  order: `terraform import openapi_project_environment_secret.s 1/2/3`.
* `x-primary-key` may be a braces format string, such as `"{project}:{key}"`. Its placeholders are
  every parent parameter exactly once plus exactly one other name, which selects the identity
  property. It starts and ends with a placeholder and the literal between two placeholders is not
  empty. It replaces the default import ID format.
* For a flat resource a format with one placeholder, `"{slug}"`, is the single-field form. A flat
  format with more placeholders is an error: there is no parent to fill them.
* Parsing is strict: each separator is matched at its first occurrence, so only the last value
  may contain a separator; every value must be non-empty and free of `/`; an integer parent
  property must parse as an integer. A malformed ID is an error before any request, quoting the
  ID and the expected format.

### Unsupported

Identity in query parameters, parents identified by something other than a path parameter, and
paths whose parameters are not whole segments.


## Consequences

* Nested collections become resources and data sources. **Existing providers gain resource and
  data source types** for nested paths that were ignored before; nothing is created until a
  configuration uses them. A spec where one of those new types collides with an existing name, or
  whose nested paths violate the rules above, now fails at startup and needs `x-tf-exclude`,
  `x-tf-name` or a fix to the spec.
* Flat specs keep their discovery output byte for byte (golden files) and their state.
* For every resource, identity values are now escaped in request paths and a value containing `/`
  is rejected before the request; before, such a value was sent raw and could address another
  path.
* Synthetic parent attributes are only as correct as the configuration: the API cannot correct
  them, and an import ID that names the wrong parent fails on the first read.
* The guide is [nested-resources.md](../../guides/nested-resources.md); the format string is
  documented in [`x-primary-key`](../extensions/implemented/x-primary-key.md).
