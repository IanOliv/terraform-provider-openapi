package provider

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	dsschema "github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

var variableImport = []spec.ImportPart{
	{Param: "project", Attr: "project", Sep: ":"},
	{Param: "key", Attr: "key"},
}

func TestParseImportID(t *testing.T) {
	got, err := parseImportID("12:APP:MODE", variableImport)
	if err != nil || got["project"] != "12" || got["key"] != "APP:MODE" {
		t.Fatalf("got %v, %v; only the last value may contain the separator", got, err)
	}
	slash := []spec.ImportPart{
		{Param: "project", Attr: "project", Sep: "/"},
		{Param: "environment", Attr: "env", Sep: "/"},
		{Param: "id", Attr: "id"},
	}
	got, err = parseImportID("p/e/7", slash)
	if err != nil || got["project"] != "p" || got["env"] != "e" || got["id"] != "7" {
		t.Fatalf("got %v, %v", got, err)
	}
	for id, want := range map[string]string{
		"12":        `the import ID does not match the format "{project}:{key}": separator ":" after {project} not found`,
		":K":        `the value of {project} is empty`,
		"12:":       `the value of {key} is empty`,
		"":          `separator ":" after {project} not found`,
		"a/b:K":     `the value of {project} contains "/"`,
		"12:K/L":    `the value of {key} contains "/"`,
		"p/e/7/8":   "",
		"p//7":      "",
		"p/e/7/8/9": "",
	} {
		parts := variableImport
		if strings.HasPrefix(id, "p/") {
			parts = slash
		}
		_, err := parseImportID(id, parts)
		if err == nil {
			t.Errorf("parseImportID(%q) succeeded, want an error", id)
			continue
		}
		// The ID and its values may be sensitive: errors never echo them.
		for _, secret := range []string{`"12"`, "a/b", "K/L", "p/e/7"} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("parseImportID(%q) error %q echoes %s", id, err, secret)
			}
		}
		if want != "" && !strings.Contains(err.Error(), want) {
			t.Errorf("parseImportID(%q) = %q, want %q", id, err, want)
		}
	}
}

func TestPathValue(t *testing.T) {
	for _, tc := range []struct {
		v    attr.Value
		want string
	}{
		{types.StringValue("a"), "a"},
		{types.Int64Value(5), "5"},
		{types.StringNull(), ""},
		{types.Int64Unknown(), ""},
		{types.BoolValue(true), ""},
		{nil, ""},
	} {
		if got := pathValue(tc.v); got != tc.want {
			t.Errorf("pathValue(%v) = %q, want %q", tc.v, got, tc.want)
		}
	}
}

// nestedProvider registers acc_nested.yaml in single-spec mode.
func nestedProvider(t *testing.T) *OpenAPIProvider {
	t.Helper()
	return newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("acc_nested.yaml")})
}

func TestNested_Registration(t *testing.T) {
	p := nestedProvider(t)
	var names []string
	for _, e := range p.catalog.entries {
		names = append(names, e.ResourceTypeName+"/"+e.DataSourceTypeName)
	}
	want := "openapi_project/openapi_projects," +
		"openapi_project_environment/openapi_project_environments," +
		"openapi_project_environment_secret/openapi_project_environment_secrets," +
		"openapi_project_variable/openapi_project_variables"
	if strings.Join(names, ",") != want {
		t.Fatalf("catalog = %v, want %s", names, want)
	}

	v := findResource(t, p, "openapi_project_variable")
	project, ok := v.tfSchema.Attributes["project"].(schema.StringAttribute)
	if !ok || !project.Required || project.Computed || len(project.PlanModifiers) != 1 {
		t.Errorf("synthetic project = %+v", v.tfSchema.Attributes["project"])
	}
	key, ok := v.tfSchema.Attributes["key"].(schema.StringAttribute)
	if !ok || !key.Required {
		t.Errorf("key = %+v", v.tfSchema.Attributes["key"])
	}

	// The item property named like the parent stays an ordinary computed attribute; the parent
	// is the synthetic parent_project.
	e := findResource(t, p, "openapi_project_environment")
	if a, ok := e.tfSchema.Attributes["project"].(schema.Int64Attribute); !ok || a.Required || !a.Computed {
		t.Errorf("ordinary project = %+v", e.tfSchema.Attributes["project"])
	}
	if a, ok := e.tfSchema.Attributes["parent_project"].(schema.StringAttribute); !ok || !a.Required ||
		len(a.PlanModifiers) != 1 {
		t.Errorf("parent_project = %+v", e.tfSchema.Attributes["parent_project"])
	}

	ds := findDataSource(t, p, "openapi_project_environment_secrets")
	if _, ok := ds.attrTypes["project"]; ok {
		t.Error("synthetic parents must not be item attributes of the data source")
	}
	dsSchema := buildNestedDataSourceSchema(ds.spec)
	for _, arg := range []string{"project", "environment"} {
		a, ok := dsSchema.Attributes[arg].(dsschema.StringAttribute)
		if !ok || !a.Required {
			t.Errorf("data source argument %s = %+v", arg, dsSchema.Attributes[arg])
		}
	}
	items, ok := dsSchema.Attributes["items"].(dsschema.ListNestedAttribute)
	if !ok {
		t.Fatalf("items = %T", dsSchema.Attributes["items"])
	}
	if _, ok := items.NestedObject.Attributes["environment"]; ok {
		t.Error("synthetic environment must not be an item attribute")
	}
	if _, ok := items.NestedObject.Attributes["name"]; !ok {
		t.Error("items lack name")
	}
}

func TestNested_StateKeepsSyntheticValues(t *testing.T) {
	r := findResource(t, nestedProvider(t), "openapi_project_variable")
	priorTypes := map[string]attr.Type{"key": types.StringType, "value": types.StringType, "project": types.StringType}
	prior := types.ObjectValueMust(priorTypes, map[string]attr.Value{
		"key": types.StringValue("K"), "value": types.StringValue("old"), "project": types.StringValue("12"),
	})
	state, diags := r.buildStateWithTimeouts(
		map[string]any{"key": "K", "value": "new", "project": "from-api"},
		types.ObjectNull(timeoutsAttrTypes), prior)
	if diags.HasError() {
		t.Fatalf("diags: %v", diags)
	}
	attrs := state.Attributes()
	if !attrs["project"].Equal(types.StringValue("12")) || !attrs["value"].Equal(types.StringValue("new")) {
		t.Errorf("state = %v; project must come from the prior value, value from the API", attrs)
	}
}

func TestNested_RequestBodyOmitsParents(t *testing.T) {
	p := nestedProvider(t)
	v := findResource(t, p, "openapi_project_variable")
	plan := types.ObjectValueMust(map[string]attr.Type{
		"key": types.StringType, "value": types.StringType, "project": types.StringType,
	}, map[string]attr.Value{
		"key": types.StringValue("K"), "value": types.StringValue("v"), "project": types.StringValue("12"),
	})
	body := v.requestBody(plan)
	if len(body) != 2 || body["key"] != "K" || body["value"] != "v" {
		t.Errorf("variable body = %v, want key and value only", body)
	}

	e := findResource(t, p, "openapi_project_environment")
	envPlan := types.ObjectValueMust(map[string]attr.Type{
		"id": types.StringType, "project": types.Int64Type, "name": types.StringType,
		"parent_project": types.StringType,
	}, map[string]attr.Value{
		"id": types.StringUnknown(), "project": types.Int64Unknown(), "name": types.StringValue("n"),
		"parent_project": types.StringValue("12"),
	})
	if body := e.requestBody(envPlan); len(body) != 1 || body["name"] != "n" {
		t.Errorf("environment body = %v, want name only", body)
	}
	path, err := e.collectionPath(envPlan)
	if err != nil || path != "/api/v1/projects/12/environments/" {
		t.Errorf("collection path = %q, %v", path, err)
	}
}

func TestNested_ItemPathEscapedAndChecked(t *testing.T) {
	v := findResource(t, nestedProvider(t), "openapi_project_variable")
	types3 := map[string]attr.Type{"key": types.StringType, "value": types.StringType, "project": types.StringType}
	state := func(project, key string) types.Object {
		return types.ObjectValueMust(types3, map[string]attr.Value{
			"key": types.StringValue(key), "value": types.StringNull(), "project": types.StringValue(project),
		})
	}
	var diags diag.Diagnostics
	got, ok := v.itemPath(state("a b", "K?#"), "read", &diags)
	if !ok || got != "/api/v1/projects/a%20b/variables/K%3F%23/" {
		t.Errorf("itemPath = %q, %v, %v", got, ok, diags)
	}
	for _, s := range []types.Object{state("", "K"), state("1/2", "K"), state("1", "a/b")} {
		diags = nil
		if _, ok := v.itemPath(s, "delete", &diags); ok || !diags.HasError() {
			t.Errorf("itemPath(%v) succeeded", s)
			continue
		}
		text := diagText(diags)
		if !strings.Contains(text, "Unable to delete project_variable: path parameter {") ||
			!strings.Contains(text, "No API request was made") || strings.Contains(text, "1/2") {
			t.Errorf("diagnostic = %q", text)
		}
	}
}

func TestClient_SendsEscapedPath(t *testing.T) {
	api := newCRUDServer(t, "", "projects", "variables").withKey("variables", "key", true)
	c, err := NewClient(api.URL(), "", false, "", "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := c.Create(t.Context(), "/api/v1/projects/", map[string]any{"name": "p"}); err != nil {
		t.Fatalf("Create project: %v", err)
	}
	if _, err := c.Create(t.Context(), "/api/v1/projects/1/variables/", map[string]any{"key": "A B?"}); err != nil {
		t.Fatalf("Create variable: %v", err)
	}
	p, err := spec.ResolvePath("/api/v1/projects/{project}/variables/{key}/",
		map[string]string{"project": "1", "key": "A B?"})
	if err != nil {
		t.Fatalf("ResolvePath: %v", err)
	}
	_, found, err := c.Read(t.Context(), p, time.Minute)
	if err != nil || !found {
		t.Fatalf("Read %s: found=%v err=%v", p, found, err)
	}
	last := api.Requests()[len(api.Requests())-1]
	if last.RawPath != "/api/v1/projects/1/variables/A%20B%3F/" || last.Path != "/api/v1/projects/1/variables/A B?/" {
		t.Errorf("request path = %q (raw %q)", last.Path, last.RawPath)
	}
}

func TestMock_RefusesDeletingParentWithChildren(t *testing.T) {
	api := newNestedServer(t)
	c, err := NewClient(api.URL(), nestedToken, false, "", "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if _, err := c.Create(t.Context(), "/api/v1/projects/", map[string]any{"name": "p"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := c.Create(t.Context(), "/api/v1/projects/1/environments/", map[string]any{"name": "e"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := c.Create(t.Context(), "/api/v1/projects/9/environments/", map[string]any{"name": "e"}); err == nil {
		t.Error("create below a missing parent must fail")
	}
	if items := api.Items("projects/1/environments"); len(items) != 1 || items[0]["project"] != 1 {
		t.Errorf("environments = %v, want project echoed", items)
	}
	// The client retries a 409, so send the DELETE directly.
	req, err := http.NewRequestWithContext(t.Context(), http.MethodDelete, api.URL()+"/api/v1/projects/1/", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+nestedToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("DELETE: %v", err)
	}
	if err := resp.Body.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if resp.StatusCode != http.StatusConflict || api.Count("projects") != 1 {
		t.Errorf("delete of a parent with children: status %d, %d projects; want 409 and 1",
			resp.StatusCode, api.Count("projects"))
	}
}

func TestNested_NameCollisionWithFlatResource(t *testing.T) {
	get := `
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                type: object
                properties:
                  id: {type: integer, readOnly: true}
`
	post := `
    post:
      responses: {"201": {description: Created}}
`
	body := `openapi: "3.0.3"
info: {title: t, version: "1"}
paths:
  /api/project-variables/:` + post + `
  /api/project-variables/{id}/:` + get + `
  /api/projects/{project}/variables/:` + post + `
  /api/projects/{project}/variables/{id}/:` + get
	_, err := NewWithEnv("test", envMap(map[string]string{"OPENAPI_SPEC": writeSpec(t, body)}))
	want := `resource type "openapi_project_variable" is produced by both project_variable ` +
		`(/api/project-variables/{id}/) and project_variable (/api/projects/{project}/variables/{id}/)`
	nested := "the type of /api/projects/{project}/variables/{id}/ comes from a nested path " +
		"discovered since nested resources are supported: set `x-tf-name` on it, or " +
		"`x-tf-exclude: true` to keep it out"
	if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), nested) {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

// objectWith builds an object of attrTypes with null values except values.
func objectWith(t *testing.T, attrTypes map[string]attr.Type, values map[string]attr.Value) types.Object {
	t.Helper()
	attrs := make(map[string]attr.Value, len(attrTypes))
	for name, typ := range attrTypes {
		v, ok := values[name]
		if !ok {
			nv, err := typ.ValueFromTerraform(t.Context(), tftypes.NewValue(typ.TerraformType(t.Context()), nil))
			if err != nil {
				t.Fatalf("null %s: %v", name, err)
			}
			v = nv
		}
		attrs[name] = v
	}
	return types.ObjectValueMust(attrTypes, attrs)
}

// TestFlatItemPath_LegacySubstitution pins the request paths of a flat resource to the
// substitution used before nested resources: the identity goes into the path as is, with no
// escaping and no rejection, exactly as `git show 7ff499c:internal/spec/types.go` did.
func TestFlatItemPath_LegacySubstitution(t *testing.T) {
	r := findResource(t, newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("acc_legacy.yaml")}),
		"openapi_gadget")
	legacy := func(id string) string { // ResolvedItemPath as of 7ff499c
		return strings.ReplaceAll(r.spec.ItemPath, "{"+r.spec.IDPathParam+"}", id)
	}
	for id, want := range map[string]string{
		"a b":        "/api/v1/gadgets/a b/",
		"grp%2Fproj": "/api/v1/gadgets/grp%2Fproj/",
		"x/y":        "/api/v1/gadgets/x/y/",
		"a;b,c":      "/api/v1/gadgets/a;b,c/",
		"ü":          "/api/v1/gadgets/ü/",
		"42":         "/api/v1/gadgets/42/",
	} {
		var diags diag.Diagnostics
		got, ok := r.itemPath(objectWith(t, r.attrTypes, map[string]attr.Value{"id": types.StringValue(id)}),
			"read", &diags)
		if !ok || diags.HasError() || got != want || got != legacy(id) {
			t.Errorf("itemPath(%q) = %q, %v, %v; want %q", id, got, ok, diags, want)
		}
	}
	got, err := r.collectionPath(objectWith(t, r.attrTypes, nil))
	if err != nil || got != r.spec.ListPath {
		t.Errorf("collectionPath = %q, %v; want %q", got, err, r.spec.ListPath)
	}
}

func TestWithPlannedIdentity(t *testing.T) {
	slug := &spec.FieldSpec{Name: "slug", OASName: "slug", IsID: true, PrimaryKey: true, Writable: true}
	raw := map[string]any{"id": 1.0}
	got := withPlannedIdentity(raw, map[string]any{"slug": "core"}, []*spec.FieldSpec{slug})
	if got["slug"] != "core" || got["id"] != 1.0 || raw["slug"] != nil {
		t.Errorf("got %v (raw %v); want the planned slug added to a copy", got, raw)
	}
	if got := withPlannedIdentity(map[string]any{"slug": "api"}, map[string]any{"slug": "core"},
		[]*spec.FieldSpec{slug}); got["slug"] != "api" {
		t.Errorf("the API value wins, got %v", got)
	}
	for name, f := range map[string]*spec.FieldSpec{
		"server-assigned": {Name: "serial", OASName: "serial", IsID: true, PrimaryKey: true},
		"implicit id":     {Name: "id", OASName: "id", IsID: true, Writable: true},
	} {
		if got := withPlannedIdentity(map[string]any{}, map[string]any{f.OASName: "v"},
			[]*spec.FieldSpec{f}); got[f.OASName] != nil {
			t.Errorf("%s: got %v, want no fallback", name, got)
		}
	}
}
