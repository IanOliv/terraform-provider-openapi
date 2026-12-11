package provider

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// envMap returns an environment lookup function backed by m.
func envMap(m map[string]string) func(string) string {
	return func(key string) string { return m[key] }
}

// fixture returns the path of a file under testdata.
func fixture(name string) string {
	return filepath.Join("testdata", name)
}

// newTestProvider builds a provider from env and fails the test on error.
func newTestProvider(t *testing.T, env map[string]string) *OpenAPIProvider {
	t.Helper()
	factory, err := NewWithEnv("test", envMap(env))
	if err != nil {
		t.Fatalf("NewWithEnv: %v", err)
	}
	p, ok := factory().(*OpenAPIProvider)
	if !ok {
		t.Fatal("factory did not return *OpenAPIProvider")
	}
	return p
}

// registeredNames returns the resource and data source type names registered by p.
func registeredNames(t *testing.T, p *OpenAPIProvider) ([]string, []string) {
	t.Helper()
	ctx := t.Context()
	var resources, dataSources []string
	for _, f := range p.Resources(ctx) {
		var resp resource.MetadataResponse
		f().Metadata(ctx, resource.MetadataRequest{ProviderTypeName: "openapi"}, &resp)
		resources = append(resources, resp.TypeName)
	}
	for _, f := range p.DataSources(ctx) {
		var resp datasource.MetadataResponse
		f().Metadata(ctx, datasource.MetadataRequest{ProviderTypeName: "openapi"}, &resp)
		dataSources = append(dataSources, resp.TypeName)
	}
	return resources, dataSources
}

func writeSpec(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "spec.yaml")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return path
}

// --- mode table ----------------------------------------------------------------------------------

func TestNewWithEnv_ModeTable(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantErr []string
	}{
		{"neither", map[string]string{}, []string{"OPENAPI_SPEC", "OPENAPI_MANIFEST", "neither"}},
		{"both", map[string]string{
			"OPENAPI_SPEC":     fixture("legacy.yaml"),
			"OPENAPI_MANIFEST": fixture("manifest_one.yaml"),
		}, []string{"OPENAPI_SPEC and OPENAPI_MANIFEST are both set"}},
		{"legacy", map[string]string{"OPENAPI_SPEC": fixture("legacy.yaml")}, nil},
		{"manifest", map[string]string{"OPENAPI_MANIFEST": fixture("manifest_two.yaml")}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			factory, err := NewWithEnv("test", envMap(tc.env))
			if tc.wantErr == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if factory == nil {
					t.Fatal("nil factory")
				}
				return
			}
			if err == nil {
				t.Fatal("expected error")
			}
			for _, want := range tc.wantErr {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not contain %q", err.Error(), want)
				}
			}
		})
	}
}

func TestNewWithEnv_NilLookup(t *testing.T) {
	if _, err := NewWithEnv("test", nil); err == nil {
		t.Fatal("expected error")
	}
}

func TestNewWithEnv_InvalidUntypedMode(t *testing.T) {
	_, err := NewWithEnv("test", envMap(map[string]string{
		"OPENAPI_SPEC":         fixture("legacy.yaml"),
		"OPENAPI_UNTYPED_MODE": "strict",
	}))
	if err == nil || err.Error() != `invalid OPENAPI_UNTYPED_MODE "strict", must be json or error` {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestNewWithEnv_LegacySpecLoadError(t *testing.T) {
	_, err := NewWithEnv("test", envMap(map[string]string{"OPENAPI_SPEC": "/nonexistent/spec.yaml"}))
	if err == nil || !strings.HasPrefix(err.Error(), "unable to load spec from /nonexistent/spec.yaml: ") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestNewWithEnv_ManifestLoadErrors(t *testing.T) {
	_, err := NewWithEnv("test", envMap(map[string]string{"OPENAPI_MANIFEST": "/nonexistent/m.yaml"}))
	if err == nil || !strings.Contains(err.Error(), "unable to load OPENAPI_MANIFEST") {
		t.Fatalf("unexpected error: %v", err)
	}

	dir := t.TempDir()
	manifest := filepath.Join(dir, "m.yaml")
	body := "version: \"1.0\"\nservices:\n  compute:\n    spec: missing.yaml\n"
	if err := os.WriteFile(manifest, []byte(body), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	_, err = NewWithEnv("test", envMap(map[string]string{"OPENAPI_MANIFEST": manifest}))
	if err == nil || !strings.Contains(err.Error(), `unable to load spec for service "compute"`) ||
		!strings.Contains(err.Error(), filepath.Join(dir, "missing.yaml")) {
		t.Fatalf("unexpected error: %v", err)
	}
}

// --- naming and registration ---------------------------------------------------------------------

func TestNewWithEnv_LegacyNamesUnchanged(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("legacy.yaml")})
	resources, dataSources := registeredNames(t, p)
	if got := strings.Join(resources, ","); got != "openapi_gadget,openapi_widget" {
		t.Errorf("resources = %s", got)
	}
	if got := strings.Join(dataSources, ","); got != "openapi_manifest,openapi_gadgets,openapi_widgets" {
		t.Errorf("data sources = %s", got)
	}
}

func TestNewWithEnv_LegacyCustomPrefix(t *testing.T) {
	p := newTestProvider(t, map[string]string{
		"OPENAPI_SPEC":   fixture("legacy.yaml"),
		"OPENAPI_PREFIX": "acme",
	})
	resources, dataSources := registeredNames(t, p)
	if got := strings.Join(resources, ","); got != "acme_gadget,acme_widget" {
		t.Errorf("resources = %s", got)
	}
	if dataSources[0] != "acme_manifest" {
		t.Errorf("catalog data source = %s", dataSources[0])
	}
}

func TestNewWithEnv_ManifestNamesAndOrder(t *testing.T) {
	wantResources := "openapi_compute_disk,openapi_compute_vm,openapi_net_vlan,openapi_net_vm"
	wantData := "openapi_manifest,openapi_compute_disks,openapi_compute_vms,openapi_net_vlans,openapi_net_vms"
	for range 10 {
		p := newTestProvider(t, map[string]string{"OPENAPI_MANIFEST": fixture("manifest_two.yaml")})
		resources, dataSources := registeredNames(t, p)
		if got := strings.Join(resources, ","); got != wantResources {
			t.Fatalf("resources = %s, want %s", got, wantResources)
		}
		if got := strings.Join(dataSources, ","); got != wantData {
			t.Fatalf("data sources = %s, want %s", got, wantData)
		}
	}
}

func TestNewWithEnv_ManifestEmptyPrefixMatchesLegacyNames(t *testing.T) {
	legacy := newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("legacy.yaml")})
	manifest := newTestProvider(t, map[string]string{"OPENAPI_MANIFEST": fixture("manifest_empty_prefix.yaml")})
	lr, ld := registeredNames(t, legacy)
	mr, md := registeredNames(t, manifest)
	if strings.Join(lr, ",") != strings.Join(mr, ",") || strings.Join(ld, ",") != strings.Join(md, ",") {
		t.Errorf("legacy (%v, %v) and empty-prefix manifest (%v, %v) differ", lr, ld, mr, md)
	}
}

func TestNewWithEnv_ManifestCollision(t *testing.T) {
	_, err := NewWithEnv("test", envMap(map[string]string{"OPENAPI_MANIFEST": fixture("manifest_collision.yaml")}))
	if err == nil {
		t.Fatal("expected collision error")
	}
	for _, want := range []string{`"openapi_shared_vm"`, "compute/vm", "network/vm", "`prefix`"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}
}

// --- startup validation --------------------------------------------------------------------------

const badTimeoutSpec = `
openapi: "3.0.3"
info:
  title: T
  version: "1"
paths:
  /api/widgets/:
    post:
      x-timeout: "abc"
      responses:
        "201":
          description: Created
  /api/widgets/{id}/:
    get:
      responses:
        "200":
          content:
            application/json:
              schema:
                type: object
                properties:
                  id:
                    type: integer
`

const untypedSpec = `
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
                  id:
                    type: integer
                  meta: {}
`

func TestNewWithEnv_InvalidTimeoutLegacyMessage(t *testing.T) {
	_, err := NewWithEnv("test", envMap(map[string]string{"OPENAPI_SPEC": writeSpec(t, badTimeoutSpec)}))
	want := `resource "widget" x-timeout "create"="abc" is not a valid positive duration`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestNewWithEnv_InvalidTimeoutManifestNamesService(t *testing.T) {
	specPath := writeSpec(t, badTimeoutSpec)
	manifest := filepath.Join(filepath.Dir(specPath), "m.yaml")
	if err := os.WriteFile(manifest, []byte("version: \"1.0\"\nservices:\n  compute:\n    spec: spec.yaml\n"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	_, err := NewWithEnv("test", envMap(map[string]string{"OPENAPI_MANIFEST": manifest}))
	want := `resource "compute/widget" x-timeout "create"="abc" is not a valid positive duration`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestNewWithEnv_UntypedModeError(t *testing.T) {
	path := writeSpec(t, untypedSpec)
	_, err := NewWithEnv("test", envMap(map[string]string{
		"OPENAPI_SPEC":         path,
		"OPENAPI_UNTYPED_MODE": "error",
	}))
	want := `resource "api_widget" has untyped fields meta and OPENAPI_UNTYPED_MODE=error`
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
	if _, err := NewWithEnv("test", envMap(map[string]string{"OPENAPI_SPEC": path})); err != nil {
		t.Fatalf("json mode must accept untyped fields: %v", err)
	}
}

// --- catalog data source -------------------------------------------------------------------------

func readCatalogDataSource(t *testing.T, p *OpenAPIProvider) []manifestEntry {
	t.Helper()
	ctx := t.Context()
	ds := &ManifestDataSource{entries: p.catalog.entries, prefix: p.prefix}
	var schemaResp datasource.SchemaResponse
	ds.Schema(ctx, datasource.SchemaRequest{}, &schemaResp)
	schemaType := schemaResp.Schema.Type().TerraformType(ctx)
	resp := datasource.ReadResponse{State: tfsdk.State{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(schemaType, nil),
	}}
	ds.Read(ctx, datasource.ReadRequest{}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Read: %v", resp.Diagnostics)
	}
	var state manifestState
	if diags := resp.State.Get(ctx, &state); diags.HasError() {
		t.Fatalf("State.Get: %v", diags)
	}
	return state.Resources
}

func TestManifestDataSource_ListsEveryServiceInOrder(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_MANIFEST": fixture("manifest_two.yaml")})
	entries := readCatalogDataSource(t, p)
	var got []string
	for _, e := range entries {
		got = append(got, e.Service.ValueString()+"|"+e.ResourceType.ValueString()+"|"+e.DatasourceType.ValueString())
	}
	want := "compute|openapi_compute_disk|openapi_compute_disks," +
		"compute|openapi_compute_vm|openapi_compute_vms," +
		"network|openapi_net_vlan|openapi_net_vlans," +
		"network|openapi_net_vm|openapi_net_vms"
	if strings.Join(got, ",") != want {
		t.Errorf("entries = %s, want %s", strings.Join(got, ","), want)
	}
}

func TestManifestDataSource_LegacyServiceIsEmpty(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("legacy.yaml")})
	entries := readCatalogDataSource(t, p)
	if len(entries) != 2 {
		t.Fatalf("got %d entries", len(entries))
	}
	for _, e := range entries {
		if e.Service.IsNull() || e.Service.ValueString() != "" {
			t.Errorf("service = %v, want empty string", e.Service)
		}
		if !strings.HasPrefix(e.ResourceType.ValueString(), "openapi_") || e.ListPath.ValueString() == "" {
			t.Errorf("unexpected entry %+v", e)
		}
	}
}
