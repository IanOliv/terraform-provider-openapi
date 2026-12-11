package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Resource identity acceptance tests (ADR 0008). Every API is an in-process httptest mock.

const keyedToken = "keyed-token-value"

// newKeyedServer starts the mock API of acc_keyed.yaml: teams keyed by a client-assigned slug and
// tokens keyed by a server-assigned integer serial.
func newKeyedServer(t *testing.T) *crudServer {
	t.Helper()
	return newCRUDServer(t, keyedToken, "teams", "tokens").
		withKey("teams", "slug", true).
		withKey("tokens", "serial", false)
}

// teamConfig renders one team.
func teamConfig(providerBlock, resourceType, slug, name string) string {
	return fmt.Sprintf(`
%s

resource %q "t" {
  slug = %q
  name = %q
  size = 3
}
`, providerBlock, resourceType, slug, name)
}

// checkItemPaths fails unless every item request of the mock addressed one of the given keys of
// collection, and at least one did.
func checkItemPaths(s *crudServer, collection string, keys ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		prefix := "/api/v1/" + collection + "/"
		seen := 0
		for _, r := range s.Requests() {
			rest, ok := strings.CutPrefix(r.Path, prefix)
			if !ok || rest == "" {
				continue
			}
			seen++
			matched := false
			for _, k := range keys {
				matched = matched || rest == k+"/"
			}
			if !matched {
				return fmt.Errorf("%s %s does not address any of %v", r.Method, r.Path, keys)
			}
		}
		if seen == 0 {
			return fmt.Errorf("no item request recorded under %s", prefix)
		}
		return nil
	}
}

// checkNoKeyInUpdates fails if an update body carried the identity property.
func checkNoKeyInUpdates(s *crudServer, key string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		updates := 0
		for _, r := range s.Requests() {
			if r.Method != http.MethodPatch {
				continue
			}
			updates++
			if _, ok := r.Body[key]; ok {
				return fmt.Errorf("PATCH %s carried the identity %q: %v", r.Path, key, r.Body)
			}
		}
		if updates == 0 {
			return fmt.Errorf("no update request recorded")
		}
		return nil
	}
}

// keyedLifecycleSteps runs a team keyed by its slug through create, update, refresh with an
// empty plan, import and a slug change that replaces it.
func keyedLifecycleSteps(api *crudServer, providerBlock, resourceType string) []resource.TestStep {
	address := resourceType + ".t"
	created := teamConfig(providerBlock, resourceType, "core", "Core")
	updated := teamConfig(providerBlock, resourceType, "core", "Core team")
	renamed := teamConfig(providerBlock, resourceType, "platform", "Core team")
	return []resource.TestStep{
		{
			Config: created,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(address, "slug", "core"),
				resource.TestCheckResourceAttr(address, "name", "Core"),
				// id is an ordinary computed attribute of the API, not the identity.
				resource.TestCheckResourceAttrSet(address, "id"),
				checkItems(api, "teams", "Core"),
			),
		},
		{
			Config: updated,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(address, "name", "Core team"),
				checkItems(api, "teams", "Core team"),
				checkItemPaths(api, "teams", "core"),
				checkNoKeyInUpdates(api, "slug"),
			),
		},
		{RefreshState: true},
		{Config: updated, PlanOnly: true},
		{
			Config:                               updated,
			ResourceName:                         address,
			ImportState:                          true,
			ImportStateId:                        "core",
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "slug",
		},
		{
			// A new slug is a new resource: Terraform replaces it.
			Config: renamed,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(address, "slug", "platform"),
				checkItems(api, "teams", "Core team"),
				checkItemPaths(api, "teams", "core", "platform"),
				func(*terraform.State) error {
					if n := countPosts(api); n != 2 {
						return fmt.Errorf("got %d creates, want 2 (one replacement)", n)
					}
					if items := api.Items("teams"); len(items) != 1 || items[0]["slug"] != "platform" {
						return fmt.Errorf("teams = %v, want only platform", items)
					}
					return nil
				},
			),
		},
	}
}

// TestAccPrimaryKey_clientAssignedKey manages a resource keyed by a client-chosen slug in
// single-spec mode.
func TestAccPrimaryKey_clientAssignedKey(t *testing.T) {
	api := newKeyedServer(t)
	factories := accFactories(t, map[string]string{
		"OPENAPI_SPEC":  fixture("acc_keyed.yaml"),
		"OPENAPI_URL":   api.URL(),
		"OPENAPI_TOKEN": keyedToken,
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{api: "teams"}),
		Steps:                    keyedLifecycleSteps(api, `provider "openapi" {}`, "openapi_team"),
	})
	assertOwnTrafficOnly(t, "legacy", api, keyedToken, "/api/v1/teams/")
}

// TestAccPrimaryKey_manifestClientAssignedKey is the same lifecycle in manifest mode.
func TestAccPrimaryKey_manifestClientAssignedKey(t *testing.T) {
	api := newKeyedServer(t)
	factories := accFactories(t, map[string]string{
		"OPENAPI_MANIFEST":    writeManifest(t, map[string]string{"keyed": "acc_keyed.yaml"}, nil),
		"OPENAPI_KEYED_URL":   api.URL(),
		"OPENAPI_KEYED_TOKEN": keyedToken,
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{api: "teams"}),
		Steps: keyedLifecycleSteps(api, `provider "openapi" {
  service = "keyed"
}`, "openapi_keyed_team"),
	})
	assertOwnTrafficOnly(t, "keyed", api, keyedToken, "/api/v1/teams/")
}

// TestAccPrimaryKey_serverAssignedRenamedKey manages a resource keyed by an integer the server
// assigns, exposed under its x-tf-field-name as a string.
func TestAccPrimaryKey_serverAssignedRenamedKey(t *testing.T) {
	api := newKeyedServer(t)
	factories := accFactories(t, map[string]string{
		"OPENAPI_SPEC":  fixture("acc_keyed.yaml"),
		"OPENAPI_URL":   api.URL(),
		"OPENAPI_TOKEN": keyedToken,
	})
	config := func(label string) string {
		return fmt.Sprintf(`
provider "openapi" {}

resource "openapi_token" "k" {
  label = %q
}
`, label)
	}
	var number string
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{api: "tokens"}),
		Steps: []resource.TestStep{
			{
				Config: config("ci"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("openapi_token.k", "number", "1"),
					resource.TestCheckResourceAttr("openapi_token.k", "id", "1"),
					resource.TestCheckNoResourceAttr("openapi_token.k", "serial"),
					func(s *terraform.State) error {
						number = s.RootModule().Resources["openapi_token.k"].Primary.Attributes["number"]
						return nil
					},
				),
			},
			{
				Config: config("deploy"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("openapi_token.k", "label", "deploy"),
					resource.TestCheckResourceAttr("openapi_token.k", "number", "1"),
					checkItemPaths(api, "tokens", "1"),
					checkNoKeyInUpdates(api, "serial"),
				),
			},
			{RefreshState: true},
			{Config: config("deploy"), PlanOnly: true},
			{
				Config:       config("deploy"),
				ResourceName: "openapi_token.k",
				ImportState:  true,
				ImportStateIdFunc: func(*terraform.State) (string, error) {
					return number, nil
				},
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "number",
			},
		},
	})
	assertOwnTrafficOnly(t, "legacy", api, keyedToken, "/api/v1/tokens/")
}

// TestAccPrimaryKey_createResponseWithoutUserKey creates a team whose create response omits the
// client-chosen slug: the planned slug becomes the identity and later requests use it.
func TestAccPrimaryKey_createResponseWithoutUserKey(t *testing.T) {
	api := newKeyedServer(t).withoutOnCreate("teams", "slug")
	factories := accFactories(t, map[string]string{
		"OPENAPI_SPEC":  fixture("acc_keyed.yaml"),
		"OPENAPI_URL":   api.URL(),
		"OPENAPI_TOKEN": keyedToken,
	})
	config := teamConfig(`provider "openapi" {}`, "openapi_team", "core", "Core")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{api: "teams"}),
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("openapi_team.t", "slug", "core"),
					func(*terraform.State) error {
						for _, r := range api.Requests() {
							if r.Method == http.MethodPost {
								return nil
							}
						}
						return fmt.Errorf("no create request recorded")
					},
				),
			},
			{Config: config, PlanOnly: true},
			{
				Config: config,
				Check:  checkItemPaths(api, "teams", "core"),
			},
		},
	})
}

// TestAccPrimaryKey_createResponseWithoutServerKey creates a token whose create response omits
// the server-assigned serial: the provider cannot track the object and says so.
func TestAccPrimaryKey_createResponseWithoutServerKey(t *testing.T) {
	api := newKeyedServer(t).withoutOnCreate("tokens", "serial")
	factories := accFactories(t, map[string]string{
		"OPENAPI_SPEC":  fixture("acc_keyed.yaml"),
		"OPENAPI_URL":   api.URL(),
		"OPENAPI_TOKEN": keyedToken,
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		Steps: []resource.TestStep{{
			Config: `
provider "openapi" {}

resource "openapi_token" "k" {
  label = "ci"
}
`,
			ExpectError: regexp.MustCompile(`(?s)Created token Has No Identity.*` + wrappedText(
				`The API created a token at collection path /api/v1/tokens/, but its response `+
					`carries no value for the identity attribute "number"`)),
		}},
	})
	if !t.Skipped() && api.Count("tokens") != 1 {
		t.Errorf("tokens = %d, want the created object", api.Count("tokens"))
	}
}
