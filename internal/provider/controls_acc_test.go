package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Discovery-control acceptance tests (ADR 0013). Every API is an in-process httptest mock.

const edgeToken = "edge-token-value"

// cdnConfig renders one renamed resource using the renamed attributes.
func cdnConfig(providerBlock, resourceType, label, origin string, ttl int) string {
	return fmt.Sprintf(`
%s

resource %q "c" {
  label  = %q
  origin = %q
  settings = {
    ttl_seconds = %d
  }
}
`, providerBlock, resourceType, label, origin, ttl)
}

// checkWireNames verifies that every create and update body the mock received used the OAS
// property names, never the Terraform attribute names, and that at least one of each was sent.
func checkWireNames(s *crudServer) resource.TestCheckFunc {
	return func(*terraform.State) error {
		seen := map[string]bool{}
		for _, r := range s.Requests() {
			if r.Method != http.MethodPost && r.Method != http.MethodPatch {
				continue
			}
			seen[r.Method] = true
			if err := checkBodyKeys(r, r.Body, []string{"displayName", "originHost", "settings"},
				[]string{"label", "origin", "display_name", "origin_host"}); err != nil {
				return err
			}
			settings, ok := r.Body["settings"].(map[string]any)
			if !ok {
				return fmt.Errorf("%s %s: settings is not an object: %v", r.Method, r.Path, r.Body)
			}
			if err := checkBodyKeys(r, settings, []string{"cacheTTL"},
				[]string{"ttl_seconds", "cache_ttl"}); err != nil {
				return err
			}
		}
		if !seen[http.MethodPost] {
			return fmt.Errorf("no create request recorded")
		}
		return nil
	}
}

// checkBodyKeys fails unless body holds every key of want and no key of forbidden.
func checkBodyKeys(r recordedRequest, body map[string]any, want, forbidden []string) error {
	for _, k := range want {
		if _, ok := body[k]; !ok {
			return fmt.Errorf("%s %s: body keys %v lack OAS name %q", r.Method, r.Path, keysOf(body), k)
		}
	}
	for _, k := range forbidden {
		if _, ok := body[k]; ok {
			return fmt.Errorf("%s %s: body carries Terraform name %q", r.Method, r.Path, k)
		}
	}
	return nil
}

// keysOf returns the sorted keys of m.
func keysOf(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// checkStored verifies the item the mock stored under the OAS property names.
func checkStored(s *crudServer, displayName string, ttl int) resource.TestCheckFunc {
	return func(*terraform.State) error {
		items := s.Items("cdns")
		if len(items) != 1 {
			return fmt.Errorf("cdns holds %d items, want 1", len(items))
		}
		if got := items[0]["displayName"]; got != displayName {
			return fmt.Errorf("stored displayName = %v, want %q", got, displayName)
		}
		settings, ok := items[0]["settings"].(map[string]any)
		if !ok {
			return fmt.Errorf("stored settings = %v, want an object", items[0]["settings"])
		}
		if got, ok := settings["cacheTTL"].(float64); !ok || int(got) != ttl {
			return fmt.Errorf("stored settings.cacheTTL = %v, want %d", settings["cacheTTL"], ttl)
		}
		return nil
	}
}

// renamedLifecycleSteps runs create, update, an empty refresh plan and import for one renamed
// resource type.
func renamedLifecycleSteps(api *crudServer, providerBlock, resourceType string) []resource.TestStep {
	address := resourceType + ".c"
	created := cdnConfig(providerBlock, resourceType, "edge-1", "origin.example.test", 60)
	updated := cdnConfig(providerBlock, resourceType, "edge-2", "origin.example.test", 120)
	return []resource.TestStep{
		{
			Config: created,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttrSet(address, "id"),
				resource.TestCheckResourceAttr(address, "label", "edge-1"),
				resource.TestCheckResourceAttr(address, "origin", "origin.example.test"),
				resource.TestCheckResourceAttr(address, "settings.ttl_seconds", "60"),
				resource.TestCheckNoResourceAttr(address, "display_name"),
				checkStored(api, "edge-1", 60),
				checkWireNames(api),
			),
		},
		{
			Config: updated,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(address, "label", "edge-2"),
				resource.TestCheckResourceAttr(address, "settings.ttl_seconds", "120"),
				checkStored(api, "edge-2", 120),
				checkWireNames(api),
				func(*terraform.State) error {
					for _, r := range api.Requests() {
						if r.Method == http.MethodPatch {
							return nil
						}
					}
					return fmt.Errorf("no update request recorded")
				},
			),
		},
		{
			// Refresh, then plan: the renamed attributes round-trip with no diff.
			RefreshState: true,
		},
		{
			Config:   updated,
			PlanOnly: true,
		},
		{
			Config:            updated,
			ResourceName:      address,
			ImportState:       true,
			ImportStateVerify: true,
		},
	}
}

// TestAccDiscoveryControls_legacyRenamedResource runs a resource renamed by x-tf-name, with
// attributes renamed by x-tf-field-name, through create, update, refresh, import and destroy in
// single-spec mode.
func TestAccDiscoveryControls_legacyRenamedResource(t *testing.T) {
	api := newCRUDServer(t, legacyToken, "cdns", "secrets")
	factories := accFactories(t, map[string]string{
		"OPENAPI_SPEC":  fixture("acc_controls.yaml"),
		"OPENAPI_URL":   api.URL(),
		"OPENAPI_TOKEN": legacyToken,
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{api: "cdns"}),
		Steps: renamedLifecycleSteps(api, `provider "openapi" {}`,
			"openapi_content_delivery_network"),
	})
	assertOwnTrafficOnly(t, "legacy", api, legacyToken, "/api/v1/cdns/")
}

// TestAccDiscoveryControls_manifestRenamedResource is the same lifecycle in manifest mode, where
// the service prefix still applies to the x-tf-name.
func TestAccDiscoveryControls_manifestRenamedResource(t *testing.T) {
	api := newCRUDServer(t, edgeToken, "cdns", "secrets")
	factories := accFactories(t, map[string]string{
		"OPENAPI_MANIFEST":   writeManifest(t, map[string]string{"edge": "acc_controls.yaml"}, nil),
		"OPENAPI_EDGE_URL":   api.URL(),
		"OPENAPI_EDGE_TOKEN": edgeToken,
	})
	steps := renamedLifecycleSteps(api, `provider "openapi" {
  service = "edge"
}`, "openapi_edge_content_delivery_network")
	steps = append(steps, resource.TestStep{
		Config: cdnConfig(`provider "openapi" {
  service = "edge"
}`, "openapi_edge_content_delivery_network", "edge-2", "origin.example.test", 120) + `
data "openapi_edge_content_delivery_networks" "all" {
  depends_on = [openapi_edge_content_delivery_network.c]
}

data "openapi_manifest" "catalog" {}
`,
		Check: resource.ComposeTestCheckFunc(
			resource.TestCheckResourceAttr("data.openapi_manifest.catalog", "resources.#", "1"),
			resource.TestCheckResourceAttr("data.openapi_manifest.catalog", "resources.0.resource_type",
				"openapi_edge_content_delivery_network"),
			resource.TestCheckResourceAttr("data.openapi_manifest.catalog", "resources.0.datasource_type",
				"openapi_edge_content_delivery_networks"),
			resource.TestCheckResourceAttr("data.openapi_edge_content_delivery_networks.all", "items.#", "1"),
			resource.TestCheckResourceAttr("data.openapi_edge_content_delivery_networks.all",
				"items.0.label", "edge-2"),
			resource.TestCheckResourceAttr("data.openapi_edge_content_delivery_networks.all",
				"items.0.settings.ttl_seconds", "120"),
		),
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{api: "cdns"}),
		Steps:                    steps,
	})
	assertOwnTrafficOnly(t, "edge", api, edgeToken, "/api/v1/cdns/")
}

// TestAccDiscoveryControls_excludedTypesUnknown checks that Terraform rejects the resource and
// data source types of an excluded resource, and of the path-derived name of a renamed one,
// before any request.
func TestAccDiscoveryControls_excludedTypesUnknown(t *testing.T) {
	legacy := newCRUDServer(t, legacyToken, "cdns", "secrets")
	edge := newCRUDServer(t, edgeToken, "cdns", "secrets")
	legacyFactories := accFactories(t, map[string]string{
		"OPENAPI_SPEC": fixture("acc_controls.yaml"),
		"OPENAPI_URL":  legacy.URL(),
	})
	manifestFactories := accFactories(t, map[string]string{
		"OPENAPI_MANIFEST": writeManifest(t, map[string]string{"edge": "acc_controls.yaml"}, nil),
		"OPENAPI_EDGE_URL": edge.URL(),
	})
	for _, tc := range []struct {
		name   string
		mode   string
		config string
		want   string
	}{
		{"legacy resource", "legacy", `
provider "openapi" {}

resource "openapi_secret" "s" {
  label = "x"
}
`, `resource\s+type\s+"openapi_secret"`},
		{"legacy data source", "legacy", `
provider "openapi" {}

data "openapi_secrets" "all" {}
`, `data\s+source\s+"openapi_secrets"`},
		{"legacy path-derived name", "legacy", `
provider "openapi" {}

resource "openapi_cdn" "c" {
  label = "x"
}
`, `resource\s+type\s+"openapi_cdn"`},
		{"manifest resource", "manifest", `
provider "openapi" {
  service = "edge"
}

resource "openapi_edge_secret" "s" {
  label = "x"
}
`, `resource\s+type\s+"openapi_edge_secret"`},
		{"manifest data source", "manifest", `
provider "openapi" {
  service = "edge"
}

data "openapi_edge_secrets" "all" {}
`, `data\s+source\s+"openapi_edge_secrets"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			factories := legacyFactories
			if tc.mode == "manifest" {
				factories = manifestFactories
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories,
				Steps: []resource.TestStep{{
					Config:      tc.config,
					ExpectError: regexp.MustCompile(`does not support\s+` + tc.want),
				}},
			})
		})
	}
	assertNoRequests(t, map[string]*crudServer{"legacy": legacy, "edge": edge})
}

// TestAccDiscoveryControls_crossServiceNameCollision starts the real provider binary with a
// manifest where x-tf-name makes two services produce the same resource type. The provider must
// refuse to start, so Terraform fails before any request.
func TestAccDiscoveryControls_crossServiceNameCollision(t *testing.T) {
	compute := newCRUDServer(t, computeToken, "vms")
	machines := newCRUDServer(t, edgeToken, "machines")
	manifest := writeManifest(t,
		map[string]string{"compute": "acc_compute.yaml", "machines": "acc_rename_vm.yaml"},
		map[string]string{"compute": "", "machines": ""})
	env := map[string]string{
		"OPENAPI_MANIFEST":     manifest,
		"OPENAPI_COMPUTE_URL":  compute.URL(),
		"OPENAPI_MACHINES_URL": machines.URL(),
	}

	// The error-returning constructor names both owners and the remedies.
	_, err := NewWithEnv("test", envMap(env))
	if err == nil {
		t.Fatal("expected a startup collision error")
	}
	for _, want := range []string{
		`resource type "openapi_vm" is produced by both compute/vm (/api/v1/vms/{id}/) and ` +
			`machines/vm (/api/v1/machines/{id}/)`,
		"`prefix`", "`x-tf-name`",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not contain %q", err.Error(), want)
		}
	}

	// The provider binary prints that error and exits at startup, so Terraform cannot load its
	// schema. Terraform does not relay the plugin's stderr; the message itself is asserted above
	// on the same environment.
	providers := binaryProviders(t, env)
	resource.Test(t, resource.TestCase{
		ExternalProviders: providers,
		Steps: []resource.TestStep{{
			Config: `
provider "openapi" {
  service = "compute"
}

resource "openapi_vm" "v" {
  provider = openapi
  name     = "v"
}
`,
			ExpectError: regexp.MustCompile(`Failed to load plugin schemas`),
		}},
	})
	assertNoRequests(t, map[string]*crudServer{"compute": compute, "machines": machines})
}
