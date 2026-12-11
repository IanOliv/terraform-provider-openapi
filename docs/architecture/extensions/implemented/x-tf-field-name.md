# `x-tf-field-name`


## Properties

* **Scope**: field: a property schema, at the top level or in a nested object
* **Value**: string matching `^[a-z][a-z0-9_]*$`
* **Decision**: [ADR 0013](../../decisions/0013-discovery-controls.md)


## Description

Replaces the automatic snake_case attribute name of a property. Only the Terraform name changes:
request bodies and response parsing keep the OAS property name, and so do the `required` list
and the POST body used to decide which fields are writable.

Rules, each enforced at startup:

* The value must match `^[a-z][a-z0-9_]*$`.
* Two properties of the same object must not end with the same attribute name, whether it is
  automatic or overridden. This also catches pairs such as `fooBar` and `foo_bar` that collided
  silently before:

  ```text
  invalid OpenAPI spec: resource "cdn" (/api/v1/cdns/{id}/): properties "fooBar" and "foo_bar" of the resource schema both map to attribute "foo_bar"; set a distinct x-tf-field-name on one of them
  ```

* The identifier is found by its OAS name. At the top level the `id` property cannot be renamed,
  no other property can be renamed to `id`, and `timeouts` is reserved for the timeouts block.
* On an array `items` schema the extension is an error: set it on the array property instead.
* Adding the extension to an existing property renames the attribute; configurations that use
  the old name must be updated.
* With a `$ref` property, put the extension on the referenced schema or wrap the reference in
  `allOf`, because OpenAPI 3.0 ignores keywords next to `$ref`.


## Example

```yaml
Cdn:
  type: object
  properties:
    id:
      type: integer
      readOnly: true
    displayName:
      type: string
      x-tf-field-name: label
    settings:
      type: object
      properties:
        cacheTTL:
          type: integer
          x-tf-field-name: ttl_seconds
```

```hcl
resource "openapi_cdn" "edge" {
  label = "edge-1"            # sent as "displayName"
  settings = {
    ttl_seconds = 60          # sent as "cacheTTL"
  }
}
```


## Prior art

dikhan `x-terraform-field-name` (not accepted as an alias).
