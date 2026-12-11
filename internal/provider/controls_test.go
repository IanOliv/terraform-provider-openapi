package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// collidingFieldsSpec has two properties that map to one attribute.
const collidingFieldsSpec = `
openapi: "3.0.3"
info:
  title: T
  version: "1"
paths:
  /api/widgets/{id}/:
    get:
      responses:
        "200":
          content:
            application/json:
              schema:
                type: object
                properties:
                  id: {type: integer}
                  fooBar: {type: string}
                  foo_bar: {type: string}
`

// renameCollisionSpec renames /api/things/ to gadget, which /api/gadgets/ already produces.
const renameCollisionSpec = `
openapi: "3.0.3"
info:
  title: T
  version: "1"
paths:
  /api/things/{id}/:
    x-tf-name: gadget
    get:
      responses:
        "200":
          content:
            application/json:
              schema:
                type: object
                properties:
                  id: {type: integer}
  /api/gadgets/{id}/:
    get:
      responses:
        "200":
          content:
            application/json:
              schema:
                type: object
                properties:
                  id: {type: integer}
`

// writeSingleServiceManifest writes specBody next to a manifest declaring it as service compute.
func writeSingleServiceManifest(t *testing.T, specBody string) string {
	t.Helper()
	specPath := writeSpec(t, specBody)
	manifest := filepath.Join(filepath.Dir(specPath), "m.yaml")
	if err := os.WriteFile(manifest,
		[]byte("version: \"1.0\"\nservices:\n  compute:\n    spec: spec.yaml\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return manifest
}

func TestNewWithEnv_DiscoveryErrorLabelLegacy(t *testing.T) {
	_, err := NewWithEnv("test", envMap(map[string]string{"OPENAPI_SPEC": writeSpec(t, collidingFieldsSpec)}))
	want := `invalid OpenAPI spec: resource "api_widget" (/api/widgets/{id}/): properties "fooBar" and ` +
		`"foo_bar" of the resource schema both map to attribute "foo_bar"; set a distinct ` +
		`x-tf-field-name on one of them`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestNewWithEnv_DiscoveryErrorLabelManifest(t *testing.T) {
	_, err := NewWithEnv("test", envMap(map[string]string{
		"OPENAPI_MANIFEST": writeSingleServiceManifest(t, collidingFieldsSpec),
	}))
	if err == nil || !strings.HasPrefix(err.Error(),
		`invalid OpenAPI spec: resource "compute/api_widget" (/api/widgets/{id}/): properties "fooBar"`) {
		t.Fatalf("error = %v, want the resource labelled compute/api_widget", err)
	}
}

func TestNewWithEnv_DiscoveryErrorPathLabelManifest(t *testing.T) {
	_, err := NewWithEnv("test", envMap(map[string]string{
		"OPENAPI_MANIFEST": writeSingleServiceManifest(t, strings.Replace(collidingFieldsSpec,
			"  /api/widgets/{id}/:\n", "  /api/widgets/{id}/:\n    x-tf-exclude: \"yes\"\n", 1)),
	}))
	want := `invalid OpenAPI spec: service "compute", path "/api/widgets/{id}/": path item: ` +
		`x-tf-exclude must be the boolean true or false, got "yes"`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestNewWithEnv_RenameCollisionLegacy(t *testing.T) {
	_, err := NewWithEnv("test", envMap(map[string]string{"OPENAPI_SPEC": writeSpec(t, renameCollisionSpec)}))
	if err == nil {
		t.Fatal("expected a collision error")
	}
	for _, want := range []string{
		`resource type "openapi_gadget" is produced by both gadget (/api/gadgets/{id}/) and ` +
			`gadget (/api/things/{id}/)`,
		"`x-tf-name`",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}
}

func TestNewWithEnv_RenameCollisionManifestSameService(t *testing.T) {
	_, err := NewWithEnv("test", envMap(map[string]string{
		"OPENAPI_MANIFEST": writeSingleServiceManifest(t, renameCollisionSpec),
	}))
	if err == nil || !strings.Contains(err.Error(),
		`"openapi_compute_gadget" is produced by both compute/gadget`) {
		t.Fatalf("error = %v, want a compute/gadget collision", err)
	}
}

func TestNewWithEnv_ControlsRegistration(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("acc_controls.yaml")})
	resources, dataSources := registeredNames(t, p)
	if got := strings.Join(resources, ","); got != "openapi_content_delivery_network" {
		t.Errorf("resources = %s", got)
	}
	if got := strings.Join(dataSources, ","); got != "openapi_manifest,openapi_content_delivery_networks" {
		t.Errorf("data sources = %s", got)
	}

	m := newTestProvider(t, map[string]string{
		"OPENAPI_MANIFEST": writeManifest(t, map[string]string{"edge": "acc_controls.yaml"}, nil),
	})
	resources, dataSources = registeredNames(t, m)
	if got := strings.Join(resources, ","); got != "openapi_edge_content_delivery_network" {
		t.Errorf("manifest resources = %s", got)
	}
	if got := strings.Join(dataSources, ","); got != "openapi_manifest,openapi_edge_content_delivery_networks" {
		t.Errorf("manifest data sources = %s", got)
	}
	entries := readCatalogDataSource(t, m)
	if len(entries) != 1 || entries[0].ResourceType.ValueString() != "openapi_edge_content_delivery_network" {
		t.Errorf("catalog entries = %+v", entries)
	}
}

// TestRenamedFields_StateRoundTrip maps renamed attributes, top level and nested, to OAS keys and
// back.
func TestRenamedFields_StateRoundTrip(t *testing.T) {
	model, err := spec.LoadModel(fixture("acc_controls.yaml"))
	if err != nil {
		t.Fatalf("LoadModel: %v", err)
	}
	specs, err := spec.DiscoverResources(model)
	if err != nil || len(specs) != 1 {
		t.Fatalf("DiscoverResources = %d specs, %v", len(specs), err)
	}
	_, attrTypes, _ := buildResourceSchema(specs[0].Fields, specs[0].Timeouts)

	raw := map[string]any{
		"id":          float64(7),
		"displayName": "edge",
		"originHost":  "origin.example.test",
		"settings":    map[string]any{"cacheTTL": float64(60)},
	}
	obj, diags := jsonToObject(raw, specs[0].Fields, attrTypes)
	if diags.HasError() {
		t.Fatalf("jsonToObject: %v", diags)
	}
	attrs := obj.Attributes()
	if v, ok := attrs["label"].(types.String); !ok || v.ValueString() != "edge" {
		t.Errorf("label = %v", attrs["label"])
	}
	if v, ok := attrs["origin"].(types.String); !ok || v.ValueString() != "origin.example.test" {
		t.Errorf("origin = %v", attrs["origin"])
	}
	settings, ok := attrs["settings"].(types.Object)
	if !ok {
		t.Fatalf("settings = %T", attrs["settings"])
	}
	if v, ok := settings.Attributes()["ttl_seconds"].(types.Int64); !ok || v.ValueInt64() != 60 {
		t.Errorf("settings.ttl_seconds = %v", settings.Attributes()["ttl_seconds"])
	}

	body := attrMapToJSON(attrs, specs[0].Fields)
	for _, k := range []string{"displayName", "originHost", "settings"} {
		if _, ok := body[k]; !ok {
			t.Errorf("body lacks OAS key %q: %v", k, body)
		}
	}
	for _, k := range []string{"label", "origin", "display_name"} {
		if _, ok := body[k]; ok {
			t.Errorf("body carries attribute name %q", k)
		}
	}
	nested, ok := body["settings"].(map[string]any)
	if !ok || nested["cacheTTL"] != int64(60) {
		t.Errorf("body settings = %v, want cacheTTL 60", body["settings"])
	}
}

// reservedNamesSpec has automatic attribute names that are Terraform meta-arguments or the
// timeouts block name; topLevel selects whether they sit at the root or in a nested object.
func reservedNamesSpec(topLevel bool) string {
	props := `
                  id: {type: integer}
                  limits:
                    type: object
                    properties:
                      timeouts: {type: integer}
                      count: {type: integer}`
	if topLevel {
		props += `
                  count: {type: integer}`
	}
	return `
openapi: "3.0.3"
info:
  title: T
  version: "1"
paths:
  /api/widgets/{id}/:
    get:
      responses:
        "200":
          content:
            application/json:
              schema:
                type: object
                properties:` + props + "\n"
}

// providerSchemaErrors returns the error summaries and details of GetProviderSchema, the path
// Terraform uses to load the schema.
func providerSchemaErrors(t *testing.T, specBody string) string {
	t.Helper()
	factory, err := NewWithEnv("test", envMap(map[string]string{"OPENAPI_SPEC": writeSpec(t, specBody)}))
	if err != nil {
		t.Fatalf("NewWithEnv: %v", err)
	}
	server, err := providerserver.NewProtocol6WithError(factory())()
	if err != nil {
		t.Fatalf("server: %v", err)
	}
	resp, err := server.GetProviderSchema(t.Context(), &tfprotov6.GetProviderSchemaRequest{})
	if err != nil {
		t.Fatalf("GetProviderSchema: %v", err)
	}
	var b strings.Builder
	for _, d := range resp.Diagnostics {
		if d.Severity == tfprotov6.DiagnosticSeverityError {
			b.WriteString(d.Summary + ": " + d.Detail + "\n")
		}
	}
	return b.String()
}

// TestReservedNames_AutomaticBehaviourUnchanged records what the framework does with automatic
// names that x-tf-field-name may not produce: nested ones are accepted, a root meta-argument is
// rejected when Terraform loads the schema, as before discovery controls.
func TestReservedNames_AutomaticBehaviourUnchanged(t *testing.T) {
	if errs := providerSchemaErrors(t, reservedNamesSpec(false)); errs != "" {
		t.Errorf("nested timeouts and count must be accepted, got %s", errs)
	}
	errs := providerSchemaErrors(t, reservedNamesSpec(true))
	if !strings.Contains(errs, `"count" is a reserved root attribute/block name`) {
		t.Errorf("framework errors = %q, want the reserved root name error", errs)
	}
}

// TestReservedNames_TopLevelTimeoutsProperty records what happens with a legacy top-level property
// named timeouts: the attribute and the timeouts block share one name and the framework does not
// report it when the schema is loaded. Automatic names keep this pre-existing behaviour; only
// x-tf-field-name is refused the name timeouts. If the framework starts rejecting it, this test
// fails and the behaviour must be reviewed.
func TestReservedNames_TopLevelTimeoutsProperty(t *testing.T) {
	body := strings.Replace(reservedNamesSpec(false), "                  limits:",
		"                  timeouts: {type: string}\n                  limits:", 1)
	if errs := providerSchemaErrors(t, body); errs != "" {
		t.Errorf("framework now reports a top-level timeouts property: %s", errs)
	}
}

// TestRenamedFields_ArrayOfObjectsRoundTrip maps a renamed attribute inside an array of objects to
// its OAS key and back.
func TestRenamedFields_ArrayOfObjectsRoundTrip(t *testing.T) {
	model, err := spec.LoadModel(writeSpec(t, `
openapi: "3.0.3"
info:
  title: T
  version: "1"
paths:
  /api/widgets/{id}/:
    get:
      responses:
        "200":
          content:
            application/json:
              schema:
                type: object
                properties:
                  id: {type: integer}
                  rules:
                    type: array
                    items:
                      type: object
                      properties:
                        matchPath: {type: string, x-tf-field-name: pattern}
                        weight: {type: integer}
`))
	if err != nil {
		t.Fatalf("LoadModel: %v", err)
	}
	specs, err := spec.DiscoverResources(model)
	if err != nil || len(specs) != 1 {
		t.Fatalf("DiscoverResources = %d specs, %v", len(specs), err)
	}
	_, attrTypes, _ := buildResourceSchema(specs[0].Fields, specs[0].Timeouts)
	raw := map[string]any{
		"id": float64(1),
		"rules": []any{
			map[string]any{"matchPath": "/a", "weight": float64(1)},
			map[string]any{"matchPath": "/b", "weight": float64(2)},
		},
	}
	obj, diags := jsonToObject(raw, specs[0].Fields, attrTypes)
	if diags.HasError() {
		t.Fatalf("jsonToObject: %v", diags)
	}
	rules, ok := obj.Attributes()["rules"].(types.List)
	if !ok || len(rules.Elements()) != 2 {
		t.Fatalf("rules = %v", obj.Attributes()["rules"])
	}
	first, ok := rules.Elements()[0].(types.Object)
	if !ok {
		t.Fatalf("rule = %T", rules.Elements()[0])
	}
	if v, ok := first.Attributes()["pattern"].(types.String); !ok || v.ValueString() != "/a" {
		t.Errorf("rules[0].pattern = %v", first.Attributes()["pattern"])
	}

	body := attrMapToJSON(obj.Attributes(), specs[0].Fields)
	list, ok := body["rules"].([]any)
	if !ok || len(list) != 2 {
		t.Fatalf("body rules = %v", body["rules"])
	}
	item, ok := list[1].(map[string]any)
	if !ok || item["matchPath"] != "/b" || item["weight"] != int64(2) {
		t.Errorf("body rules[1] = %v, want matchPath /b and weight 2", list[1])
	}
	if _, ok := item["pattern"]; ok {
		t.Error("body carries the attribute name pattern")
	}
}
