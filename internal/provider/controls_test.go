package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/types"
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
