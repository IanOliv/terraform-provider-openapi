# Discovery controls

Three extensions let a spec author adjust what discovery produces without changing the API:

| Extension | Where | Effect |
|---|---|---|
| [`x-tf-exclude: true`](../architecture/extensions/implemented/x-tf-exclude.md) | collection or item path item, or any of their operations | Hides the resource: no resource, no data source, no catalog entry |
| [`x-tf-name: <name>`](../architecture/extensions/implemented/x-tf-name.md) | collection or item path item, or the collection `post` | Replaces the path-derived singular name; the data source uses its plural |
| [`x-tf-field-name: <name>`](../architecture/extensions/implemented/x-tf-field-name.md) | a property schema, at any depth | Replaces the snake_case attribute name; the API still sees the OAS name |

Only the collection path (`/cdns/`) and the item path (`/cdns/{id}/`) of a resource count; an
extension on a deeper path such as `/cdns/{id}/purge/` never affects the resource. A
[nested resource](nested-resources.md) has its own collection and item paths
(`/cdns/{cdn}/rules/`, `/cdns/{cdn}/rules/{id}/`), where the extensions work the same way.
`x-tf-field-name` must be written inline on the property, not on a schema reached by `$ref`.

Names match `^[a-z][a-z0-9_]*$`. Every invalid value, conflicting `x-tf-name`, type name
collision or attribute name collision stops the provider at startup with a message naming the
resource (`service/resource` in manifest mode). The rationale is in
[ADR 0013](../architecture/decisions/0013-discovery-controls.md).


## Example

```yaml
paths:
  /api/v1/cdns/:
    x-tf-name: content_delivery_network
    get: …
    post: …
  /api/v1/cdns/{id}/:
    get:
      responses:
        "200":
          content:
            application/json:
              schema:
                type: object
                required: [id, displayName]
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
    patch: …
    delete: …
  /api/v1/secrets/:
    x-tf-exclude: true
    get: …
    post: …
  /api/v1/secrets/{id}/:
    get: …
```

Single-spec mode registers `openapi_content_delivery_network` and the data source
`openapi_content_delivery_networks`; `openapi_cdn` and `openapi_secret` do not exist.

```hcl
resource "openapi_content_delivery_network" "edge" {
  label = "edge-1"     # sent to the API as "displayName"
  settings = {
    ttl_seconds = 60   # sent to the API as "cacheTTL"
  }
}

data "openapi_content_delivery_networks" "all" {}
```

In manifest mode the service prefix still applies. With the spec above declared as service
`edge`, the types are `openapi_edge_content_delivery_network` and
`openapi_edge_content_delivery_networks`:

```hcl
provider "openapi" {
  alias   = "edge"
  service = "edge"
}

resource "openapi_edge_content_delivery_network" "edge" {
  provider = openapi.edge
  label    = "edge-1"
}
```


## Errors

```text
invalid OpenAPI spec: resource "edge/cdn" (/api/v1/cdns/{id}/): conflicting x-tf-name values "alpha" on the path item /api/v1/cdns/, "beta" on the post operation of /api/v1/cdns/; set one value, or the same value everywhere
invalid OpenAPI spec: resource "edge/content_delivery_network" (/api/v1/cdns/{id}/): properties "displayName" and "label" of the resource schema both map to attribute "label"; set a distinct x-tf-field-name on one of them
resource type "openapi_vm" is produced by both compute/vm (/api/v1/vms/{id}/) and machines/vm (/api/v1/machines/{id}/); set a distinct `prefix` for service "compute" or "machines" in the manifest, or a distinct `x-tf-name` in one of their OpenAPI specs
```

Two properties whose automatic names collide, such as `fooBar` and `foo_bar`, are an error too:
give one of them an `x-tf-field-name`.


## Renaming an existing resource or attribute

`x-tf-name` renames the Terraform type. Existing state keeps the old type, and this provider
cannot move state between types: use a `removed` block and an `import`, as described for prefix
changes in the [multi-spec guide](multi-spec.md).

`x-tf-field-name` renames an attribute of the same type; configurations that set or reference
the old attribute name must be updated.
