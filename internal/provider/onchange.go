package provider

import (
	"context"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// x-tf-on-change: error (ADR 0016). An attribute carrying it has no RequiresReplace; instead
// ModifyPlan rejects any difference between its prior and planned value on an existing resource,
// and Update checks again, before any request, for values that were unknown at plan time.

var _ resource.ResourceWithModifyPlan = &DynamicResource{}

// rejectChangeSummary is the summary of every rejection diagnostic.
const rejectChangeSummary = "Immutable Attribute Cannot Change"

// ModifyPlan rejects a change of an x-tf-on-change: error attribute of an existing resource.
// Creation (no prior state) and destroy (no plan) are not affected, and neither is a replacement
// requested explicitly (-replace, taint), which Terraform plans without prior state.
func (self *DynamicResource) ModifyPlan(
	ctx context.Context,
	req resource.ModifyPlanRequest,
	resp *resource.ModifyPlanResponse,
) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || !hasRejectChange(self.spec.Fields) {
		return
	}
	var plan, state types.Object
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	addRejections(rejectedChanges(self.spec.Fields, plan.Attributes(), state.Attributes(), path.Empty()),
		false, &resp.Diagnostics)
}

// rejection is one rejected change: an attribute, or a set whose elements differ in the
// x-tf-on-change: error attributes inside them.
type rejection struct {
	path  path.Path
	inSet bool
}

// addRejections adds one error per rejection. Messages name attributes, never values.
func addRejections(rs []rejection, atApply bool, diags *diag.Diagnostics) {
	for _, r := range rs {
		diags.AddAttributeError(r.path, rejectChangeSummary, rejectChangeDetail(r, atApply))
	}
}

// rejectChangeDetail explains a rejection.
func rejectChangeDetail(r rejection, atApply bool) string {
	what := r.path.String()
	if r.inSet {
		what = "the x-tf-on-change: error attributes of the elements of " + what
	}
	detail := "The API does not allow changing " + what + " after the resource is created " +
		"(x-immutable with x-tf-on-change: error), so it cannot be updated in place; setting, " +
		"removing or changing the value are all changes. Keep the prior value, or request the " +
		"replacement explicitly with `terraform apply -replace=<resource address>` and the new value."
	if atApply {
		detail += " No API request was made."
	}
	return detail
}

// hasRejectChange reports whether any field, at any depth, carries x-tf-on-change: error.
func hasRejectChange(fields []*spec.FieldSpec) bool {
	for _, f := range fields {
		if f.RejectChange || hasRejectChange(f.Nested) ||
			(f.ItemSpec != nil && hasRejectChange(f.ItemSpec.Nested)) {
			return true
		}
	}
	return false
}

// isNull reports whether a value is absent or null.
func isNull(v attr.Value) bool { return v == nil || v.IsNull() }

// isUnknown reports whether a value is present and unknown.
func isUnknown(v attr.Value) bool { return v != nil && v.IsUnknown() }

// attrsOf returns the attributes of an object value; empty for an absent, null or unknown one.
func attrsOf(v attr.Value) map[string]attr.Value {
	if o, ok := v.(types.Object); ok && !o.IsNull() && !o.IsUnknown() {
		return o.Attributes()
	}
	return nil
}

// elementsOf returns the elements of a list or set value; nil for an absent or null one.
func elementsOf(v attr.Value) []attr.Value {
	switch t := v.(type) {
	case types.List:
		if !t.IsNull() && !t.IsUnknown() {
			return t.Elements()
		}
	case types.Set:
		if !t.IsNull() && !t.IsUnknown() {
			return t.Elements()
		}
	}
	return nil
}

// rejectedChanges returns every x-tf-on-change: error attribute whose planned value differs from
// its prior value, null included on either side. Objects are walked attribute by attribute, list
// elements by position (an added or removed element is a change from or to null), and a set is
// rejected as a whole when the values of these attributes in its elements differ. A planned
// value that is unknown is skipped: Update checks again once it is known.
func rejectedChanges(fields []*spec.FieldSpec, plan, state map[string]attr.Value, prefix path.Path) []rejection {
	var out []rejection
	for _, f := range fields {
		if f.Synthetic {
			continue
		}
		p := prefix.AtName(f.Name)
		pv, sv := plan[f.Name], state[f.Name]
		if isUnknown(pv) || isUnknown(sv) {
			continue
		}
		if f.RejectChange {
			if isNull(pv) != isNull(sv) || (!isNull(pv) && !pv.Equal(sv)) {
				out = append(out, rejection{path: p})
			}
			continue
		}
		switch {
		case f.Type == "object" && hasRejectChange(f.Nested):
			out = append(out, rejectedChanges(f.Nested, attrsOf(pv), attrsOf(sv), p)...)
		case f.Type == "array" && f.ItemSpec != nil && hasRejectChange(f.ItemSpec.Nested):
			if _, isSet := pv.(types.Set); isSet {
				if setsDiffer(f.ItemSpec.Nested, elementsOf(pv), elementsOf(sv)) {
					out = append(out, rejection{path: p, inSet: true})
				}
				continue
			}
			if _, isSet := sv.(types.Set); isSet {
				if setsDiffer(f.ItemSpec.Nested, elementsOf(pv), elementsOf(sv)) {
					out = append(out, rejection{path: p, inSet: true})
				}
				continue
			}
			pe, se := elementsOf(pv), elementsOf(sv)
			for i := 0; i < len(pe) || i < len(se); i++ {
				var pi, si attr.Value
				if i < len(pe) {
					pi = pe[i]
				}
				if i < len(se) {
					si = se[i]
				}
				if isUnknown(pi) || isUnknown(si) {
					continue
				}
				out = append(out, rejectedChanges(f.ItemSpec.Nested, attrsOf(pi), attrsOf(si),
					p.AtListIndex(i))...)
			}
		}
	}
	return out
}

// setsDiffer compares the multisets of the x-tf-on-change: error values of set elements. A set
// holding unknown values is not compared; Update checks again once it is known.
func setsDiffer(fields []*spec.FieldSpec, plan, state []attr.Value) bool {
	a, okA := projections(fields, plan, true)
	b, okB := projections(fields, state, true)
	if !okA || !okB || len(a) != len(b) {
		return okA && okB
	}
	for i := range a {
		if a[i] != b[i] {
			return true
		}
	}
	return false
}

// projections returns the projections of list or set elements, sorted for a set; ok is false
// when a value is unknown.
func projections(fields []*spec.FieldSpec, elems []attr.Value, sorted bool) ([]string, bool) {
	out := make([]string, 0, len(elems))
	for _, e := range elems {
		if isUnknown(e) {
			return nil, false
		}
		s, ok := projection(fields, attrsOf(e))
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	if sorted {
		sort.Strings(out)
	}
	return out, true
}

// projection renders the x-tf-on-change: error values of an object, at any depth, as a string
// that is equal for two objects exactly when those values are equal.
func projection(fields []*spec.FieldSpec, attrs map[string]attr.Value) (string, bool) {
	var b strings.Builder
	for _, f := range fields {
		if f.Synthetic {
			continue
		}
		v := attrs[f.Name]
		if isUnknown(v) {
			return "", false
		}
		switch {
		case f.RejectChange:
			b.WriteString(f.Name + "=")
			if isNull(v) {
				b.WriteString("null;")
			} else {
				b.WriteString(v.String() + ";")
			}
		case f.Type == "object" && hasRejectChange(f.Nested):
			s, ok := projection(f.Nested, attrsOf(v))
			if !ok {
				return "", false
			}
			b.WriteString(f.Name + "{" + s + "}")
		case f.Type == "array" && f.ItemSpec != nil && hasRejectChange(f.ItemSpec.Nested):
			_, isSet := v.(types.Set)
			items, ok := projections(f.ItemSpec.Nested, elementsOf(v), isSet)
			if !ok {
				return "", false
			}
			b.WriteString(f.Name + "[" + strings.Join(items, ",") + "]")
		}
	}
	return b.String(), true
}
