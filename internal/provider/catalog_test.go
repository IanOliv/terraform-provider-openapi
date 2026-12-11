package provider

import (
	"strings"
	"testing"

	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

func rs(singular, plural, listPath string) *spec.ResourceSpec {
	return &spec.ResourceSpec{
		SingularName: singular,
		PluralName:   plural,
		ListPath:     listPath,
		ItemPath:     "/api/" + plural + "/{id}/",
	}
}

func entryNames(c *catalog) []string {
	out := make([]string, 0, len(c.entries))
	for _, e := range c.entries {
		out = append(out, e.Service+"|"+e.ResourceTypeName+"|"+e.DataSourceTypeName)
	}
	return out
}

func TestTypeNames(t *testing.T) {
	withList := rs("vm", "vms", "/api/vms/")
	noList := rs("vm", "vms", "")
	cases := []struct {
		name, prefix, servicePrefix string
		spec                        *spec.ResourceSpec
		wantResource, wantData      string
	}{
		{"legacy", "openapi", "", withList, "openapi_vm", "openapi_vms"},
		{"manifest", "openapi", "compute", withList, "openapi_compute_vm", "openapi_compute_vms"},
		{"manifest custom prefix", "acme", "net", withList, "acme_net_vm", "acme_net_vms"},
		{"manifest empty service prefix", "openapi", "", withList, "openapi_vm", "openapi_vms"},
		{"no list path", "openapi", "compute", noList, "openapi_compute_vm", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, d := typeNames(tc.prefix, tc.servicePrefix, tc.spec)
			if r != tc.wantResource || d != tc.wantData {
				t.Errorf("typeNames = (%q, %q), want (%q, %q)", r, d, tc.wantResource, tc.wantData)
			}
		})
	}
}

func TestBuildCatalog_DeterministicOrder(t *testing.T) {
	build := func() *catalog {
		c, err := buildCatalog("openapi", true, []catalogService{
			{Name: "network", Prefix: "net", Specs: []*spec.ResourceSpec{
				rs("vlan", "vlans", "/api/vlans/"), rs("acl", "acls", ""),
			}},
			{Name: "compute", Prefix: "compute", Specs: []*spec.ResourceSpec{
				rs("vm", "vms", "/api/vms/"), rs("disk", "disks", "/api/disks/"),
			}},
		})
		if err != nil {
			t.Fatalf("buildCatalog: %v", err)
		}
		return c
	}
	want := strings.Join([]string{
		"compute|openapi_compute_disk|openapi_compute_disks",
		"compute|openapi_compute_vm|openapi_compute_vms",
		"network|openapi_net_acl|",
		"network|openapi_net_vlan|openapi_net_vlans",
	}, ",")
	for range 20 {
		c := build()
		if got := strings.Join(entryNames(c), ","); got != want {
			t.Fatalf("entries = %s, want %s", got, want)
		}
		if got := strings.Join(c.services, ","); got != "compute,network" {
			t.Fatalf("services = %s", got)
		}
		if !c.manifestMode {
			t.Fatal("expected manifest mode")
		}
	}
}

func TestBuildLegacyCatalog(t *testing.T) {
	c, err := buildLegacyCatalog("openapi", []*spec.ResourceSpec{
		rs("widget", "widgets", "/api/widgets/"), rs("gadget", "gadgets", ""),
	})
	if err != nil {
		t.Fatalf("buildLegacyCatalog: %v", err)
	}
	want := "|openapi_gadget|,|openapi_widget|openapi_widgets"
	if got := strings.Join(entryNames(c), ","); got != want {
		t.Errorf("entries = %s, want %s", got, want)
	}
	if c.manifestMode || c.services != nil {
		t.Errorf("legacy catalog must have no services, got %v", c.services)
	}
}

func TestBuildCatalog_ResourceCollisionAcrossServices(t *testing.T) {
	_, err := buildCatalog("openapi", true, []catalogService{
		{Name: "network", Prefix: "shared", Specs: []*spec.ResourceSpec{rs("vm", "vms", "")}},
		{Name: "compute", Prefix: "shared", Specs: []*spec.ResourceSpec{rs("vm", "vms", "")}},
	})
	if err == nil {
		t.Fatal("expected collision error")
	}
	for _, want := range []string{
		`resource type "openapi_shared_vm"`, "compute/vm", "network/vm",
		"set a distinct `prefix`",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}
}

func TestBuildCatalog_EmptyPrefixCollidesWithOtherService(t *testing.T) {
	// Service "a" with an empty prefix and resource "b_vm" produces openapi_b_vm, as does
	// service "b" with its default prefix and resource "vm".
	_, err := buildCatalog("openapi", true, []catalogService{
		{Name: "a", Prefix: "", Specs: []*spec.ResourceSpec{rs("b_vm", "b_vms", "")}},
		{Name: "b", Prefix: "b", Specs: []*spec.ResourceSpec{rs("vm", "vms", "")}},
	})
	if err == nil || !strings.Contains(err.Error(), "a/b_vm") || !strings.Contains(err.Error(), "b/vm") {
		t.Fatalf("expected collision naming a/b_vm and b/vm, got %v", err)
	}
}

func TestBuildCatalog_DataSourceCollision(t *testing.T) {
	// Distinct singular names, same plural name.
	_, err := buildCatalog("openapi", true, []catalogService{
		{Name: "compute", Prefix: "x", Specs: []*spec.ResourceSpec{rs("person", "people", "/api/person/")}},
		{Name: "network", Prefix: "x", Specs: []*spec.ResourceSpec{rs("people", "people", "/api/people/")}},
	})
	if err == nil {
		t.Fatal("expected collision error")
	}
	for _, want := range []string{`data source type "openapi_x_people"`, "compute/person", "network/people"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}
}

func TestBuildCatalog_CollisionWithinOneService(t *testing.T) {
	_, err := buildCatalog("openapi", true, []catalogService{
		{Name: "compute", Prefix: "compute", Specs: []*spec.ResourceSpec{
			{SingularName: "vm", PluralName: "vms", ItemPath: "/api/vms/{id}/"},
			{SingularName: "vm", PluralName: "vms", ItemPath: "/api/vm/{id}/"},
		}},
	})
	if err == nil {
		t.Fatal("expected collision error")
	}
	for _, want := range []string{"compute/vm (/api/vm/{id}/)", "compute/vm (/api/vms/{id}/)", `service "compute"`} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}
}

func TestBuildLegacyCatalog_Collision(t *testing.T) {
	_, err := buildLegacyCatalog("openapi", []*spec.ResourceSpec{
		{SingularName: "vm", PluralName: "vms", ItemPath: "/api/vms/{id}/"},
		{SingularName: "vm", PluralName: "vms", ItemPath: "/api/vm/{id}/"},
	})
	if err == nil || !strings.Contains(err.Error(), `resource type "openapi_vm"`) ||
		!strings.Contains(err.Error(), "rename one of the conflicting paths") {
		t.Fatalf("expected legacy collision error, got %v", err)
	}
}

func TestBuildCatalog_ClashWithCatalogDataSource(t *testing.T) {
	_, err := buildCatalog("openapi", true, []catalogService{
		{Name: "meta", Prefix: "", Specs: []*spec.ResourceSpec{rs("manifest", "manifest", "/api/manifest/")}},
	})
	if err == nil {
		t.Fatal("expected clash error")
	}
	for _, want := range []string{`"openapi_manifest"`, "meta/manifest", "catalog data source", "`prefix`"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}
}

func TestBuildCatalog_CrossPrefixCollision(t *testing.T) {
	// Service "a" with resource "b_c" and service "a_b" with resource "c" both produce
	// openapi_a_b_c.
	_, err := buildCatalog("openapi", true, []catalogService{
		{Name: "a", Prefix: "a", Specs: []*spec.ResourceSpec{rs("b_c", "b_cs", "")}},
		{Name: "a_b", Prefix: "a_b", Specs: []*spec.ResourceSpec{rs("c", "cs", "")}},
	})
	if err == nil {
		t.Fatal("expected collision error")
	}
	for _, want := range []string{`resource type "openapi_a_b_c"`, "a/b_c", "a_b/c", "`prefix`"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}
}
