# 16. Reject-on-update policy for immutable fields

Date: 2026-12-11


## Status

Accepted


## Context

`x-immutable: true` marks a property the API does not let a client change after creation. The
provider attaches `RequiresReplace`, so a changed value plans a destroy and a create. For many
resources that is the right answer; for others (a database, a volume, anything holding data) a
silent replacement in a plan that looks like an edit is dangerous. Dikhan distinguished
`x-terraform-immutable` (reject) from `x-terraform-force-new` (replace). Issue #6 (phase 6 of the
Dikhan parity plan) asks for an explicit reject policy without changing what `x-immutable`
means.

OpenAPI 3 has no keyword for how a client should react to a change of a write-once property: the
choice between replacing and refusing is a Terraform mapping decision. ADR 0006 therefore calls
for an `x-tf-` extension.


## Decision

* New field-level extension `x-tf-on-change`, value `replace` (the default, today's behaviour)
  or `error`.
* It is valid only on a property with `x-immutable: true` whose type is string, integer, number,
  boolean or untyped: the places where `x-immutable` acts today, at any depth (nested objects and
  list item objects included). Any other value, a property without `x-immutable: true`, an
  object or array property, an array items schema or the identity property is a startup error
  naming the property.
* `x-immutable` alone keeps planning a replacement.
* With `error`, the attribute keeps `UseNonNullStateForUnknown` and loses `RequiresReplace`. The
  resource's `ModifyPlan` compares, for an existing resource (prior state not null as a whole),
  the prior and planned value of every such attribute: any difference, including null to a
  value and a value to null, fails the plan with an error on that attribute, stating that the
  API does not allow changing it and that replacement must be requested explicitly with
  `terraform apply -replace=<resource address>`. Values are not shown.
* Creation (null prior state) and destroy are unaffected. A replacement requested explicitly
  (`-replace`, `taint`) is planned by Terraform without prior state and is therefore allowed.
* A planned value unknown at plan time is checked again in Update, before any request; a
  difference fails there with the same message and "No API request was made".
* Nested objects are compared attribute by attribute (a removed object is a change to null).
  List elements are compared by position: an added or removed element is a change from or to
  null, and reordering is a change. A set is rejected as a whole when the values of these
  attributes in its elements differ as a multiset; the error names the set attribute.
* A resource-level check is used instead of an attribute plan modifier because attribute
  modifiers do not run for removed list or set elements and see no prior value for changed set
  elements; an earlier attribute-level version let those changes through to the update request.


## Consequences

* Spec authors can protect stateful resources from accidental replacement while keeping
  `x-immutable` meaningful for every other consumer of the spec.
* A rejected plan never reaches the API; the user decides explicitly to replace.
* Existing specs and states are unchanged: the extension is opt-in and `replace` is the default.
* The Update re-check covers values derived from resources created in the same apply; the error
  then appears during apply, after earlier resources were changed, as any apply-time error does.
