package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Nested resource acceptance tests (ADR 0014). Every API is an in-process httptest mock whose
// nested collections refuse to delete a parent that still has children, so a destroy in the
// wrong order fails.

const nestedToken = "nested-token-value"

// newNestedServer starts the mock API of acc_nested.yaml.
func newNestedServer(t *testing.T) *crudServer {
	t.Helper()
	return newCRUDServer(t, nestedToken, "projects", "variables", "environments", "secrets").
		withKey("variables", "key", true).
		withParentField("environments", "project")
}

// checkRequested fails unless the mock received a request with this method and wire path.
func checkRequested(s *crudServer, method, rawPath string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		for _, r := range s.Requests() {
			if r.Method == method && r.RawPath == rawPath {
				return nil
			}
		}
		var seen []string
		for _, r := range s.Requests() {
			seen = append(seen, r.Method+" "+r.RawPath)
		}
		return fmt.Errorf("no %s %s among %v", method, rawPath, seen)
	}
}

// assertPathsMatch fails if any request of the mock used a wire path outside allowed.
func assertPathsMatch(t *testing.T, s *crudServer, allowed ...string) {
	t.Helper()
	if t.Skipped() {
		return
	}
	re := regexp.MustCompile(`^(` + strings.Join(allowed, "|") + `)$`)
	for _, r := range s.Requests() {
		if !re.MatchString(r.RawPath) {
			t.Errorf("unexpected request %s %s", r.Method, r.RawPath)
		}
	}
}

// checkNoParentInBodies fails if a create or update body carried a parent attribute.
func checkNoParentInBodies(s *crudServer, keys ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		for _, r := range s.Requests() {
			for _, k := range keys {
				if _, ok := r.Body[k]; ok {
					return fmt.Errorf("%s %s carried the parent value %q: %v", r.Method, r.Path, k, r.Body)
				}
			}
		}
		return nil
	}
}

// wrappedText turns plain text into a pattern that matches it across Terraform's line wrapping.
func wrappedText(text string) string {
	return strings.Join(strings.Fields(regexp.QuoteMeta(text)), `\s+`)
}

// stateAttr returns an attribute of a resource from the state.
func stateAttr(s *terraform.State, address, name string) string {
	rs, ok := s.RootModule().Resources[address]
	if !ok {
		return ""
	}
	return rs.Primary.Attributes[name]
}

// oneLevelConfig renders a project with two variables, an environment and a variables data
// source, using the type names of prefix (openapi or openapi_<service>).
func oneLevelConfig(providerBlock, prefix, modeValue string) string {
	return fmt.Sprintf(`
%[1]s

resource "%[2]s_project" "p" {
  name = "alpha"
}

resource "%[2]s_project_variable" "mode" {
  project = %[2]s_project.p.id
  key     = "APP:MODE"
  value   = %[3]q
}

resource "%[2]s_project_variable" "log" {
  project = %[2]s_project.p.id
  key     = "LOG LEVEL"
  value   = "info"
}

resource "%[2]s_project_environment" "e" {
  project = %[2]s_project.p.id
  name    = "staging"
}

data "%[2]s_project_variables" "all" {
  project    = %[2]s_project.p.id
  depends_on = [%[2]s_project_variable.mode, %[2]s_project_variable.log]
}
`, providerBlock, prefix, modeValue)
}

// oneLevelSteps runs the one-level configuration through create, update, refresh with an empty
// plan, import with the composite and the default import ID formats, and destroy.
func oneLevelSteps(api *crudServer, providerBlock, prefix string) []resource.TestStep {
	created := oneLevelConfig(providerBlock, prefix, "dev")
	updated := oneLevelConfig(providerBlock, prefix, "prod")
	mode := prefix + "_project_variable.mode"
	env := prefix + "_project_environment.e"
	list := "data." + prefix + "_project_variables.all"
	return []resource.TestStep{
		{
			Config: created,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(prefix+"_project.p", "id", "1"),
				resource.TestCheckResourceAttr(mode, "project", "1"),
				resource.TestCheckResourceAttr(mode, "key", "APP:MODE"),
				resource.TestCheckResourceAttr(mode, "value", "dev"),
				resource.TestCheckResourceAttr(env, "project", "1"),
				resource.TestCheckResourceAttrSet(env, "id"),
				resource.TestCheckResourceAttr(list, "project", "1"),
				resource.TestCheckResourceAttr(list, "items.#", "2"),
				resource.TestCheckResourceAttr(list, "items.0.key", "APP:MODE"),
				resource.TestCheckResourceAttr(list, "items.1.key", "LOG LEVEL"),
				checkRequested(api, "POST", "/api/v1/projects/1/variables/"),
				checkRequested(api, "POST", "/api/v1/projects/1/environments/"),
				checkRequested(api, "GET", "/api/v1/projects/1/variables/"),
				checkNoParentInBodies(api, "project"),
			),
		},
		{
			Config: updated,
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(mode, "value", "prod"),
				resource.TestCheckResourceAttr(mode, "project", "1"),
				checkRequested(api, "PATCH", "/api/v1/projects/1/variables/APP:MODE/"),
				checkRequested(api, "GET", "/api/v1/projects/1/variables/LOG%20LEVEL/"),
				checkNoParentInBodies(api, "project"),
				func(*terraform.State) error {
					items := api.Items("projects/1/variables")
					if len(items) != 2 || items[0]["value"] != "prod" {
						return fmt.Errorf("variables = %v", items)
					}
					return nil
				},
			),
		},
		{RefreshState: true},
		{Config: updated, PlanOnly: true},
		{
			Config:                               updated,
			ResourceName:                         mode,
			ImportState:                          true,
			ImportStateId:                        "1:APP:MODE",
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "key",
		},
		{
			Config:       updated,
			ResourceName: env,
			ImportState:  true,
			ImportStateIdFunc: func(s *terraform.State) (string, error) {
				return "1/" + stateAttr(s, env, "id"), nil
			},
			ImportStateVerify:                    true,
			ImportStateVerifyIdentifierAttribute: "id",
		},
	}
}

// oneLevelPaths are the wire paths the one-level lifecycle may use.
var oneLevelPaths = []string{
	`/api/v1/projects/`,
	`/api/v1/projects/1/`,
	`/api/v1/projects/1/variables/`,
	`/api/v1/projects/1/variables/APP:MODE/`,
	`/api/v1/projects/1/variables/LOG%20LEVEL/`,
	`/api/v1/projects/1/environments/`,
	`/api/v1/projects/1/environments/[0-9]+/`,
}

// TestAccNested_oneLevel manages variables and an environment below a project in single-spec
// mode, with the composite and default import ID formats and the nested data source.
func TestAccNested_oneLevel(t *testing.T) {
	api := newNestedServer(t)
	factories := accFactories(t, map[string]string{
		"OPENAPI_SPEC":  fixture("acc_nested.yaml"),
		"OPENAPI_URL":   api.URL(),
		"OPENAPI_TOKEN": nestedToken,
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy: checkEmpty(map[*crudServer]string{
			api: "projects",
		}),
		Steps: oneLevelSteps(api, `provider "openapi" {}`, "openapi"),
	})
	assertPathsMatch(t, api, oneLevelPaths...)
	assertOwnTrafficOnly(t, "legacy", api, nestedToken, "/api/v1/projects/")
	if !t.Skipped() {
		for _, c := range []string{"projects/1/variables", "projects/1/environments"} {
			if n := api.Count(c); n != 0 {
				t.Errorf("%s holds %d items after destroy", c, n)
			}
		}
	}
}

// TestAccNested_manifest is the one-level lifecycle in manifest mode, where the service prefix
// applies to the nested type names.
func TestAccNested_manifest(t *testing.T) {
	api := newNestedServer(t)
	factories := accFactories(t, map[string]string{
		"OPENAPI_MANIFEST": writeManifest(t, map[string]string{"ci": "acc_nested.yaml"}, nil),
		"OPENAPI_CI_URL":   api.URL(),
		"OPENAPI_CI_TOKEN": nestedToken,
	})
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{api: "projects"}),
		Steps: oneLevelSteps(api, `provider "openapi" {
  service = "ci"
}`, "openapi_ci"),
	})
	assertPathsMatch(t, api, oneLevelPaths...)
	assertOwnTrafficOnly(t, "ci", api, nestedToken, "/api/v1/projects/")
}

// twoLevelConfig renders a secret below an environment below a project.
func twoLevelConfig(secretName string) string {
	return fmt.Sprintf(`
provider "openapi" {}

resource "openapi_project" "p" {
  name = "alpha"
}

resource "openapi_project_environment" "e" {
  project = openapi_project.p.id
  name    = "staging"
}

resource "openapi_project_environment_secret" "s" {
  project     = openapi_project.p.id
  environment = openapi_project_environment.e.id
  name        = %q
}

data "openapi_project_environment_secrets" "all" {
  project     = openapi_project.p.id
  environment = openapi_project_environment.e.id
  depends_on  = [openapi_project_environment_secret.s]
}
`, secretName)
}

// TestAccNested_twoLevel manages a secret two levels deep through create, update, refresh,
// import with the default import ID and destroy in dependency order: the mock answers 409 to the
// deletion of a parent that still has children, which would fail the destroy.
func TestAccNested_twoLevel(t *testing.T) {
	api := newNestedServer(t)
	factories := accFactories(t, map[string]string{
		"OPENAPI_SPEC":  fixture("acc_nested.yaml"),
		"OPENAPI_URL":   api.URL(),
		"OPENAPI_TOKEN": nestedToken,
	})
	const secret = "openapi_project_environment_secret.s"
	const list = "data.openapi_project_environment_secrets.all"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{api: "projects"}),
		Steps: []resource.TestStep{
			{
				Config: twoLevelConfig("token"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(secret, "project", "1"),
					resource.TestCheckResourceAttr(secret, "environment", "2"),
					resource.TestCheckResourceAttr(secret, "id", "3"),
					resource.TestCheckResourceAttr(list, "items.#", "1"),
					resource.TestCheckResourceAttr(list, "items.0.name", "token"),
					resource.TestCheckResourceAttr(list, "environment", "2"),
					checkRequested(api, "POST", "/api/v1/projects/1/environments/2/secrets/"),
					checkRequested(api, "GET", "/api/v1/projects/1/environments/2/secrets/"),
					checkNoParentInBodies(api, "project", "environment"),
				),
			},
			{
				Config: twoLevelConfig("token-2"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(secret, "name", "token-2"),
					checkRequested(api, "PATCH", "/api/v1/projects/1/environments/2/secrets/3/"),
					checkRequested(api, "GET", "/api/v1/projects/1/environments/2/secrets/3/"),
					checkNoParentInBodies(api, "project", "environment"),
				),
			},
			{RefreshState: true},
			{Config: twoLevelConfig("token-2"), PlanOnly: true},
			{
				Config:                               twoLevelConfig("token-2"),
				ResourceName:                         secret,
				ImportState:                          true,
				ImportStateId:                        "1/2/3",
				ImportStateVerify:                    true,
				ImportStateVerifyIdentifierAttribute: "id",
			},
		},
	})
	assertPathsMatch(t, api,
		`/api/v1/projects/`,
		`/api/v1/projects/1/`,
		`/api/v1/projects/1/environments/`,
		`/api/v1/projects/1/environments/2/`,
		`/api/v1/projects/1/environments/2/secrets/`,
		`/api/v1/projects/1/environments/2/secrets/3/`)
}

// TestAccNested_malformedImportID checks that malformed import IDs fail before any request.
func TestAccNested_malformedImportID(t *testing.T) {
	api := newNestedServer(t)
	factories := accFactories(t, map[string]string{
		"OPENAPI_SPEC":  fixture("acc_nested.yaml"),
		"OPENAPI_URL":   api.URL(),
		"OPENAPI_TOKEN": nestedToken,
	})
	const variable = `
provider "openapi" {}

resource "openapi_project_variable" "v" {
  project = "1"
  key     = "K"
  value   = "v"
}
`
	const secret = `
provider "openapi" {}

resource "openapi_project_environment_secret" "s" {
  project     = "1"
  environment = "2"
  name        = "n"
}
`
	const environment = `
provider "openapi" {}

resource "openapi_project_environment" "e" {
  project = 1
  name    = "n"
}
`
	for _, tc := range []struct {
		name, config, address, id, want string
	}{
		{"missing separator", variable, "openapi_project_variable.v", "1",
			`import ID "1" does not match the format "{project}:{key}": separator ":" after {project} not found`},
		{"empty parent", variable, "openapi_project_variable.v", ":K",
			`the value of {project} is empty`},
		{"empty identity", variable, "openapi_project_variable.v", "1:",
			`the value of {key} is empty`},
		{"slash in a value", variable, "openapi_project_variable.v", "1/2:K",
			`the value of {project} contains "/"`},
		{"too few parts", secret, "openapi_project_environment_secret.s", "1/2",
			`does not match the format "{project}/{environment}/{secret}": separator "/" after {environment} not found`},
		{"too many parts", secret, "openapi_project_environment_secret.s", "1/2/3/4",
			`the value of {secret} contains "/"`},
		{"integer parent", environment, "openapi_project_environment.e", "x/2",
			`the value of {project} must be an integer, got "x"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: factories,
				Steps: []resource.TestStep{{
					Config:        tc.config,
					ResourceName:  tc.address,
					ImportState:   true,
					ImportStateId: tc.id,
					ExpectError:   regexp.MustCompile(`(?s)Invalid Import ID.*` + wrappedText(tc.want)),
				}},
			})
		})
	}
	assertNoRequests(t, map[string]*crudServer{"nested": api})
}
