# 14. Nested resources and composite identity

Date: 2026-12-11


## Status

Accepted. Revised on 2026-12-11 after review, before release: parents are always synthetic
attributes (the first version bound them to an item property of the same name, which could
address the wrong parent), nested shape problems without an explicit extension skip the resource
instead of stopping the provider, flat resources keep their legacy request paths, and import
diagnostics no longer echo the ID.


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
* Credentials and endpoints never appear in diagnostics. Path values and import IDs are user data
  that may be sensitive: the provider names the parameter or the expected format, never a value.
* Specs that loaded before nested resources existed must keep loading: a nested path problem that
  no extension asked for cannot stop the provider.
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
| nested item without collection | `/projects/{project}/badges/{id}/` | skipped |
| consecutive parameters | `/a/{x}/{y}/` | skipped |
| segment mixing text and a parameter, after the first parameter | `/a/{x}/v{n}/` | skipped |
| parameter first | `/{tenant}/widgets/` | skipped, as before |

Skipped paths were ignored before this decision and still are. Their `x-tf-exclude` and
`x-tf-name` values are still validated. The complete list of skips and errors is under
[Skip or error](#skip-or-error).

The common path prefix never contains a parameter any more. Before, a spec whose every path
started with `/projects/{project}/` lost `{project}` to the prefix and sent it literally in
requests; such a spec now yields nested resources.

### Grouping and names

* A nested collection path and a nested item path belong together when they have the same full
  sequence of non-parameter segments (with `-` read as `_`). Two nested candidates for one role
  skip the resource; two flat candidates stay a startup error (ADR 0013).
* The default singular name is every literal run singularised and joined by `_`:
  `/projects/{p}/variables/` gives `project_variable`, data source `project_variables`;
  `/projects/{p}/environments/{e}/secrets/` gives `project_environment_secret`.
* `x-tf-name` and `x-tf-exclude` work as on flat resources, in the same places (collection path
  item, item path item, collection `post`); a misplaced `x-tf-name` on a nested resource is an
  error. Type names follow ADR 0012; a nested name equal to a flat one is a startup collision
  error with the usual hints.

### Parent attributes

Every path parameter of the item path except the last is a parent parameter. Each one is a
synthetic attribute: a required string that replaces the resource when it changes, never sent in
a request body, never read from a response, kept from the plan or state, and set by import.

A parent never binds to a property of the item schema, even one with the parameter's name. In
`/orgs/{name}/teams/{slug}/` the team property `name` is the team's name; binding it would send
requests to `/orgs/<team name>/teams/`. Such a property stays an ordinary attribute.

* The attribute is named after the parameter: snake_case, every character outside `[a-z0-9_]`
  replaced by `_` (`{projectId}` gives `project_id`).
* When that name is taken by another attribute of the resource (a property name after
  `x-tf-field-name`, the identity) or is reserved (`timeouts`, the data source's `items`, a
  Terraform meta-argument) or invalid, the attribute is `parent_<name>`: `{name}` above gives
  `parent_name`, and `/projects/{id}/members/{id2}/` with a member property `id` gives
  `parent_id`.
* When `parent_<name>` fails too, the resource is skipped.

### Identity

The leaf parameter is supplied by the identity property, resolved as in ADR 0008: `x-primary-key`,
else `id`. A nested resource with neither is skipped; the flat behaviour of ADR 0008 is
unchanged. The identity must be a `string` or `integer`: an explicit `x-primary-key` on another
type stops the provider, an implicit `id` of another type skips the resource.

### Collection and item path agreement

The collection path must be the item path without its last segment. A collection path declaring
other parameters, or the same ones elsewhere, skips the resource, and so does a nested item path
whose only collection candidate is a flat path with the same literal segments
(`/projects/variables/` with `/projects/{project}/variables/{key}/`).

### Request paths

* **Flat resources** keep the substitution they always had: the identity value replaces the
  item path parameter as is, with no escaping and no check, so existing identities such as
  `grp%2Fproj`, `x/y` or `a;b,c` produce the same URL as before. Their collection path is used as
  written.
* **Nested resources** build every path, collection and item, by substituting every parameter,
  the leaf included. Each value is URL-path-escaped; a missing or empty value, or one containing
  `/`, is an error before any request, naming the parameter, not the value.

Nested data sources take each parent as a required string argument, named like the resource
attribute, and resolve the collection path the same way; parents are not item attributes.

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
  may contain a separator; every value must be non-empty and free of `/`. A malformed ID is an
  error before any request that states the expected format and the failing placeholder, and never
  echoes the ID or its values.

### Skip or error

A problem caused by an extension the spec author wrote stops the provider at startup with a
`*spec.DiscoveryError`. A problem that comes only from the shape of the paths and schemas skips
the nested resource and logs a `[WARN]` line with the reason, so a spec that loaded before keeps
loading.

| Case | Outcome |
|---|---|
| Nested item without a nested collection, with or without a flat collection of the same segments | skip |
| Two nested paths for the same collection or item role | skip |
| Collection path with other parent parameters, or the same ones elsewhere | skip |
| The same parameter twice in the item path | skip |
| No `x-primary-key` and no `id` property | skip |
| Implicit `id` that is not a `string` or `integer` | skip |
| Two properties with the same automatic attribute name | skip |
| Parent attribute name and its `parent_` fallback both unusable | skip |
| Consecutive parameters, mixed segments, parameter-first paths, actions | skip (not resources) |
| `x-primary-key` not a string, empty, naming no property, or of a type other than `string`/`integer` | error |
| `x-primary-key` naming a parent parameter, or a malformed braces format | error |
| `x-tf-name` invalid, misplaced or conflicting; `x-tf-exclude` not a boolean | error |
| `x-tf-field-name` invalid, reserved, or causing an attribute collision | error |
| Type name collision with another resource or data source (ADR 0012) | error, naming the nested path and suggesting `x-tf-name` or `x-tf-exclude` |

### Unsupported

Identity in query parameters, parents identified by something other than a path parameter, and
paths whose parameters are not whole segments.


## Consequences

* Nested collections become resources and data sources. **Existing providers gain resource and
  data source types** for nested paths that were ignored before; nothing is created until a
  configuration uses them. Only a type name collision with an existing resource, or an invalid
  extension on the new paths, stops a spec that loaded before; the collision message names the
  nested path and suggests `x-tf-name` or `x-tf-exclude`.
* Flat specs keep their discovery output byte for byte (golden files), their state and their
  request URLs.
* Parent attributes are only as correct as the configuration: the API cannot correct them, and
  an import ID that names the wrong parent fails on the first read.
* A property named like a parent parameter is not the parent; configurations set the parent
  through its own attribute (`parent_name`), which is explicit but can surprise users who expect
  the property to be reused.
* The guide is [nested-resources.md](../../guides/nested-resources.md); the format string is
  documented in [`x-primary-key`](../extensions/implemented/x-primary-key.md).
