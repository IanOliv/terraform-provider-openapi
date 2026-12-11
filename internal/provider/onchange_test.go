package provider

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

func TestCheckPlannedChange(t *testing.T) {
	present := tftypes.NewValue(tftypes.String, "x")
	absent := tftypes.NewValue(tftypes.String, nil)
	p := path.Root("region")
	cases := []struct {
		name         string
		state, plan  tftypes.Value
		stateV, plnV attr.Value
		wantErr      bool
	}{
		{"change", present, present, types.StringValue("eu"), types.StringValue("us"), true},
		{"unchanged", present, present, types.StringValue("eu"), types.StringValue("eu"), false},
		{"create", absent, present, types.StringNull(), types.StringValue("us"), false},
		{"destroy", present, absent, types.StringValue("eu"), types.StringNull(), false},
		{"unknown plan", present, present, types.StringValue("eu"), types.StringUnknown(), false},
		{"null prior value", present, present, types.StringNull(), types.StringValue("us"), false},
		{"integer change", present, present, types.Int64Value(1), types.Int64Value(2), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var diags diag.Diagnostics
			checkPlannedChange(tc.state, tc.plan, p, tc.stateV, tc.plnV, &diags)
			if diags.HasError() != tc.wantErr {
				t.Fatalf("HasError = %v, want %v: %v", diags.HasError(), tc.wantErr, diags)
			}
			if tc.wantErr {
				text := diagText(diags)
				for _, want := range []string{"Immutable Attribute Cannot Change", "changing region",
					"terraform apply -replace=<resource address>"} {
					if !strings.Contains(text, want) {
						t.Errorf("diagnostic lacks %q: %s", want, text)
					}
				}
				assertNoSecrets(t, text, "eu", "us")
			}
		})
	}
}

func TestRejectChangeModifier_AllTypes(t *testing.T) {
	ctx := t.Context()
	state := tfsdk.State{Raw: tftypes.NewValue(tftypes.String, "x")}
	plan := tfsdk.Plan{Raw: tftypes.NewValue(tftypes.String, "x")}
	m := rejectChangeModifier{}
	if m.Description(ctx) == "" || m.MarkdownDescription(ctx) == "" {
		t.Error("descriptions must be set")
	}
	var s planmodifier.StringResponse
	m.PlanModifyString(ctx, planmodifier.StringRequest{State: state, Plan: plan, Path: path.Root("a"),
		StateValue: types.StringValue("1"), PlanValue: types.StringValue("2")}, &s)
	var i planmodifier.Int64Response
	m.PlanModifyInt64(ctx, planmodifier.Int64Request{State: state, Plan: plan, Path: path.Root("b"),
		StateValue: types.Int64Value(1), PlanValue: types.Int64Value(2)}, &i)
	var f planmodifier.Float64Response
	m.PlanModifyFloat64(ctx, planmodifier.Float64Request{State: state, Plan: plan, Path: path.Root("c"),
		StateValue: types.Float64Value(1), PlanValue: types.Float64Value(2)}, &f)
	var b planmodifier.BoolResponse
	m.PlanModifyBool(ctx, planmodifier.BoolRequest{State: state, Plan: plan, Path: path.Root("d"),
		StateValue: types.BoolValue(true), PlanValue: types.BoolValue(false)}, &b)
	for name, d := range map[string]diag.Diagnostics{"string": s.Diagnostics, "int64": i.Diagnostics,
		"float64": f.Diagnostics, "bool": b.Diagnostics} {
		if !d.HasError() {
			t.Errorf("%s: no error", name)
		}
	}
}

// onChangeResource loads the acceptance fixture and returns its server resource.
func onChangeResource(t *testing.T) *DynamicResource {
	t.Helper()
	p := newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("acc_onchange.yaml")})
	return findResource(t, p, "openapi_server")
}

func TestOnChange_SchemaModifiers(t *testing.T) {
	r := onChangeResource(t)
	hasReject := func(mods []planmodifier.String) (reject, replace bool) {
		for _, m := range mods {
			if _, ok := m.(rejectChangeModifier); ok {
				reject = true
			}
			if strings.Contains(fmt.Sprintf("%T", m), "requiresReplace") {
				replace = true
			}
		}
		return reject, replace
	}
	region, ok := r.tfSchema.Attributes["region"].(schema.StringAttribute)
	if !ok {
		t.Fatal("region is not a string attribute")
	}
	if reject, replace := hasReject(region.PlanModifiers); !reject || replace {
		t.Errorf("region: reject=%v replace=%v, want reject only", reject, replace)
	}
	zone, ok := r.tfSchema.Attributes["zone"].(schema.StringAttribute)
	if !ok {
		t.Fatal("zone is not a string attribute")
	}
	if reject, replace := hasReject(zone.PlanModifiers); reject || !replace {
		t.Errorf("zone: reject=%v replace=%v, want replace only", reject, replace)
	}
	settings, ok := r.tfSchema.Attributes["settings"].(schema.SingleNestedAttribute)
	if !ok {
		t.Fatal("settings is not a nested attribute")
	}
	tier, ok := settings.Attributes["tier"].(schema.StringAttribute)
	if !ok {
		t.Fatal("tier is not a string attribute")
	}
	if reject, replace := hasReject(tier.PlanModifiers); !reject || replace {
		t.Errorf("settings.tier: reject=%v replace=%v, want reject only", reject, replace)
	}
}

func TestRejectedChanges_Walk(t *testing.T) {
	tier := &spec.FieldSpec{Name: "tier", Type: "string", Immutable: true, RejectChange: true}
	label := &spec.FieldSpec{Name: "label", Type: "string", Immutable: true, RejectChange: true}
	fields := []*spec.FieldSpec{
		{Name: "region", Type: "string", Immutable: true, RejectChange: true},
		{Name: "name", Type: "string"},
		{Name: "parent", Type: "string", Synthetic: true, RejectChange: true},
		{Name: "settings", Type: "object", Nested: []*spec.FieldSpec{tier}},
		{Name: "disks", Type: "array", ItemSpec: &spec.FieldSpec{Type: "object", Nested: []*spec.FieldSpec{label}}},
		{Name: "set", Type: "array", Unordered: true, UniqueItems: true,
			ItemSpec: &spec.FieldSpec{Type: "object", Nested: []*spec.FieldSpec{label}}},
	}
	objType := map[string]attr.Type{"tier": types.StringType}
	diskType := map[string]attr.Type{"label": types.StringType}
	obj := func(v string) attr.Value {
		return types.ObjectValueMust(objType, map[string]attr.Value{"tier": types.StringValue(v)})
	}
	disk := func(v string) attr.Value {
		return types.ObjectValueMust(diskType, map[string]attr.Value{"label": types.StringValue(v)})
	}
	diskList := func(vs ...string) attr.Value {
		elems := make([]attr.Value, 0, len(vs))
		for _, v := range vs {
			elems = append(elems, disk(v))
		}
		return types.ListValueMust(types.ObjectType{AttrTypes: diskType}, elems)
	}
	diskSet := func(v string) attr.Value {
		return types.SetValueMust(types.ObjectType{AttrTypes: diskType}, []attr.Value{disk(v)})
	}
	state := map[string]attr.Value{
		"region": types.StringValue("eu"), "name": types.StringValue("a"),
		"parent": types.StringValue("p1"), "settings": obj("gold"),
		"disks": diskList("d1", "d2"), "set": diskSet("s1"),
	}
	plan := map[string]attr.Value{
		"region": types.StringValue("us"), "name": types.StringValue("b"),
		"parent": types.StringValue("p2"), "settings": obj("silver"),
		"disks": diskList("d1", "x2", "d3"), "set": diskSet("s2"),
	}
	got := rejectedChanges(fields, plan, state, path.Empty())
	want := []string{"region", "settings.tier", "disks[1].label"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i, p := range got {
		if p.String() != want[i] {
			t.Errorf("path %d = %s, want %s", i, p, want[i])
		}
	}
	if got := rejectedChanges(fields, state, state, path.Empty()); len(got) != 0 {
		t.Errorf("unchanged: got %v", got)
	}
	unknown := map[string]attr.Value{"region": types.StringUnknown(), "settings": types.ObjectUnknown(objType)}
	if got := rejectedChanges(fields, unknown, state, path.Empty()); len(got) != 0 {
		t.Errorf("unknown plan: got %v", got)
	}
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

	allTypes := make(map[string]attr.Type, len(r.attrTypes)+1)
	for k, v := range r.attrTypes {
		allTypes[k] = v
	}
	allTypes["timeouts"] = r.timeoutsType
	settingsType, ok := r.attrTypes["settings"].(types.ObjectType)
	if !ok {
		t.Fatal("settings is not an object type")
	}
	build := func(region string) tftypes.Value {
		settings := types.ObjectValueMust(settingsType.AttrTypes, map[string]attr.Value{
			"tier": types.StringValue("gold"), "note": types.StringValue("n")})
		obj := objectWith(t, allTypes, map[string]attr.Value{
			"id": types.StringValue("1"), "name": types.StringValue("a"),
			"region": types.StringValue(region), "zone": types.StringValue("z"),
			"settings": settings,
		})
		raw, err := obj.ToTerraformValue(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return raw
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
