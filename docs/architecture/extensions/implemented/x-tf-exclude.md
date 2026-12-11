# `x-tf-exclude`


## Properties

* **Scope**: resource: the collection path item, the item path item, or any operation of either
* **Value**: YAML boolean `true` or `false`
* **Decision**: [ADR 0013](../../decisions/0013-discovery-controls.md)


## Description

Removes a resource from the provider. An excluded resource registers no resource type, no data
source and no entry in the `<prefix>_manifest` catalog data source; Terraform reports its type
names as unsupported. Use it for internal admin endpoints, action endpoints or any path that
exists in the spec but must not be managed by Terraform.

* `true` on the collection or item path item, or on any of their operations, excludes the
  resource. A deeper path such as `/api/v1/secrets/{id}/rotate/` is not a resource; the
  extension on it excludes nothing, and in particular not the parent resource. A
  [nested resource](../../../guides/nested-resources.md) is excluded the same way, from its own
  collection or item path.
* `false` is accepted and changes nothing.
* Any other value, including the quoted string `"true"`, a number or a mapping, stops the
  provider at startup. Values are checked on every path, including deeper paths and paths that
  start with a parameter:

  ```text
  invalid OpenAPI spec: path "/api/v1/secrets/": path item: x-tf-exclude must be the boolean true or false, got "true"
  ```

  In manifest mode the message starts with `service "<name>", path …`.
* An excluded resource is not built, so its other discovery errors (conflicting `x-tf-name`,
  attribute collisions) are not reported.


## Example

```yaml
paths:
  /api/v1/secrets/:
    x-tf-exclude: true
    get: …
    post: …
  /api/v1/secrets/{id}/:
    get: …
```

Neither `openapi_secret` nor `openapi_secrets` is registered.


## Prior art

**Namespaced** because the decision to hide something from a Terraform provider is purely a
Terraform concern; it has no meaning for documentation generators or SDK tools.

dikhan `x-terraform-exclude-resource` (not accepted as an alias) · HashiCorp codegen addresses
the same need via an `ignores` list in its generator config file rather than an in-spec
extension.
