package provider

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// onChangeResource loads the acceptance fixture and returns its server resource.
func onChangeResource(t *testing.T) *DynamicResource {
	t.Helper()
	p := newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("acc_onchange.yaml")})
	return findResource(t, p, "openapi_server")
}

func TestOnChange_SchemaModifiers(t *testing.T) {
	r := onChangeResource(t)
	replaces := func(mods []planmodifier.String) bool {
		for _, m := range mods {
			if strings.Contains(fmt.Sprintf("%T", m), "requiresReplace") {
				return true
			}
		}
		return false
	}
	attrOf := func(attrs map[string]schema.Attribute, name string) schema.StringAttribute {
		a, ok := attrs[name].(schema.StringAttribute)
		if !ok {
			t.Fatalf("%s is not a string attribute", name)
		}
		return a
	}
	settings, ok := r.tfSchema.Attributes["settings"].(schema.SingleNestedAttribute)
	if !ok {
		t.Fatal("settings is not a nested attribute")
	}
	for name, a := range map[string]schema.StringAttribute{
		"region":        attrOf(r.tfSchema.Attributes, "region"),
		"settings.tier": attrOf(settings.Attributes, "tier"),
	} {
		if replaces(a.PlanModifiers) || len(a.PlanModifiers) != 1 {
			t.Errorf("%s: want only UseNonNullStateForUnknown, got %d modifiers", name, len(a.PlanModifiers))
		}
	}
	if !replaces(attrOf(r.tfSchema.Attributes, "zone").PlanModifiers) {
		t.Error("zone (x-immutable alone) must require replacement")
	}
}

// walkFields covers top-level, nested object, list item object and set item object attributes.
func walkFields() []*spec.FieldSpec {
	tier := &spec.FieldSpec{Name: "tier", Type: "string", Immutable: true, RejectChange: true}
	label := &spec.FieldSpec{Name: "label", Type: "string", Immutable: true, RejectChange: true}
	return []*spec.FieldSpec{
		{Name: "region", Type: "string", Immutable: true, RejectChange: true},
		{Name: "name", Type: "string"},
		{Name: "parent", Type: "string", Synthetic: true, RejectChange: true},
		{Name: "settings", Type: "object", Nested: []*spec.FieldSpec{tier}},
		{Name: "disks", Type: "array", ItemSpec: &spec.FieldSpec{Type: "object", Nested: []*spec.FieldSpec{label}}},
		{Name: "set", Type: "array", Unordered: true, UniqueItems: true,
			ItemSpec: &spec.FieldSpec{Type: "object", Nested: []*spec.FieldSpec{label}}},
	}
}

var (
	walkObjType  = map[string]attr.Type{"tier": types.StringType}
	walkDiskType = map[string]attr.Type{"label": types.StringType}
)

func walkObj(v attr.Value) attr.Value {
	return types.ObjectValueMust(walkObjType, map[string]attr.Value{"tier": v})
}

func walkDisk(v string) attr.Value {
	return types.ObjectValueMust(walkDiskType, map[string]attr.Value{"label": types.StringValue(v)})
}

func walkList(vs ...string) attr.Value {
	elems := make([]attr.Value, 0, len(vs))
	for _, v := range vs {
		elems = append(elems, walkDisk(v))
	}
	return types.ListValueMust(types.ObjectType{AttrTypes: walkDiskType}, elems)
}

func walkSet(vs ...string) attr.Value {
	elems := make([]attr.Value, 0, len(vs))
	for _, v := range vs {
		elems = append(elems, walkDisk(v))
	}
	return types.SetValueMust(types.ObjectType{AttrTypes: walkDiskType}, elems)
}

func walkState() map[string]attr.Value {
	return map[string]attr.Value{
		"region": types.StringValue("eu"), "name": types.StringValue("a"),
		"parent": types.StringValue("p1"), "settings": walkObj(types.StringValue("gold")),
		"disks": walkList("d1", "d2"), "set": walkSet("s1", "s2"),
	}
}

func rejectedPaths(rs []rejection) []string {
	out := make([]string, 0, len(rs))
	for _, r := range rs {
		s := r.path.String()
		if r.inSet {
			s += " (set)"
		}
		out = append(out, s)
	}
	return out
}

func TestRejectedChanges_Walk(t *testing.T) {
	cases := []struct {
		name   string
		change map[string]attr.Value
		want   []string
	}{
		{"unchanged", nil, nil},
		{"mutable attributes and synthetic parents are ignored",
			map[string]attr.Value{"name": types.StringValue("b"), "parent": types.StringValue("p2")}, nil},
		{"value change", map[string]attr.Value{"region": types.StringValue("us")}, []string{"region"}},
		{"value to null", map[string]attr.Value{"region": types.StringNull()}, []string{"region"}},
		{"nested change", map[string]attr.Value{"settings": walkObj(types.StringValue("silver"))},
			[]string{"settings.tier"}},
		{"nested object removed", map[string]attr.Value{"settings": types.ObjectNull(walkObjType)},
			[]string{"settings.tier"}},
		{"list element changed by position", map[string]attr.Value{"disks": walkList("d2", "d1")},
			[]string{"disks[0].label", "disks[1].label"}},
		{"list element appended", map[string]attr.Value{"disks": walkList("d1", "d2", "d3")},
			[]string{"disks[2].label"}},
		{"list element removed", map[string]attr.Value{"disks": walkList("d1")}, []string{"disks[1].label"}},
		{"set element changed", map[string]attr.Value{"set": walkSet("s1", "x2")}, []string{"set (set)"}},
		{"set element added", map[string]attr.Value{"set": walkSet("s1", "s2", "s3")}, []string{"set (set)"}},
		{"set reordered is no change", map[string]attr.Value{"set": walkSet("s2", "s1")}, nil},
		{"unknown values wait for Update", map[string]attr.Value{"region": types.StringUnknown(),
			"settings": types.ObjectUnknown(walkObjType),
			"set":      types.SetUnknown(types.ObjectType{AttrTypes: walkDiskType})}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plan := walkState()
			for k, v := range tc.change {
				plan[k] = v
			}
			got := rejectedPaths(rejectedChanges(walkFields(), plan, walkState(), path.Empty()))
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}

	// Null prior value, as after an import of an object without it: setting it is a change.
	state := walkState()
	state["region"] = types.StringNull()
	state["settings"] = types.ObjectNull(walkObjType)
	got := rejectedPaths(rejectedChanges(walkFields(), walkState(), state, path.Empty()))
	if strings.Join(got, ",") != "region,settings.tier" {
		t.Errorf("null to value: got %v", got)
	}
}

func TestModifyPlan_RejectsOnlyExistingResources(t *testing.T) {
	ctx := t.Context()
	r := onChangeResource(t)
	allTypes := onChangeTypes(t, r)
	build := func(region attr.Value) tftypes.Value {
		return onChangeObject(t, r, allTypes, region)
	}
	null := tftypes.NewValue(allTypes.TerraformType(ctx), nil)
	cases := []struct {
		name        string
		state, plan tftypes.Value
		wantErr     bool
	}{
		{"change", build(types.StringValue("eu")), build(types.StringValue("us")), true},
		{"null to value", build(types.StringNull()), build(types.StringValue("us")), true},
		{"value to null", build(types.StringValue("eu")), build(types.StringNull()), true},
		{"unchanged", build(types.StringValue("eu")), build(types.StringValue("eu")), false},
		{"unknown", build(types.StringValue("eu")), build(types.StringUnknown()), false},
		{"create", null, build(types.StringValue("us")), false},
		{"destroy", build(types.StringValue("eu")), null, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := resource.ModifyPlanRequest{
				State: tfsdk.State{Schema: r.tfSchema, Raw: tc.state},
				Plan:  tfsdk.Plan{Schema: r.tfSchema, Raw: tc.plan},
			}
			resp := resource.ModifyPlanResponse{Plan: req.Plan}
			r.ModifyPlan(ctx, req, &resp)
			if resp.Diagnostics.HasError() != tc.wantErr {
				t.Fatalf("HasError = %v: %s", resp.Diagnostics.HasError(), diagText(resp.Diagnostics))
			}
			if tc.wantErr {
				text := diagText(resp.Diagnostics)
				for _, want := range []string{rejectChangeSummary, "changing region",
					"terraform apply -replace=<resource address>"} {
					if !strings.Contains(text, want) {
						t.Errorf("diagnostic lacks %q: %s", want, text)
					}
				}
				assertNoSecrets(t, text, `"eu"`, `"us"`)
			}
		})
	}
}

// onChangeTypes returns the object type of the server resource, timeouts included.
func onChangeTypes(t *testing.T, r *DynamicResource) types.ObjectType {
	t.Helper()
	allTypes := make(map[string]attr.Type, len(r.attrTypes)+1)
	for k, v := range r.attrTypes {
		allTypes[k] = v
	}
	allTypes["timeouts"] = r.timeoutsType
	return types.ObjectType{AttrTypes: allTypes}
}

// onChangeObject builds a server plan or state with the given region.
func onChangeObject(t *testing.T, r *DynamicResource, typ types.ObjectType, region attr.Value) tftypes.Value {
	t.Helper()
	settingsType, ok := r.attrTypes["settings"].(types.ObjectType)
	if !ok {
		t.Fatal("settings is not an object type")
	}
	settings := types.ObjectValueMust(settingsType.AttrTypes, map[string]attr.Value{
		"tier": types.StringValue("gold"), "note": types.StringValue("n")})
	obj := objectWith(t, typ.AttrTypes, map[string]attr.Value{
		"id": types.StringValue("1"), "name": types.StringValue("a"),
		"region": region, "zone": types.StringValue("z"), "settings": settings,
	})
	raw, err := obj.ToTerraformValue(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestOnChange_UpdateFailsBeforeRequest(t *testing.T) {
	ctx := t.Context()
	r := onChangeResource(t)
	api := newEchoServer(t, http.StatusOK)
	client, err := NewClient(api.srv.URL, "", false, "", "")
	if err != nil {
		t.Fatal(err)
	}
	r.client = client

	typ := onChangeTypes(t, r)
	build := func(region string) tftypes.Value {
		return onChangeObject(t, r, typ, types.StringValue(region))
	}
	req := resource.UpdateRequest{
		Plan:  tfsdk.Plan{Schema: r.tfSchema, Raw: build("us")},
		State: tfsdk.State{Schema: r.tfSchema, Raw: build("eu")},
	}
	resp := resource.UpdateResponse{State: tfsdk.State{Schema: r.tfSchema, Raw: build("eu")}}
	r.Update(ctx, req, &resp)
	text := diagText(resp.Diagnostics)
	if !strings.Contains(text, "Immutable Attribute Cannot Change") ||
		!strings.Contains(text, "changing region") || !strings.Contains(text, "No API request was made") {
		t.Errorf("diagnostics = %s", text)
	}
	if n := len(api.requests()); n != 0 {
		t.Errorf("got %d requests, want 0", n)
	}

	// The same plan with the prior region proceeds to the API.
	req.Plan = tfsdk.Plan{Schema: r.tfSchema, Raw: build("eu")}
	resp = resource.UpdateResponse{State: tfsdk.State{Schema: r.tfSchema, Raw: build("eu")}}
	r.Update(ctx, req, &resp)
	if n := len(api.requests()); n != 1 {
		t.Errorf("got %d requests, want 1", n)
	}
}
