package provider

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Multi-spec acceptance tests. Every API is an in-process httptest mock (crudServer); no test
// reads the Django server used by the legacy acceptance tests.

const (
	devToken    = "dev-token-value"
	prodToken   = "prod-token-value"
	legacyToken = "legacy-token-value"
)

// twoServiceManifest writes a manifest with compute (vms) and network (firewalls, prefix net).
func twoServiceManifest(t *testing.T) string {
	t.Helper()
	return writeManifest(t,
		map[string]string{"compute": "acc_compute.yaml", "network": "acc_network.yaml"},
		map[string]string{"network": "net"})
}

// assertOwnTrafficOnly fails unless the mock received at least one request and every request
// carried its own bearer token and targeted one of its own paths.
func assertOwnTrafficOnly(t *testing.T, name string, s *crudServer, token, pathPrefix string) {
	t.Helper()
	if t.Skipped() {
		return
	}
	reqs := s.Requests()
	if len(reqs) == 0 {
		t.Errorf("%s: no request received", name)
	}
	for _, r := range reqs {
		if r.Authorization != "Bearer "+token {
			t.Errorf("%s: %s %s carried a foreign or missing Authorization header", name, r.Method, r.Path)
		}
		if !strings.HasPrefix(r.Path, pathPrefix) {
			t.Errorf("%s: unexpected path %s %s", name, r.Method, r.Path)
		}
	}
}

// assertNoRequests fails if any mock received a request.
func assertNoRequests(t *testing.T, servers map[string]*crudServer) {
	t.Helper()
	for name, s := range servers {
		if n := len(s.Requests()); n != 0 {
			t.Errorf("%s: received %d requests, want 0", name, n)
		}
	}
}

// checkItems verifies the names stored by a mock collection, in id order.
func checkItems(s *crudServer, collection string, names ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		items := s.Items(collection)
		got := make([]string, 0, len(items))
		for _, it := range items {
			name, _ := it["name"].(string)
			got = append(got, name)
		}
		if strings.Join(got, ",") != strings.Join(names, ",") {
			return fmt.Errorf("%s holds %v, want %v", collection, got, names)
		}
		return nil
	}
}

// checkEmpty is a CheckDestroy that verifies every mock collection is empty.
func checkEmpty(servers map[*crudServer]string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var errs []error
		for s, collection := range servers {
			if n := s.Count(collection); n != 0 {
				errs = append(errs, fmt.Errorf("%s still holds %d items", collection, n))
			}
		}
		return errors.Join(errs...)
	}
}

// countPosts returns how many POST (create) requests a mock received.
func countPosts(s *crudServer) int {
	n := 0
	for _, r := range s.Requests() {
		if r.Method == http.MethodPost {
			n++
		}
	}
	return n
}

// --- a. two services, two aliases, cross-service reference -----------------------------------

func twoServiceConfig(vmSize int, firewallName string) string {
	return fmt.Sprintf(`
provider "openapi" {
  alias   = "compute"
  service = "compute"
}

provider "openapi" {
  alias   = "network"
  service = "network"
}

resource "openapi_compute_vm" "web" {
  provider = openapi.compute
  name     = "web"
  size     = %d
}

resource "openapi_net_firewall" "fw" {
  provider = openapi.network
  name     = %q
  vm_id    = openapi_compute_vm.web.id
}
`, vmSize, firewallName)
}

// TestAccManifest_twoServicesCrossReference runs the real provider binary so that, as in
// production, each alias gets its own provider process.
func TestAccManifest_twoServicesCrossReference(t *testing.T) {
	compute := newCRUDServer(t, computeToken, "vms")
	network := newCRUDServer(t, networkToken, "firewalls")
	providers := binaryProviders(t, map[string]string{
		"OPENAPI_MANIFEST":      twoServiceManifest(t),
		"OPENAPI_COMPUTE_URL":   compute.URL(),
		"OPENAPI_COMPUTE_TOKEN": computeToken,
		"OPENAPI_NETWORK_URL":   network.URL(),
		"OPENAPI_NETWORK_TOKEN": networkToken,
		// Global variables must be ignored in manifest mode.
		"OPENAPI_URL":   "http://127.0.0.1:9/global",
		"OPENAPI_TOKEN": globalToken,
	})

	resource.Test(t, resource.TestCase{
		ExternalProviders: providers,
		CheckDestroy:      checkEmpty(map[*crudServer]string{compute: "vms", network: "firewalls"}),
		Steps: []resource.TestStep{
			{
				Config: twoServiceConfig(1, "fw"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("openapi_compute_vm.web", "size", "1"),
					resource.TestCheckResourceAttrPair(
						"openapi_net_firewall.fw", "vm_id", "openapi_compute_vm.web", "id"),
					checkItems(compute, "vms", "web"),
					checkItems(network, "firewalls", "fw"),
				),
			},
			{
				Config: twoServiceConfig(2, "fw-2"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("openapi_compute_vm.web", "size", "2"),
					resource.TestCheckResourceAttr("openapi_net_firewall.fw", "name", "fw-2"),
					resource.TestCheckResourceAttrPair(
						"openapi_net_firewall.fw", "vm_id", "openapi_compute_vm.web", "id"),
					checkItems(network, "firewalls", "fw-2"),
				),
			},
			{
				RefreshState: true,
			},
			{
				Config:             twoServiceConfig(2, "fw-2"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
		},
	})

	assertOwnTrafficOnly(t, "compute", compute, computeToken, "/api/v1/vms/")
	assertOwnTrafficOnly(t, "network", network, networkToken, "/api/v1/firewalls/")
}

// --- b. two aliases of the same service on two servers --------------------------------------

const sameServiceConfig = `
provider "openapi" {
  alias   = "dev"
  service = "compute"
  url     = %q
  token   = %q
}

provider "openapi" {
  alias   = "prod"
  service = "compute"
  url     = %q
  token   = %q
}

resource "openapi_compute_vm" "dev" {
  provider = openapi.dev
  name     = "dev-vm"
}

resource "openapi_compute_vm" "prod" {
  provider = openapi.prod
  name     = "prod-vm"
}
`

// TestAccManifest_sameServiceTwoEnvironments runs the real provider binary: one process per alias.
func TestAccManifest_sameServiceTwoEnvironments(t *testing.T) {
	dev := newCRUDServer(t, devToken, "vms")
	prod := newCRUDServer(t, prodToken, "vms")
	providers := binaryProviders(t, map[string]string{"OPENAPI_MANIFEST": twoServiceManifest(t)})
	config := fmt.Sprintf(sameServiceConfig, dev.URL(), devToken, prod.URL(), prodToken)

	resource.Test(t, resource.TestCase{
		ExternalProviders: providers,
		CheckDestroy:      checkEmpty(map[*crudServer]string{dev: "vms", prod: "vms"}),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					checkItems(dev, "vms", "dev-vm"),
					checkItems(prod, "vms", "prod-vm"),
				),
			},
		},
	})

	assertOwnTrafficOnly(t, "dev", dev, devToken, "/api/v1/vms/")
	assertOwnTrafficOnly(t, "prod", prod, prodToken, "/api/v1/vms/")
}

// TestAccManifest_sharedProcessRefusesSecondAlias shows what happens when several aliases share
// one provider process, as with in-process factories: the second configuration is refused before
// any request instead of silently routing every resource to the last configured server.
func TestAccManifest_sharedProcessRefusesSecondAlias(t *testing.T) {
	dev := newCRUDServer(t, devToken, "vms")
	prod := newCRUDServer(t, prodToken, "vms")
	factories := accFactories(t, map[string]string{"OPENAPI_MANIFEST": twoServiceManifest(t)})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config:      fmt.Sprintf(sameServiceConfig, dev.URL(), devToken, prod.URL(), prodToken),
				ExpectError: regexp.MustCompile(`Provider Process Already Configured`),
			},
		},
	})

	assertNoRequests(t, map[string]*crudServer{"dev": dev, "prod": prod})
}

// --- c. data sources ------------------------------------------------------------------------

func TestAccManifest_dataSources(t *testing.T) {
	compute := newCRUDServer(t, computeToken, "vms")
	factories := accFactories(t, map[string]string{
		"OPENAPI_MANIFEST":      twoServiceManifest(t),
		"OPENAPI_COMPUTE_URL":   compute.URL(),
		"OPENAPI_COMPUTE_TOKEN": computeToken,
	})
	config := `
provider "openapi" {
  service = "compute"
}

resource "openapi_compute_vm" "web" {
  name = "web"
  size = 3
}

data "openapi_compute_vms" "all" {
  depends_on = [openapi_compute_vm.web]
}

data "openapi_manifest" "catalog" {}
`
	const catalog = "data.openapi_manifest.catalog"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{compute: "vms"}),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("data.openapi_compute_vms.all", "items.#", "1"),
					resource.TestCheckResourceAttr("data.openapi_compute_vms.all", "items.0.name", "web"),
					resource.TestCheckResourceAttr("data.openapi_compute_vms.all", "items.0.size", "3"),
					resource.TestCheckResourceAttr(catalog, "resources.#", "2"),
					resource.TestCheckResourceAttr(catalog, "resources.0.service", "compute"),
					resource.TestCheckResourceAttr(catalog, "resources.0.resource_type", "openapi_compute_vm"),
					resource.TestCheckResourceAttr(catalog, "resources.0.datasource_type", "openapi_compute_vms"),
					resource.TestCheckResourceAttr(catalog, "resources.1.service", "network"),
					resource.TestCheckResourceAttr(catalog, "resources.1.resource_type", "openapi_net_firewall"),
					resource.TestCheckResourceAttr(catalog, "resources.1.datasource_type", "openapi_net_firewalls"),
				),
			},
		},
	})

	assertOwnTrafficOnly(t, "compute", compute, computeToken, "/api/v1/vms/")
}

// --- d. import ------------------------------------------------------------------------------

func TestAccManifest_importState(t *testing.T) {
	compute := newCRUDServer(t, computeToken, "vms")
	factories := accFactories(t, map[string]string{
		"OPENAPI_MANIFEST":      twoServiceManifest(t),
		"OPENAPI_COMPUTE_URL":   compute.URL(),
		"OPENAPI_COMPUTE_TOKEN": computeToken,
	})
	config := `
provider "openapi" {
  service = "compute"
}

resource "openapi_compute_vm" "web" {
  name = "web"
  size = 4
}
`
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{compute: "vms"}),
		Steps: []resource.TestStep{
			{Config: config},
			{
				Config:            config,
				ResourceName:      "openapi_compute_vm.web",
				ImportState:       true,
				ImportStateVerify: true,
			},
		},
	})
}

// --- e. resource attached to an alias of another service -----------------------------------

func TestAccManifest_serviceMismatch(t *testing.T) {
	compute := newCRUDServer(t, computeToken, "vms")
	network := newCRUDServer(t, networkToken, "firewalls")
	factories := accFactories(t, map[string]string{
		"OPENAPI_MANIFEST":      twoServiceManifest(t),
		"OPENAPI_COMPUTE_URL":   compute.URL(),
		"OPENAPI_COMPUTE_TOKEN": computeToken,
		"OPENAPI_NETWORK_URL":   network.URL(),
		"OPENAPI_NETWORK_TOKEN": networkToken,
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: `
provider "openapi" {
  alias   = "compute"
  service = "compute"
}

resource "openapi_net_firewall" "fw" {
  provider = openapi.compute
  name     = "fw"
}
`,
				ExpectError: regexp.MustCompile(`(?s)Resource Bound to Another Service.*` +
					`"openapi_net_firewall".*belongs to\s+service\s+"network".*bound to\s+service\s+"compute"`),
			},
		},
	})

	assertNoRequests(t, map[string]*crudServer{"compute": compute, "network": network})
}

// --- f. provider service attribute ----------------------------------------------------------

func TestAccManifest_providerServiceErrors(t *testing.T) {
	compute := newCRUDServer(t, computeToken, "vms")
	factories := accFactories(t, map[string]string{
		"OPENAPI_MANIFEST":    twoServiceManifest(t),
		"OPENAPI_COMPUTE_URL": compute.URL(),
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: `
provider "openapi" {
  service = "storage"
}

resource "openapi_compute_vm" "web" {
  name = "web"
}
`,
				ExpectError: regexp.MustCompile(`(?s)Unknown Service.*Known services:\s+compute,\s+network`),
			},
			{
				Config: `
provider "openapi" {}

resource "openapi_compute_vm" "web" {
  name = "web"
}
`,
				ExpectError: regexp.MustCompile(`(?s)Missing Service.*compute,\s+network`),
			},
		},
	})

	assertNoRequests(t, map[string]*crudServer{"compute": compute})
}

func TestAccManifest_singleServiceDefault(t *testing.T) {
	compute := newCRUDServer(t, computeToken, "vms")
	factories := accFactories(t, map[string]string{
		"OPENAPI_MANIFEST":      writeManifest(t, map[string]string{"compute": "acc_compute.yaml"}, nil),
		"OPENAPI_COMPUTE_URL":   compute.URL(),
		"OPENAPI_COMPUTE_TOKEN": computeToken,
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{compute: "vms"}),
		Steps: []resource.TestStep{
			{
				Config: `
provider "openapi" {}

resource "openapi_compute_vm" "web" {
  name = "web"
}
`,
				Check: checkItems(compute, "vms", "web"),
			},
		},
	})

	assertOwnTrafficOnly(t, "compute", compute, computeToken, "/api/v1/vms/")
}

// --- g. empty service prefix: migration from single-spec mode -------------------------------

func TestAccManifest_emptyPrefixMigration(t *testing.T) {
	api := newCRUDServer(t, legacyToken, "gadgets")
	legacy := accFactories(t, map[string]string{
		"OPENAPI_SPEC":  fixture("acc_legacy.yaml"),
		"OPENAPI_URL":   api.URL(),
		"OPENAPI_TOKEN": legacyToken,
	})
	manifest := accFactories(t, map[string]string{
		"OPENAPI_MANIFEST": writeManifest(t,
			map[string]string{"legacy": "acc_legacy.yaml"}, map[string]string{"legacy": ""}),
		"OPENAPI_LEGACY_URL":   api.URL(),
		"OPENAPI_LEGACY_TOKEN": legacyToken,
	})
	config := `
provider "openapi" {}

resource "openapi_gadget" "g" {
  name = "g1"
  size = 5
}
`
	var postsBeforeMigration int
	resource.Test(t, resource.TestCase{
		CheckDestroy: checkEmpty(map[*crudServer]string{api: "gadgets"}),
		Steps: []resource.TestStep{
			{
				ProtoV6ProviderFactories: legacy,
				Config:                   config,
				Check:                    checkItems(api, "gadgets", "g1"),
			},
			{
				// Same state and configuration, now in manifest mode: the plan is empty.
				ProtoV6ProviderFactories: manifest,
				Config:                   config,
				PlanOnly:                 true,
				PreConfig: func() {
					postsBeforeMigration = countPosts(api)
				},
			},
			{
				ProtoV6ProviderFactories: manifest,
				Config:                   config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("openapi_gadget.g", "size", "5"),
					checkItems(api, "gadgets", "g1"),
					func(*terraform.State) error {
						if n := countPosts(api); n != postsBeforeMigration {
							return fmt.Errorf("manifest mode re-created the resource (%d POSTs)", n)
						}
						return nil
					},
				),
			},
		},
	})
}

// --- h. legacy single-spec mode through the httptest helper ---------------------------------

func TestAccLegacy_httptestCRUD(t *testing.T) {
	api := newCRUDServer(t, legacyToken, "gadgets")
	factories := accFactories(t, map[string]string{
		"OPENAPI_SPEC":  fixture("acc_legacy.yaml"),
		"OPENAPI_URL":   api.URL(),
		"OPENAPI_TOKEN": legacyToken,
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{api: "gadgets"}),
		Steps: []resource.TestStep{
			{
				Config: `
provider "openapi" {}

resource "openapi_gadget" "g" {
  name = "g1"
  size = 1
}

data "openapi_gadgets" "all" {
  depends_on = [openapi_gadget.g]
}

data "openapi_manifest" "catalog" {}
`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrSet("openapi_gadget.g", "id"),
					resource.TestCheckResourceAttr("data.openapi_gadgets.all", "items.#", "1"),
					resource.TestCheckResourceAttr("data.openapi_manifest.catalog", "resources.0.service", ""),
					resource.TestCheckResourceAttr("data.openapi_manifest.catalog", "resources.0.resource_type", "openapi_gadget"),
					checkItems(api, "gadgets", "g1"),
				),
			},
		},
	})

	assertOwnTrafficOnly(t, "legacy", api, legacyToken, "/api/v1/gadgets/")
}

func TestAccLegacy_serviceRejected(t *testing.T) {
	api := newCRUDServer(t, legacyToken, "gadgets")
	factories := accFactories(t, map[string]string{
		"OPENAPI_SPEC": fixture("acc_legacy.yaml"),
		"OPENAPI_URL":  api.URL(),
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{
			{
				Config: `
provider "openapi" {
  service = "compute"
}

resource "openapi_gadget" "g" {
  name = "g1"
}
`,
				ExpectError: regexp.MustCompile(`Service Not Supported Without a Manifest`),
			},
		},
	})

	assertNoRequests(t, map[string]*crudServer{"legacy": api})
}

// --- i. API error bodies never leak secrets -------------------------------------------------

func TestAccManifest_apiErrorRedacted(t *testing.T) {
	compute := newCRUDServer(t, computeToken, "vms")
	compute.failWith(http.StatusBadRequest,
		`{"detail": "token `+computeToken+` rejected", "password": "hunter2-secret"}`)
	factories := accFactories(t, map[string]string{
		"OPENAPI_MANIFEST":      writeManifest(t, map[string]string{"compute": "acc_compute.yaml"}, nil),
		"OPENAPI_COMPUTE_URL":   compute.URL(),
		"OPENAPI_COMPUTE_TOKEN": computeToken,
	})
	var checked bool
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		// ErrorCheck sees the full Terraform error, so it can assert what must be absent.
		ErrorCheck: func(err error) error {
			checked = true
			msg := err.Error()
			for _, secret := range []string{computeToken, "hunter2-secret"} {
				if strings.Contains(msg, secret) {
					return errors.New("terraform error leaks a secret")
				}
			}
			if !regexp.MustCompile(`(?s)HTTP 400.*REDACTED`).MatchString(msg) {
				return fmt.Errorf("unexpected error: %w", err)
			}
			return nil
		},
		Steps: []resource.TestStep{
			{
				Config: `
provider "openapi" {}

resource "openapi_compute_vm" "web" {
  name = "web"
}
`,
			},
		},
	})

	if t.Skipped() {
		return
	}
	if !checked {
		t.Error("expected the create to fail with an API error")
	}
	if countPosts(compute) == 0 {
		t.Error("expected the create request to reach the mock API")
	}
}

// TestAccManifest_prefixMigrationRemovedImport documents the migration to a non-empty service
// prefix. Terraform cannot move state across resource types for this provider (no `moved`
// support across types, and `terraform state mv` requires matching types), and a manifest-mode
// provider has no schema for the old type, so the old address is forgotten while still in
// single-spec mode, then imported under the new name in manifest mode.
func TestAccManifest_prefixMigrationRemovedImport(t *testing.T) {
	api := newCRUDServer(t, legacyToken, "gadgets")
	legacy := accFactories(t, map[string]string{
		"OPENAPI_SPEC":  fixture("acc_legacy.yaml"),
		"OPENAPI_URL":   api.URL(),
		"OPENAPI_TOKEN": legacyToken,
	})
	manifest := accFactories(t, map[string]string{
		"OPENAPI_MANIFEST":     writeManifest(t, map[string]string{"legacy": "acc_legacy.yaml"}, nil),
		"OPENAPI_LEGACY_URL":   api.URL(),
		"OPENAPI_LEGACY_TOKEN": legacyToken,
	})
	resource.Test(t, resource.TestCase{
		CheckDestroy: checkEmpty(map[*crudServer]string{api: "gadgets"}),
		Steps: []resource.TestStep{
			{
				ProtoV6ProviderFactories: legacy,
				Config: `
provider "openapi" {}

resource "openapi_gadget" "g" {
  name = "g1"
}
`,
			},
			{
				// Single-spec mode: forget the old address without deleting the API object.
				ProtoV6ProviderFactories: legacy,
				Config: `
provider "openapi" {}

removed {
  from = openapi_gadget.g

  lifecycle {
    destroy = false
  }
}
`,
				Check: checkItems(api, "gadgets", "g1"),
			},
			{
				// Manifest mode: adopt the object under its prefixed type name.
				ProtoV6ProviderFactories: manifest,
				Config: `
provider "openapi" {}

import {
  to = openapi_legacy_gadget.g
  id = "1"
}

resource "openapi_legacy_gadget" "g" {
  name = "g1"
}
`,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("openapi_legacy_gadget.g", "id", "1"),
					checkItems(api, "gadgets", "g1"),
				),
			},
		},
	})

	if !t.Skipped() && countPosts(api) != 1 {
		t.Errorf("POST count = %d, want 1: the object must never be re-created",
			countPosts(api))
	}
}
