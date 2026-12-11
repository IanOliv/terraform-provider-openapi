package provider

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Combined Dikhan parity acceptance test (issue #6, phase 7): the features of phases 2 to 6 work
// together in manifest mode, with two services in one state.
//
// Service store (acc_parity_store.yaml): a resource renamed by x-tf-name with an attribute renamed
// by x-tf-field-name and identified by x-primary-key, an excluded resource, an API key header
// credential and a declared header. Service ci (acc_parity_ci.yaml): a nested resource below a
// parent with a composite x-primary-key format, HTTP basic, and an x-immutable property with
// x-tf-on-change: error. A ci project references the server-assigned id of a store bucket. One
// variable is selected from the list data source with an HCL filter, the supported alternative to
// a single-instance data source (ADR 0017).

const (
	parityStoreKey = "store-key-value"
	parityTenant   = "tenant-a-value"
	parityCIUser   = "ci-user"
	parityCIPass   = "ci-pass-value"

	parityBucket   = "openapi_store_storage_bucket.b"
	parityProject  = "openapi_ci_project.p"
	parityVariable = "openapi_ci_project_variable.v"
	parityCatalog  = "data.openapi_manifest.catalog"
)

// basicValue returns the base64 form of an HTTP basic pair, as sent after "Basic ".
func basicValue(user, password string) string {
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + password))
}

// parityManifest writes the manifest of the two services.
func parityManifest(t *testing.T) string {
	t.Helper()
	return writeManifest(t,
		map[string]string{"ci": "acc_parity_ci.yaml", "store": "acc_parity_store.yaml"}, nil)
}

// TestParityFixture_TypeNames checks the type names of the combined test without Terraform: the
// x-tf-name of the store bucket under the service prefix, the nested ci variable, no type for the
// excluded audits, and the deterministic order (service, then singular name).
func TestParityFixture_TypeNames(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_MANIFEST": parityManifest(t)})
	resources, dataSources := registeredNames(t, p)
	wantResources := []string{"openapi_ci_project", "openapi_ci_project_variable",
		"openapi_store_storage_bucket"}
	if !slices.Equal(resources, wantResources) {
		t.Errorf("resources = %v, want %v", resources, wantResources)
	}
	wantDataSources := []string{"openapi_manifest", "openapi_ci_projects", "openapi_ci_project_variables",
		"openapi_store_storage_buckets"}
	if !slices.Equal(dataSources, wantDataSources) {
		t.Errorf("data sources = %v, want %v", dataSources, wantDataSources)
	}
	for _, name := range append(resources, dataSources...) {
		if strings.Contains(name, "audit") || strings.Contains(name, "openapi_store_bucket") {
			t.Errorf("unexpected type %s", name)
		}
	}
}

// parityConfig renders both services in one configuration, plus a list data source filtered in
// HCL into a root output.
func parityConfig(label, value, scope string) string {
	return parityResources(label, value, scope) + `
# One instance from the list data source, filtered in HCL (no <resource>_instance data source).
data "openapi_ci_project_variables" "all" {
  provider   = openapi.ci
  project    = openapi_ci_project.p.id
  depends_on = [openapi_ci_project_variable.v]
}

output "app_mode" {
  value = one([for v in data.openapi_ci_project_variables.all.items : v.value if v.key == "APP_MODE"])
}
`
}

// parityResources renders the providers, resources and catalog data source without the root
// output, which plugin-testing import steps cannot read back. It declares required_providers itself
// because plugin-testing does not add it to import steps run with external providers.
func parityResources(label, value, scope string) string {
	return fmt.Sprintf(`
terraform {
  required_providers {
    openapi = {
      source  = %[6]q
      version = "0.0.1"
    }
  }
}

provider "openapi" {
  alias   = "store"
  service = "store"
  headers = { "X-Tenant" = %[4]q }
}

provider "openapi" {
  alias       = "ci"
  service     = "ci"
  credentials = { auth = %[5]q }
}

resource "openapi_store_storage_bucket" "b" {
  provider = openapi.store
  slug     = "assets"
  label    = %[1]q
}

resource "openapi_ci_project" "p" {
  provider  = openapi.ci
  name      = "build"
  bucket_id = openapi_store_storage_bucket.b.id
}

resource "openapi_ci_project_variable" "v" {
  provider = openapi.ci
  project  = openapi_ci_project.p.id
  key      = "APP_MODE"
  value    = %[2]q
  scope    = %[3]q
}

data "openapi_manifest" "catalog" {
  provider = openapi.store
}
`, label, value, scope, parityTenant, parityCIUser+":"+parityCIPass, providerSource)
}

// checkStoredBucket verifies the wire names of the stored bucket: the API keeps displayName.
func checkStoredBucket(s *crudServer, displayName string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		items := s.Items("buckets")
		if len(items) != 1 {
			return fmt.Errorf("the store holds %d buckets, want 1", len(items))
		}
		if items[0]["slug"] != "assets" || items[0]["displayName"] != displayName {
			return fmt.Errorf("stored bucket = %v, want slug assets and displayName %q", items[0], displayName)
		}
		if _, ok := items[0]["label"]; ok {
			return errors.New("the Terraform attribute name label reached the API")
		}
		return nil
	}
}

// checkStoredVariable verifies the variable stored below project 1.
func checkStoredVariable(s *crudServer, value, scope string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		items := s.Items("projects/1/variables")
		if len(items) != 1 || items[0]["key"] != "APP_MODE" || items[0]["value"] != value ||
			items[0]["scope"] != scope {
			return fmt.Errorf("stored variables = %v, want APP_MODE=%s in scope %s", items, value, scope)
		}
		return nil
	}
}

// TestAccParity_twoServicesCombined runs the real provider binary, one process per alias, through
// create, an empty plan, update, import of the nested resource with its composite ID, a rejected
// change of an x-tf-on-change: error attribute with no write request, and destroy. Each mock must
// see only its own credentials, headers and paths.
func TestAccParity_twoServicesCombined(t *testing.T) {
	basic := "Basic " + basicValue(parityCIUser, parityCIPass)
	store := newCRUDServer(t, "", "buckets", "audits").
		withKey("buckets", "slug", true).
		withHook(requireAll(func(r *http.Request) bool {
			return r.Header.Get("X-API-Key") == parityStoreKey && r.Header.Get("X-Tenant") == parityTenant
		}))
	ci := newCRUDServer(t, "", "projects", "variables").
		withKey("variables", "key", true).
		withHook(requireAll(func(r *http.Request) bool {
			return r.Header.Get("Authorization") == basic
		}))
	providers := binaryProviders(t, map[string]string{
		"OPENAPI_MANIFEST":              parityManifest(t),
		"OPENAPI_STORE_URL":             store.URL(),
		"OPENAPI_CI_URL":                ci.URL(),
		"OPENAPI_STORE_CREDENTIAL_AUTH": parityStoreKey,
		// Global variables must be ignored in manifest mode.
		"OPENAPI_CREDENTIAL_AUTH": "global-auth",
		"OPENAPI_HEADER_X_TENANT": "global-tenant",
		"OPENAPI_TOKEN":           "global-token",
	})

	created := parityConfig("Assets", "dev", "build")
	updated := parityConfig("Assets 2", "prod", "build")
	importConfig := parityResources("Assets 2", "prod", "build")
	writesBefore := 0
	snapshot := func() { writesBefore = writeCount(store) + writeCount(ci) }
	assertNoWrites := func() {
		if n := writeCount(store) + writeCount(ci) - writesBefore; n != 0 {
			t.Errorf("the rejected plan sent %d write requests, want 0", n)
		}
	}

	resource.Test(t, resource.TestCase{
		ExternalProviders: providers,
		CheckDestroy: resource.ComposeTestCheckFunc(
			checkEmpty(map[*crudServer]string{store: "buckets", ci: "projects"}),
			func(*terraform.State) error {
				if n := ci.Count("projects/1/variables"); n != 0 {
					return fmt.Errorf("project 1 still holds %d variables", n)
				}
				return nil
			},
		),
		Steps: []resource.TestStep{
			{
				Config: created,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(parityBucket, "slug", "assets"),
					resource.TestCheckResourceAttr(parityBucket, "label", "Assets"),
					resource.TestCheckResourceAttrSet(parityBucket, "id"),
					resource.TestCheckNoResourceAttr(parityBucket, "display_name"),
					resource.TestCheckResourceAttrPair(parityProject, "bucket_id", parityBucket, "id"),
					resource.TestCheckResourceAttrPair(parityVariable, "project", parityProject, "id"),
					resource.TestCheckResourceAttr(parityVariable, "scope", "build"),
					checkStoredBucket(store, "Assets"),
					checkStoredVariable(ci, "dev", "build"),
					resource.TestCheckOutput("app_mode", "dev"),
					checkRequested(store, http.MethodPost, "/api/v1/buckets/"),
					checkRequested(ci, http.MethodPost, "/api/v1/projects/1/variables/"),
					checkNoParentInBodies(ci, "project"),
					// The catalog lists the three types in order; the excluded audits are absent.
					resource.TestCheckResourceAttr(parityCatalog, "resources.#", "3"),
					resource.TestCheckResourceAttr(parityCatalog, "resources.0.service", "ci"),
					resource.TestCheckResourceAttr(parityCatalog, "resources.0.resource_type", "openapi_ci_project"),
					resource.TestCheckResourceAttr(parityCatalog, "resources.1.service", "ci"),
					resource.TestCheckResourceAttr(parityCatalog, "resources.1.resource_type",
						"openapi_ci_project_variable"),
					resource.TestCheckResourceAttr(parityCatalog, "resources.1.datasource_type",
						"openapi_ci_project_variables"),
					resource.TestCheckResourceAttr(parityCatalog, "resources.2.service", "store"),
					resource.TestCheckResourceAttr(parityCatalog, "resources.2.resource_type",
						"openapi_store_storage_bucket"),
					resource.TestCheckResourceAttr(parityCatalog, "resources.2.datasource_type",
						"openapi_store_storage_buckets"),
				),
			},
			{
				// Refresh and plan: nothing changes.
				Config:   created,
				PlanOnly: true,
			},
			{
				Config: updated,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(parityBucket, "label", "Assets 2"),
					resource.TestCheckResourceAttr(parityVariable, "value", "prod"),
					resource.TestCheckResourceAttrPair(parityProject, "bucket_id", parityBucket, "id"),
					checkStoredBucket(store, "Assets 2"),
					checkStoredVariable(ci, "prod", "build"),
					resource.TestCheckOutput("app_mode", "prod"),
					checkRequested(store, http.MethodGet, "/api/v1/buckets/assets/"),
					checkRequested(store, http.MethodPatch, "/api/v1/buckets/assets/"),
					checkRequested(ci, http.MethodPatch, "/api/v1/projects/1/variables/APP_MODE/"),
					checkNoParentInBodies(ci, "project"),
				),
			},
			{
				// Composite import ID of the nested resource: "{project}:{key}".
				Config:                               importConfig,
				ResourceName:                         parityVariable,
				ImportState:                          true,
				ImportStateId:                        "1:APP_MODE",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "key",
			},
			{
				// Import of the store bucket by its x-primary-key value.
				Config:                               importConfig,
				ResourceName:                         parityBucket,
				ImportState:                          true,
				ImportStateId:                        "assets",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "slug",
			},
			{
				// A change of the x-tf-on-change: error attribute fails at plan time.
				PreConfig: snapshot,
				Config:    parityConfig("Assets 2", "prod", "deploy"),
				ExpectError: regexp.MustCompile(`(?s)Immutable Attribute Cannot Change.*` +
					`does\s+not\s+allow\s+changing\s+scope.*terraform\s+apply\s+-replace=<resource\s+address>`),
			},
			{
				// No write request was sent; the previous configuration still plans nothing.
				PreConfig: assertNoWrites,
				Config:    updated,
				PlanOnly:  true,
			},
		},
	})
	if t.Skipped() {
		return
	}

	assertPathsMatch(t, store, `/api/v1/buckets/`, `/api/v1/buckets/assets/`)
	assertPathsMatch(t, ci,
		`/api/v1/projects/`,
		`/api/v1/projects/1/`,
		`/api/v1/projects/1/variables/`,
		`/api/v1/projects/1/variables/APP_MODE/`)
	foreign := []string{"global-", parityCIPass, basicValue(parityCIUser, parityCIPass)}
	// The binary is built without a version, so its User-Agent ends in "dev".
	assertEveryWithAgent(t, store, userAgentPrefix+"dev", crudMethods, func(r recordedRequest) error {
		if r.Header.Get("X-API-Key") != parityStoreKey || r.Header.Get("X-Tenant") != parityTenant {
			return errors.New("missing store credential or header")
		}
		text := fmt.Sprint(r.Header, r.RawQuery)
		for _, v := range foreign {
			if strings.Contains(text, v) {
				return errors.New("a ci or global value reached the store")
			}
		}
		return noOtherCredentials(r, "apikey")
	})
	foreign = []string{"global-", parityStoreKey, parityTenant}
	assertEveryWithAgent(t, ci, userAgentPrefix+"dev", crudMethods, func(r recordedRequest) error {
		if r.Authorization != basic {
			return errors.New("missing ci basic credential")
		}
		if r.Header.Get("X-Tenant") != "" {
			return errors.New("the store header reached ci")
		}
		text := fmt.Sprint(r.Header, r.RawQuery)
		for _, v := range foreign {
			if strings.Contains(text, v) {
				return errors.New("a store or global value reached ci")
			}
		}
		return noOtherCredentials(r, "authorization")
	})
}
