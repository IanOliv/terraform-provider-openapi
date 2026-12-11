# `x-immutable`


## Properties

* **Scope**: field
* **Value**: `true`


## Description

Marks a field that can be set at creation time but cannot be changed afterward. The provider
attaches two plan modifiers:

* `UseNonNullStateForUnknown` — the value is stable after creation, so the prior state value is
  carried into the plan (no spurious "known after apply" noise).
* `RequiresReplace` — if the value changes, Terraform destroys and recreates the resource.

To refuse the change instead of replacing the resource, add
[`x-tf-on-change: error`](x-tf-on-change.md) to the same property: the plan then fails with an
error and replacement must be requested explicitly with `terraform apply -replace=…`.


## Example

```yaml
vlan_id:
  type: integer
  x-immutable: true
```


## Prior art

**Kept bare** because this semantic is API-intrinsic (the field is write-once by the API's own
rules) and has community convergence: ReDoc renders it, and OAS issue #2720 proposes standardising
it. The name has 640+ real-world usages with compatible meaning.

dikhan `x-terraform-immutable` and `x-terraform-force-new` (collapsed into one; the reject
policy is opted into separately with [`x-tf-on-change: error`](x-tf-on-change.md)) · ReDoc renders `x-immutable: true`
in generated documentation · Azure equivalent: `x-ms-mutability: ["create"]` (array-based, also
covers read-only and update-only combinations) · OAS issue [#2720] proposes native support in a
future spec version.

[#2720]: https://github.com/OAI/OpenAPI-Specification/issues/2720
