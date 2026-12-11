# 8. Primary key design: single field vs composite key

Date: 2026-04-29


## Status

Accepted on 2026-12-11 for the single-field form (issue #6, phase 3). Previously TBD.


## Context

Every Terraform resource needs a stable identifier used for Read, Update, Delete, and
`terraform import`. The current implementation falls back to a field named `id`, which covers
all current use cases where APIs assign a surrogate `id` field.

Some REST APIs have no single surrogate key and require multiple fields to uniquely identify a
resource. The canonical example is the GitLab project variable: its identity is the combination
of `project`, `key`, and `environment_scope`, expressed as `project:key:environment_scope` in
the Terraform import ID. There is no single `id` field.

Django REST Framework APIs almost always use a single `pk` field, so composite keys are not
needed for current consumers. However, the design should anticipate them.


## Decision

### History

The first version of this record (2026-04-29) drafted `x-primary-key` at schema level, accepting
a single field name or a composite format string, and took no decision on implementation timing.
The context above is that original text.

### Decision (2026-12-11)

`x-primary-key` is implemented for a single field. The composite format string is decided with
nested resources in phase 4, because its placeholders name path parameters that only nested
resources have.

* **Where**: on the item schema, the `200` (or `201`) JSON response schema of the item `GET`.
  When that schema is a `$ref`, the extension is read on the referenced schema. It is not read on
  nested object schemas, request bodies or collection responses.
* **Value**: a YAML string naming a top-level OAS property of the item schema, by its OAS name
  (not its Terraform attribute name).
* **Resolution order**: `x-primary-key`, else the property whose automatic attribute name is
  `id`, else no identity.
* **Startup errors** (a `*spec.DiscoveryError` naming the resource and item path): the value is
  not a string (an integer, a mapping, a sequence), is empty, contains `{` or `}` (until ADR
  0014, see the note below), names no
  property, or names a property whose type is not `string` or `integer` (`number`, `boolean`,
  `object`, `array` and untyped properties are rejected). Excluded resources are not checked.
* **Attribute**: the identity keeps its normal attribute name, including `x-tf-field-name`. In
  resources it is a string whatever its API type, converted as `id` is; data sources keep the API
  type. It carries the plan modifier `id` has (`UseNonNullStateForUnknown`).
  * A read-only identity, or one absent from the create body, is computed, as `id` is.
  * A writable identity declared by `x-primary-key` is set by the user: required when the
    property is required, otherwise optional and computed. It also requires replacement, because
    update requests never carry the identity and the item URL depends on it. An integer identity
    set by the user is sent as a JSON integer and must parse as one.
  * A writable `id` without the extension stays computed, as before.
* **Use**: the identity value is substituted for the last parameter of the item path for read,
  update and delete, and `terraform import <address> <value>` writes it to the identity
  attribute. It is stripped from update bodies, and from create bodies when it is not writable.
* **Create response** (amended 2026-12-11 after review): when the response to a create omits a
  user-set identity (a writable property declared by `x-primary-key`), the planned value is
  used. When a resource has an identity property and it is still missing after create, the
  create fails with an error saying the object was created at the collection path but its
  identity is unknown, so it must be found and removed or imported by hand. Flat resources
  without any identity property keep their behaviour.
* **`id` when it is not the identity**: an ordinary attribute with its API type. With
  `x-primary-key` set, the ADR 0013 rules that reserve the attribute name `id` do not apply: the
  `id` property may be renamed and another property may be renamed to `id`. Without the
  extension those rules are unchanged.
* **No identity**: a flat resource with neither the extension nor an `id` property keeps the
  behaviour it had: it is registered, create succeeds, and read, update, delete and import fail
  with a missing-ID error naming the resource. It is not turned into a startup error, so specs
  that load today keep loading.

### Note (2026-12-11, later the same day)

The braces format string is implemented by
[ADR 0014](0014-nested-resources-and-composite-identity.md): its placeholders are the parent path
parameters of a nested resource plus one placeholder naming the identity property, and it defines
the import ID format. `"{slug}"` on a flat resource is the single-field form. The
single-field rules above are unchanged.

**Kept bare** because a primary key is an API-intrinsic concept meaningful to any spec consumer,
not only to this provider.


## Consequences

* Resources keyed by a slug, a name or a server-assigned serial are manageable, including
  import, without renaming anything in the API.
* Specs without the extension produce the same discovery output, schema and state as before;
  golden files cover every committed fixture.
* Adding `x-primary-key` to an existing resource changes its identity attribute. Existing state
  stores the old identity, so the resource must be re-imported (`removed` block, then `import`).
* A spec that declared `x-primary-key` before this decision with an invalid value, which was
  ignored, now fails at startup with an explicit message.
* The extension page moved from `planned/` to
  [`implemented/x-primary-key.md`](../extensions/implemented/x-primary-key.md); the guide is
  [primary-key.md](../../guides/primary-key.md).
