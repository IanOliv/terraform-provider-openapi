# `x-primary-key`


## Properties

* **Scope**: schema, the item schema of a resource
* **Value**: string naming a top-level property of the item schema, e.g. `"slug"`, or a format
  string for a nested resource, e.g. `"{project}:{key}"`
* **Decision**: [ADR 0008](../../decisions/0008-primary-key-design.md),
  [ADR 0014](../../decisions/0014-nested-resources-and-composite-identity.md)


## Description

Names the property that identifies a resource. Its value is substituted for the last parameter of
the item path for read, update and delete, and `terraform import` writes the import ID to it.

The item schema is the `200` JSON response schema of the item `GET`. When it is a `$ref`, write
the extension on the referenced schema. Without the extension the provider falls back to a
property named `id`.

Rules, each enforced at startup with a message naming the resource and its item path:

* The value is a YAML string naming a property by its OAS name, not its Terraform attribute name.
* The property has type `string` or `integer`. `number`, `boolean`, `object`, `array` and untyped
  properties are rejected.
* A format string lists every parent path parameter of a nested resource exactly once and
  exactly one other placeholder, which names the identity property. It starts and ends with a
  placeholder, and the text between two placeholders is not empty. On a flat resource only
  `"{property}"` is accepted, meaning the same as `property`.

Behaviour:

* The identity keeps its attribute name, including an `x-tf-field-name`. In resources it is a
  string whatever its API type; data sources keep the API type.
* A read-only identity is computed and kept stable across plans, like `id`.
* A writable identity is set in the configuration: required when the property is required,
  otherwise optional and computed. Changing it replaces the resource. Update requests never carry
  it. An integer identity is sent as a JSON integer. When the create response omits it, the
  planned value is kept.
* When an identity is still missing after a create, the create fails with a message that the
  object was created at the collection path but cannot be tracked.
* A property named `id` that is not the identity is an ordinary attribute. With the extension set,
  `id` may be renamed and another property may take the name `id`.
* A format string is also the `terraform import` ID format: `"{project}:{key}"` imports with
  `12:MY_VAR`. Each separator is matched at its first occurrence; every value must be non-empty
  and free of `/`. A malformed ID fails with the expected format, never echoing the ID. Without a
  format, a nested resource is imported as `<parents>/<identity>`.

See [primary-key.md](../../../guides/primary-key.md) and
[nested-resources.md](../../../guides/nested-resources.md) for walkthroughs.


## Example

```yaml
paths:
  /teams/{slug}/:
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/Team"
components:
  schemas:
    Team:
      type: object
      x-primary-key: slug
      required: [slug, name]
      properties:
        id:
          type: integer
          readOnly: true
        slug:
          type: string
        name:
          type: string
```

```hcl
resource "openapi_team" "core" {
  slug = "core"
  name = "Core"
}
```

```shell
terraform import openapi_team.core core
```

Composite import ID of a nested resource:

```yaml
Variable:                        # item schema of /projects/{project}/variables/{key}/
  type: object
  x-primary-key: "{project}:{key}"
  properties:
    key: {type: string}
    value: {type: string}
```

```shell
terraform import openapi_project_variable.v '12:MY_VAR'
```


## Prior art

**Kept bare** because a primary key is an API-intrinsic concept meaningful to any consumer of
the spec: SDK generators, ORM mappers, documentation tools. It is not Terraform-specific.

Django `primary_key=True` (field-level, single key only) · database `PRIMARY KEY` constraint ·
No prior art found for a schema-level composite key extension in OpenAPI · dikhan
`x-terraform-id` (field-level only, no composite support; not accepted as an alias).
