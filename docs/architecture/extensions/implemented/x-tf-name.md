# `x-tf-name`


## Properties

* **Scope**: resource: the collection path item, the item path item, or the collection `post`
  operation
* **Value**: string matching `^[a-z][a-z0-9_]*$`
* **Decision**: [ADR 0013](../../decisions/0013-discovery-controls.md)


## Description

Replaces the singular resource name derived from the path. The data source uses the plural of
the value, inflected on its last underscore-separated word. Paths, the identifier and every
request are unchanged.

| Spec | Single-spec mode | Manifest mode, service `edge` | Manifest mode, `prefix: ""` |
|---|---|---|---|
| `/cdns/` without `x-tf-name` | `openapi_cdn`, `openapi_cdns` | `openapi_edge_cdn`, `openapi_edge_cdns` | `openapi_cdn`, `openapi_cdns` |
| `x-tf-name: content_delivery_network` | `openapi_content_delivery_network`, `openapi_content_delivery_networks` | `openapi_edge_content_delivery_network`, `openapi_edge_content_delivery_networks` | `openapi_content_delivery_network`, `openapi_content_delivery_networks` |

Rules, each enforced at startup:

* The value must match `^[a-z][a-z0-9_]*$`.
* When several of the three places carry a value, they must be equal.
* `x-tf-name` on any other operation of the collection or item path (`get`, an item `patch`, …)
  is an error rather than being ignored.
* On deeper paths such as `/api/v1/cdns/{id}/purge/` the value syntax is checked, but it names
  nothing and never renames the parent resource. A
  [nested resource](../../../guides/nested-resources.md) is renamed the same way, from its own
  collection or item path; its default name joins the singular of every segment
  (`project_variable`).
* The resulting type names go through the collision checks of
  [ADR 0012](../../decisions/0012-multi-spec-manifest-engine.md): two resources, two data sources,
  or a data source named like `<prefix>_manifest`, stop the provider in both modes.

```text
invalid OpenAPI spec: resource "cdn" (/api/v1/cdns/{id}/): conflicting x-tf-name values "alpha" on the path item /api/v1/cdns/, "beta" on the post operation of /api/v1/cdns/; set one value, or the same value everywhere
```

Renaming changes the Terraform type, so existing state needs a `removed` block followed by an
`import`, as described for prefix changes in the [multi-spec guide](../../../guides/multi-spec.md).


## Example

```yaml
paths:
  /api/v1/cdns/:
    x-tf-name: content_delivery_network
    get: …
    post: …
  /api/v1/cdns/{id}/:
    get: …
```


## Prior art

dikhan `x-terraform-resource-name` (not accepted as an alias) · Speakeasy
`x-speakeasy-name-override`.
