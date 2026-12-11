# Primary keys and resource identity


## What a primary key is

A primary key is the minimal set of fields that uniquely identifies a resource. In a relational
database it is declared with `PRIMARY KEY`; in Django it is `primary_key=True` on a model field.
In a REST API it is the value (or values) used to address a specific resource instance in a URL
and to uniquely identify it in Terraform state.


## Single primary keys

Most well-designed REST APIs assign a single primary key to every resource, regardless of the
resource's natural identity. The API generates an opaque `id` (integer, UUID, slug) at creation
time and uses it everywhere:

```
GET /api/variables/{id}/
```

This is the standard Django REST Framework pattern. The provider handles it with no configuration:
it falls back to a field named `id` automatically.


## Composite keys

Some APIs have no primary key. The resource's identity is the combination of multiple fields.

The canonical example is a GitLab project variable, whose identity is
`(project, key, environment_scope)`. There is no generated `id`; the API addresses the resource as
(this provider supports the path part, not the query part):

```
GET /api/projects/{project}/variables/{key}?filter[environment_scope]={scope}
```

In Terraform, composite keys are expressed as a single import string with a separator:

```
terraform import gitlab_project_variable.example '12345:MY_VAR:*'
```

The separator is a convention chosen by the provider author; `:` and `/` are both common.


## How the provider handles primary keys

The provider resolves the identity of a resource in this order:

1. The item schema carries `x-primary-key` naming one of its properties:
   `x-primary-key: slug`.
2. The item schema has a property named `id`.
3. None found. The resource is still registered, as it always was: create works, but read,
   update, delete and import fail with a missing-ID error. Declare `x-primary-key` to fix it.

The item schema is the `200` JSON response of the item `GET`; when it is a `$ref`, put the
extension on the referenced schema:

```yaml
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

The provider then:

* substitutes the `slug` value for the last parameter of the item path (`/teams/{slug}/`) on
  read, update and delete;
* exposes `slug` as a string attribute under its normal name (an `x-tf-field-name` applies);
* makes `slug` required, because the client chooses it, and replaces the team when it changes,
  because update requests never carry the identity;
* keeps `id` as an ordinary computed integer attribute.

```hcl
resource "openapi_team" "core" {
  slug = "core"
  name = "Core"
}
```

```shell
terraform import openapi_team.core core
```

If the create response omits a slug the client chose, the planned slug is kept. If an identity is
still missing after a create, for example a server-assigned serial absent from the response, the
apply fails with a message that the object was created but cannot be tracked.

A read-only identity, such as a serial the server assigns, is computed and stable across plans,
exactly like `id`. The property must be a `string` or an `integer`; anything else, a missing
property or a non-string value stops the provider at startup with a message naming the resource.

### Composite keys with a format string

For a [nested resource](nested-resources.md), `x-primary-key` may be a format string whose
placeholders are the parent path parameters plus one property, the identity:

```yaml
Variable:
  type: object
  x-primary-key: "{project}:{key}"
```

* Every parent path parameter appears exactly once; exactly one placeholder is not a parent, and
  it names the identity property (`key`).
* The format starts and ends with a placeholder; the text between two placeholders is not empty.
* It defines the `terraform import` ID: `terraform import openapi_project_variable.v '12:MY_VAR'`.
  Without it, a nested resource is imported as its parent values and identity joined by `/`.
* On a flat resource, `"{slug}"` means the same as `slug`; more placeholders are an error.

Values in a composite key come from path parameters only. Keys carried in query parameters, such
as GitLab's `environment_scope`, are not supported.


## Why composite keys are rare in DRF APIs

Django REST Framework uses a single `pk` (primary key) as the default lookup field. A composite
lookup requires a custom `lookup_field` and a custom URL conf, which is uncommon enough to be a
deliberate design choice. APIs built on DRF almost always have a surrogate `id`.

Composite keys are more common in:

* APIs that expose relational junction tables directly (e.g. role-permission assignments).
* Cloud provider APIs that pre-date REST conventions (e.g. AWS IAM, some Azure resources).
* APIs where the natural key is human-meaningful and stable (e.g. GitLab project variables,
  where `key` is the variable name and changing it creates a new variable).


## ID field type: string in resources, API's native type in data sources

Terraform requires the ID of a managed resource to be a string. This is because `terraform import`
passes the ID as a command-line argument (always a string), and the framework stores it in state as
`tftypes.String`. For this reason this provider always maps the ID field to `StringType` in resource
schemas, regardless of the API's declared type (integer, UUID, etc.).

The value is converted transparently when reading from or writing to the API.

Unlike resources, data sources do not support `terraform import` and no such conversion is needed.


## Decision record

See [ADR 0008](../architecture/decisions/0008-primary-key-design.md),
[ADR 0014](../architecture/decisions/0014-nested-resources-and-composite-identity.md) and the
[`x-primary-key` reference](../architecture/extensions/implemented/x-primary-key.md).
