package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// rejectChangeModifier implements x-tf-on-change: error (ADR 0016). A change to the attribute of
// an existing resource is a plan error instead of a replacement. Creation and destroy are not
// affected, and neither is a replacement planned for another reason (taint, -replace), for
// which Terraform plans the new object without prior state.
type rejectChangeModifier struct{}

var (
	_ planmodifier.String  = rejectChangeModifier{}
	_ planmodifier.Int64   = rejectChangeModifier{}
	_ planmodifier.Float64 = rejectChangeModifier{}
	_ planmodifier.Bool    = rejectChangeModifier{}
)

const rejectChangeDescription = "The API does not allow changing this value after creation; " +
	"a change is an error, replacement must be requested explicitly."

func (rejectChangeModifier) Description(context.Context) string { return rejectChangeDescription }

func (rejectChangeModifier) MarkdownDescription(context.Context) string {
	return rejectChangeDescription
}

func (rejectChangeModifier) PlanModifyString(
	_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse,
) {
	checkPlannedChange(req.State.Raw, req.Plan.Raw, req.Path, req.StateValue, req.PlanValue, &resp.Diagnostics)
}

func (rejectChangeModifier) PlanModifyInt64(
	_ context.Context, req planmodifier.Int64Request, resp *planmodifier.Int64Response,
) {
	checkPlannedChange(req.State.Raw, req.Plan.Raw, req.Path, req.StateValue, req.PlanValue, &resp.Diagnostics)
}

func (rejectChangeModifier) PlanModifyFloat64(
	_ context.Context, req planmodifier.Float64Request, resp *planmodifier.Float64Response,
) {
	checkPlannedChange(req.State.Raw, req.Plan.Raw, req.Path, req.StateValue, req.PlanValue, &resp.Diagnostics)
}

func (rejectChangeModifier) PlanModifyBool(
	_ context.Context, req planmodifier.BoolRequest, resp *planmodifier.BoolResponse,
) {
	checkPlannedChange(req.State.Raw, req.Plan.Raw, req.Path, req.StateValue, req.PlanValue, &resp.Diagnostics)
}

// checkPlannedChange adds the rejection error when an existing resource (state and plan not
// null) has a non-null prior value and a known, different planned value. An unknown planned
// value is checked again by Update before any request.
func checkPlannedChange(
	state, plan tftypes.Value,
	p path.Path,
	stateValue, planValue attr.Value,
	diags *diag.Diagnostics,
) {
	if state.IsNull() || plan.IsNull() {
		return
	}
	if !changed(stateValue, planValue) {
		return
	}
	diags.AddAttributeError(p, "Immutable Attribute Cannot Change", rejectChangeDetail(p, false))
}

// changed reports whether a non-null prior value differs from a known planned value.
func changed(stateValue, planValue attr.Value) bool {
	if stateValue == nil || planValue == nil || stateValue.IsNull() || stateValue.IsUnknown() ||
		planValue.IsUnknown() {
		return false
	}
	return !planValue.Equal(stateValue)
}

// rejectChangeDetail explains the rejection. It names the attribute, never its values.
func rejectChangeDetail(p path.Path, atApply bool) string {
	detail := "The API does not allow changing " + p.String() + " after the resource is " +
		"created (x-immutable with x-tf-on-change: error), so it cannot be updated in place. " +
		"Keep the prior value, or request the replacement explicitly with " +
		"`terraform apply -replace=<resource address>` and the new value."
	if atApply {
		detail += " No API request was made."
	}
	return detail
}

// rejectedChanges returns the path of every attribute with x-tf-on-change: error whose planned
// value differs from a non-null prior value. It walks nested objects and list elements by index,
// as the plan modifiers do; set elements are matched by value, so a changed element has no prior
// value and is not reported. Update calls it once the plan is known, before any request.
func rejectedChanges(fields []*spec.FieldSpec, plan, state map[string]attr.Value, prefix path.Path) []path.Path {
	var out []path.Path
	for _, f := range fields {
		if f.Synthetic {
			continue
		}
		p := prefix.AtName(f.Name)
		pv, sv := plan[f.Name], state[f.Name]
		if pv == nil || sv == nil || pv.IsNull() || sv.IsNull() || pv.IsUnknown() || sv.IsUnknown() {
			continue
		}
		if f.RejectChange {
			if changed(sv, pv) {
				out = append(out, p)
			}
			continue
		}
		switch {
		case f.Type == "object":
			po, okP := pv.(types.Object)
			so, okS := sv.(types.Object)
			if okP && okS {
				out = append(out, rejectedChanges(f.Nested, po.Attributes(), so.Attributes(), p)...)
			}
		case f.Type == "array" && f.ItemSpec != nil && f.ItemSpec.Type == "object":
			pl, okP := pv.(types.List)
			sl, okS := sv.(types.List)
			if !okP || !okS {
				continue // a set, matched by value
			}
			pe, se := pl.Elements(), sl.Elements()
			for i := 0; i < len(pe) && i < len(se); i++ {
				po, okP := pe[i].(types.Object)
				so, okS := se[i].(types.Object)
				if !okP || !okS || po.IsNull() || so.IsNull() || po.IsUnknown() || so.IsUnknown() {
					continue
				}
				out = append(out, rejectedChanges(f.ItemSpec.Nested, po.Attributes(), so.Attributes(),
					p.AtListIndex(i))...)
			}
		}
	}
	return out
}
