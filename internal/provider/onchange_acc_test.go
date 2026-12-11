package provider

import (
	"fmt"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

// Update policy acceptance tests (ADR 0016): x-tf-on-change: error rejects a change at plan time,
// x-immutable alone keeps planning a replacement.

const serverAddr = "openapi_server.s"

func serverConfig(name, region, zone, tier, note string) string {
	return fmt.Sprintf(`
provider "openapi" {}

resource "openapi_server" "s" {
  name   = %q
  region = %q
  zone   = %q
  settings = {
    tier = %q
    note = %q
  }
}
`, name, region, zone, tier, note)
}

// writeCount returns the number of POST, PUT, PATCH and DELETE requests a mock received.
func writeCount(s *crudServer) int {
	n := 0
	for _, r := range s.Requests() {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			n++
		}
	}
	return n
}

// idTracker records the id of the server across steps.
type idTracker struct{ ids []string }

func (self *idTracker) record(s *terraform.State) error {
	self.ids = append(self.ids, stateAttr(s, serverAddr, "id"))
	return nil
}

// same fails unless the last two recorded ids are equal (want true) or differ (want false).
func (self *idTracker) same(want bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		if err := self.record(s); err != nil {
			return err
		}
		n := len(self.ids)
		if n < 2 {
			return fmt.Errorf("only %d ids recorded", n)
		}
		if (self.ids[n-1] == self.ids[n-2]) != want {
			return fmt.Errorf("id went from %s to %s; same=%v expected", self.ids[n-2], self.ids[n-1], want)
		}
		return nil
	}
}

func TestAccOnChange_rejectAndReplace(t *testing.T) {
	api := newCRUDServer(t, "", "servers")
	factories := accFactories(t, map[string]string{
		"OPENAPI_SPEC": fixture("acc_onchange.yaml"),
		"OPENAPI_URL":  api.URL(),
	})
	ids := &idTracker{}
	writesBefore := 0
	snapshot := func() { writesBefore = writeCount(api) }
	assertNoWrites := func() {
		if n := writeCount(api) - writesBefore; n != 0 {
			t.Errorf("the rejected plan sent %d write requests, want 0", n)
		}
	}
	rejected := regexp.MustCompile(`(?s)Immutable Attribute Cannot Change.*` +
		`does\s+not\s+allow\s+changing\s+%s.*terraform\s+apply\s+-replace=<resource\s+address>`)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: factories,
		CheckDestroy:             checkEmpty(map[*crudServer]string{api: "servers"}),
		Steps: []resource.TestStep{
			{
				Config: serverConfig("a", "eu", "z1", "gold", "n1"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(serverAddr, "region", "eu"),
					resource.TestCheckResourceAttr(serverAddr, "settings.tier", "gold"),
					ids.record,
				),
			},
			{
				// A change of a top-level x-tf-on-change: error attribute fails at plan time.
				PreConfig:   snapshot,
				Config:      serverConfig("a", "us", "z1", "gold", "n1"),
				ExpectError: regexp.MustCompile(fmt.Sprintf(rejected.String(), "region")),
			},
			{
				// No request was sent by the rejected plan; the unchanged configuration plans
				// nothing.
				PreConfig:          assertNoWrites,
				Config:             serverConfig("a", "eu", "z1", "gold", "n1"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
			{
				// The same at nested depth.
				PreConfig:   snapshot,
				Config:      serverConfig("a", "eu", "z1", "silver", "n1"),
				ExpectError: regexp.MustCompile(fmt.Sprintf(rejected.String(), `settings\.tier`)),
			},
			{
				// Removing the nested object sets settings.tier to null: also a change.
				PreConfig: assertNoWrites,
				Config: `
provider "openapi" {}

resource "openapi_server" "s" {
  name   = "a"
  region = "eu"
  zone   = "z1"
}
`,
				ExpectError: regexp.MustCompile(fmt.Sprintf(rejected.String(), `settings\.tier`)),
			},
			{
				// Mutable attributes still update in place.
				PreConfig: assertNoWrites,
				Config:    serverConfig("b", "eu", "z1", "gold", "n2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serverAddr, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(serverAddr, "name", "b"),
					resource.TestCheckResourceAttr(serverAddr, "settings.note", "n2"),
					ids.same(true),
				),
			},
			{
				// x-immutable alone keeps planning a replacement.
				Config: serverConfig("b", "eu", "z2", "gold", "n2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serverAddr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(serverAddr, "zone", "z2"),
					ids.same(false),
					func(*terraform.State) error {
						if n := api.Count("servers"); n != 1 {
							return fmt.Errorf("the API holds %d servers, want 1", n)
						}
						return nil
					},
				),
			},
			{
				// An explicitly requested replacement (taint, as -replace does) recreates the
				// resource with the new value: destroy, then create.
				Taint:  []string{serverAddr},
				Config: serverConfig("b", "us", "z2", "silver", "n2"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(serverAddr, plancheck.ResourceActionDestroyBeforeCreate),
				}},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(serverAddr, "region", "us"),
					resource.TestCheckResourceAttr(serverAddr, "settings.tier", "silver"),
					ids.same(false),
					checkStoredRegion(api, "us"),
				),
			},
		},
	})
}

// checkStoredRegion verifies that the API holds exactly one server, in region.
func checkStoredRegion(s *crudServer, region string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		items := s.Items("servers")
		if len(items) != 1 || items[0]["region"] != region {
			return fmt.Errorf("the API holds %v, want one server in %s", items, region)
		}
		return nil
	}
}
