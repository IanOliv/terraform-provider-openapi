# 13. Discovery controls: in-spec extensions over a generator configuration file

Date: 2026-12-11


## Status

Accepted


## Context

Discovery derives everything from the spec: a collection path and an item path become one
resource, its type name comes from the path segments and its attribute names are the snake_case
form of the OAS property names. Issue #6 (phase 2 of the Dikhan parity plan) asks for three
controls that the path and property names cannot express:

* hiding a path that exists in the API but must not be managed by Terraform;
* choosing a resource type name when the path is not under the spec author's control;
* choosing an attribute name when the property name is awkward or clashes with another one.

Options considered:

* **Generator configuration file**, as the HashiCorp code generator does with its `ignores` list.
  The provider is dynamic and reads only the spec (ADR 0003); a second file per spec would add a
  loader, a format and a place where the two can drift apart.
* **Dikhan spellings** (`x-terraform-exclude-resource`, `x-terraform-resource-name`,
  `x-terraform-field-name`). ADR 0006 reserves `x-tf-` for Terraform mechanics; accepting both
  spellings would make two names mean the same thing forever.
* **`x-tf-` extensions in the spec**, read during discovery.

Facts that constrain the choice:

* Terraform registers one schema per provider address; aliases share it (ADR 0012). A rename
  therefore applies to every alias and every service prefix rule still applies on top of it.
* The catalog already rejects two entries with the same resource or data source type name in both
  modes (ADR 0012). Before this decision, two properties with the same snake_case form silently
  overwrote each other in the schema map.
* The identifier is the property whose automatic attribute name is `id`; `IDField` is used both
  as the Terraform attribute path (import, read, update, delete) and as a JSON key. ADR 0008
  will generalise it with `x-primary-key`.
* Discovery groups paths by their leading non-parameter segments. Nested paths
  (`/a/{x}/b/{y}`) are grouped with their parent and are left to phase 4.


## Decision

Three `x-tf-` extensions control discovery. No `x-terraform-*` spelling is accepted.

| Extension | Where | Value | Effect |
|---|---|---|---|
| `x-tf-exclude` | collection path item, item path item, or any of their operations | YAML boolean | `true` removes the resource: no resource, no data source, no catalog entry |
| `x-tf-name` | collection path item, item path item, or the collection `post` operation | string matching `^[a-z][a-z0-9_]*$` | replaces the path-derived singular name |
| `x-tf-field-name` | a property schema at any depth | string matching `^[a-z][a-z0-9_]*$` | replaces the automatic snake_case attribute name |

### `x-tf-exclude`

* Any occurrence set to `true` on the two path items or their operations excludes the resource.
  `false` is accepted and has no effect.
* Every occurrence on every path is validated, including paths that discovery does not use. A
  value that is not a YAML boolean, including the quoted string `"true"`, is a startup error.
* An excluded resource is not built, so its `x-tf-name` agreement and its field names are not
  checked.

### `x-tf-name`

* The value is the singular name. The plural, used by the data source, is the existing
  inflection of the last underscore-separated word (`content_delivery_network` gives
  `content_delivery_networks`).
* When several of the three places carry a value, they must be equal; otherwise startup fails
  and the message lists every value with its place.
* On any other operation (`get`, item `patch`, item `post`, …) it is a startup error, so a
  misplaced value is never silently ignored.
* Type names follow ADR 0012 unchanged: `P_<name>` in single-spec mode, `P_S_<name>` in
  manifest mode, `P_<name>` with an empty service prefix. Collisions with another resource,
  another data source or the catalog data source are startup errors in both modes; the hints now
  also suggest a distinct `x-tf-name`.
* Paths, the identifier and request routing are unchanged. Resources are sorted by the final
  name.

### `x-tf-field-name`

* It changes only the Terraform attribute name. Request bodies and response parsing keep the
  OAS property name, as does the detection of writable and required properties.
* On an array `items` schema it is a startup error: the element has no attribute name.
* The identifier is still found by its OAS name. At the top level, renaming the identifier
  property and renaming another property to `id` are startup errors, and so is the name
  `timeouts`, which the resource schema reserves for its timeouts block. ADR 0008 may relax the
  identifier rule.

### Attribute name collisions

Two properties of the same object, top level or nested, that end with the same attribute name,
whether automatic or overridden, are a startup error. It names the resource, both OAS property
names, the enclosing object and the attribute, and suggests `x-tf-field-name`.

### Errors

`DiscoverResources` returns `([]*ResourceSpec, error)`. Errors are `*spec.DiscoveryError` values
carrying the resource name or the path. The error-returning provider constructor labels them
like the other startup errors:

```text
invalid OpenAPI spec: resource "compute/widget" (/api/widgets/{id}/): properties "fooBar" and "foo_bar" of the resource schema both map to attribute "foo_bar"; set a distinct x-tf-field-name on one of them
invalid OpenAPI spec: service "compute", path "/api/widgets/": path item: x-tf-exclude must be the boolean true or false, got "yes"
```

In single-spec mode the resource label has no service and the path label no `service` prefix.
`New` keeps printing the error and exiting with status 1; nothing else exits the process.

### Compatibility

A spec without the three extensions produces byte-for-byte the same discovery output as before:
golden files recorded before the change cover every committed fixture.


## Consequences

* Spec authors hide, rename and re-label resources and attributes without a second file, and the
  spec stays the single source of truth for the dynamic provider.
* Adding `x-tf-name` to an existing resource renames its Terraform type. As with a prefix change
  (ADR 0012), existing state moves through a `removed` block and an `import`; there is no
  automatic migration. Adding `x-tf-field-name` renames an attribute, so configurations that use
  the old name must be updated.
* Specs whose properties already collided after snake_case conversion now fail at startup
  instead of silently dropping one attribute. This is the only behaviour change without the new
  extensions.
* Excluded resources are invisible to the catalog data source, so tooling that lists types does
  not see them.
* Users of the Dikhan provider rename their extensions; the phase 7 migration guide lists them.
* The identifier attribute stays `id` until ADR 0008 is implemented.
