# `x-primary-key`


## Properties

* **Scope**: schema, the item schema of a resource
* **Value**: string naming a top-level property of the item schema, e.g. `"slug"`
* **Decision**: [ADR 0008](../../decisions/0008-primary-key-design.md)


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
* Format strings with `{placeholders}` are not supported yet; they are rejected.

Behaviour:

* The identity keeps its attribute name, including an `x-tf-field-name`. In resources it is a
  string whatever its API type; data sources keep the API type.
* A read-only identity is computed and kept stable across plans, like `id`.
* A writable identity is set in the configuration: required when the property is required,
  otherwise optional and computed. Changing it replaces the resource. Update requests never carry
  it. An integer identity is sent as a JSON integer.
* A property named `id` that is not the identity is an ordinary attribute. With the extension set,
  `id` may be renamed and another property may take the name `id`.

See [primary-key.md](../../../guides/primary-key.md) for a walkthrough.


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


## Prior art

**Kept bare** because a primary key is an API-intrinsic concept meaningful to any consumer of
the spec: SDK generators, ORM mappers, documentation tools. It is not Terraform-specific.

Django `primary_key=True` (field-level, single key only) · database `PRIMARY KEY` constraint ·
No prior art found for a schema-level composite key extension in OpenAPI · dikhan
`x-terraform-id` (field-level only, no composite support; not accepted as an alias).
