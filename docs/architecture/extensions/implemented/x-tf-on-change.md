# `x-tf-on-change`


## Properties

* **Scope**: field
* **Value**: `replace` (default) or `error`
* **Requires**: `x-immutable: true` on the same property


## Description

Chooses what a change to an [`x-immutable`](x-immutable.md) property does in a Terraform plan.

* `replace`: the plan destroys and recreates the resource. This is the behaviour of
  `x-immutable` alone.
* `error`: on an existing resource, any change of the value (including setting it when it was
  null and removing it) fails the plan with an error naming the attribute, and nothing is sent
  to the API. Inside lists, elements are compared by position, so adding, removing or reordering
  elements is a change; inside sets, a change of these values in any element is rejected for the
  whole set.
  Replacement must be requested explicitly with `terraform apply -replace=<resource address>`
  (or `terraform taint`). Creating and destroying the resource are not affected.

When the new value is not known at plan time (it comes from a resource created in the same
apply), the check runs again before the update request, which then fails without any request.

The extension is valid on string, integer, number, boolean and untyped properties, at any depth
(inside objects and list item objects), where `x-immutable` acts. Any other value, a property
without `x-immutable: true`, an object or array property, an array items schema and the identity
property are startup errors.

Decision record: [ADR 0016](../../decisions/0016-reject-on-update-policy.md).


## Example

```yaml
Database:
  type: object
  properties:
    engine:
      type: string
      x-immutable: true
      x-tf-on-change: error   # never replace a database because the engine changed
    zone:
      type: string
      x-immutable: true       # replaced on change, as before
```

```hcl
resource "openapi_database" "main" {
  engine = "postgres" # changing it fails the plan:
  zone   = "z1"       # changing it plans a replacement
}
```

```text
Error: Immutable Attribute Cannot Change

  with openapi_database.main,
  on main.tf line 2, in resource "openapi_database" "main":

The API does not allow changing engine after the resource is created (x-immutable with
x-tf-on-change: error), so it cannot be updated in place. Keep the prior value, or request the
replacement explicitly with `terraform apply -replace=<resource address>` and the new value.
```


## Prior art

**`x-tf-` prefix** because the choice between replacing and refusing is how this provider maps a
write-once property to Terraform, not a property of the API (ADR 0006).

dikhan `x-terraform-immutable` (reject) versus `x-terraform-force-new` (replace). Their
spellings are not accepted as aliases.
