package provider

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// Authentication, header and user agent acceptance tests (ADR 0015). Every API is an in-process
// httptest mock that records the Authorization header, every other header, cookies and the query
// string of each request, and answers 401 when a request lacks the expected credentials.

const testUserAgent = "terraform-provider-openapi/test"

// authFactories starts the provider in single-spec mode on the authentication fixture.
func authFactories(t *testing.T, api *crudServer, extra map[string]string) resource.TestCase {
	t.Helper()
	env := map[string]string{"OPENAPI_SPEC": fixture("acc_auth.yaml"), "OPENAPI_URL": api.URL()}
	for k, v := range extra {
		env[k] = v
	}
	return resource.TestCase{ProtoV6ProviderFactories: accFactories(t, env)}
}

// itemConfig renders a provider block and one item resource; withList adds the data source of the
// same collection, read after the resource.
func itemConfig(providerBody, singular, name string, withList bool) string {
	cfg := fmt.Sprintf(`
provider "openapi" {
%s
}

resource "openapi_%s" "it" {
  name = %q
}
`, providerBody, singular, name)
	if withList {
		cfg += fmt.Sprintf(`
data "openapi_%ss" "all" {
  depends_on = [openapi_%s.it]
}
`, singular, singular)
	}
	return cfg
}

// lifecycleSteps creates an item, updates it and lists the collection; destroy follows.
func lifecycleSteps(providerBody, singular string) []resource.TestStep {
	return []resource.TestStep{
		{
			Config: itemConfig(providerBody, singular, "one", false),
			Check:  resource.TestCheckResourceAttr("openapi_"+singular+".it", "name", "one"),
		},
		{
			Config: itemConfig(providerBody, singular, "two", true),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr("openapi_"+singular+".it", "name", "two"),
				resource.TestCheckResourceAttr("data.openapi_"+singular+"s.all", "items.#", "1"),
			),
		},
	}
}

// requireAll answers 401 unless check accepts the request.
func requireAll(check func(r *http.Request) bool) requestHook {
	return func(r *http.Request) (int, string) {
		if !check(r) {
			return http.StatusUnauthorized, `{"detail":"invalid credentials"}`
		}
		return 0, ""
	}
}

// assertEvery fails unless the mock received requests of every method in methods and check accepts
// every request. It also verifies the User-Agent of every request.
func assertEvery(t *testing.T, s *crudServer, methods []string, check func(r recordedRequest) error) {
	t.Helper()
	assertEveryWithAgent(t, s, testUserAgent, methods, check)
}

// assertEveryWithAgent is assertEvery for a provider of another version.
func assertEveryWithAgent(
	t *testing.T,
	s *crudServer,
	agent string,
	methods []string,
	check func(r recordedRequest) error,
) {
	t.Helper()
	if t.Skipped() {
		return
	}
	reqs := s.Requests()
	seen := map[string]bool{}
	for _, r := range reqs {
		seen[r.Method] = true
		if ua := r.Header.Get("User-Agent"); ua != agent {
			t.Errorf("%s %s: User-Agent %q, want %q", r.Method, r.Path, ua, agent)
		}
		if err := check(r); err != nil {
			t.Errorf("%s %s?%s: %v", r.Method, r.Path, r.RawQuery, err)
		}
	}
	for _, m := range methods {
		if !seen[m] {
			t.Errorf("no %s request received", m)
		}
	}
}

var crudMethods = []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete}

// cookieValue returns the value of a cookie in recorded headers.
func cookieValue(h http.Header, name string) string {
	r := &http.Request{Header: h}
	c, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return c.Value
}

// noOtherCredentials fails when a request carries a credential of another scheme.
func noOtherCredentials(r recordedRequest, keep ...string) error {
	present := map[string]bool{
		"authorization": r.Authorization != "",
		"apikey":        r.Header.Get("X-API-Key") != "",
		"query":         r.RawQuery != "",
		"cookie":        r.Header.Get("Cookie") != "",
	}
	for kind, ok := range present {
		if ok && !slices.Contains(keep, kind) {
			return fmt.Errorf("unexpected %s credential", kind)
		}
	}
	return nil
}

func TestAuthFixture_TypeNames(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("acc_auth.yaml")})
	resources, _ := registeredNames(t, p)
	want := []string{"openapi_basic_item", "openapi_bearer_item", "openapi_combo_item",
		"openapi_header_item", "openapi_locked_item", "openapi_mixed_item", "openapi_query_item",
		"openapi_tenant_item", "openapi_traced_item"}
	if !slices.Equal(resources, want) {
		t.Errorf("resources = %v, want %v", resources, want)
	}
}

// (1) and (11): bearer credential from the credentials attribute, inherited from root security.
func TestAccAuth_bearerCredential(t *testing.T) {
	api := newCRUDServer(t, "", "bearer_items").withHook(requireAll(func(r *http.Request) bool {
		return r.Header.Get("Authorization") == "Bearer s1-bearer"
	}))
	tc := authFactories(t, api, nil)
	tc.Steps = lifecycleSteps(`  credentials = { bearerAuth = "s1-bearer" }`, "bearer_item")
	tc.CheckDestroy = checkEmpty(map[*crudServer]string{api: "bearer_items"})
	resource.Test(t, tc)
	assertEvery(t, api, crudMethods, func(r recordedRequest) error {
		if r.Authorization != "Bearer s1-bearer" {
			return errors.New("missing bearer credential")
		}
		return noOtherCredentials(r, "authorization")
	})
}

// (2) HTTP basic.
func TestAccAuth_basicCredential(t *testing.T) {
	api := newCRUDServer(t, "", "basic_items").withHook(requireAll(func(r *http.Request) bool {
		u, p, ok := r.BasicAuth()
		return ok && u == "alice" && p == "s2:pw"
	}))
	tc := authFactories(t, api, nil)
	tc.Steps = lifecycleSteps(`  credentials = { basicAuth = "alice:s2:pw" }`, "basic_item")
	tc.CheckDestroy = checkEmpty(map[*crudServer]string{api: "basic_items"})
	resource.Test(t, tc)
	assertEvery(t, api, crudMethods, func(r recordedRequest) error {
		if !strings.HasPrefix(r.Authorization, "Basic ") {
			return errors.New("missing basic credential")
		}
		return noOtherCredentials(r, "authorization")
	})
}

// (3) API key in a header; the token is not sent to operations that do not ask for a bearer.
func TestAccAuth_apiKeyHeader(t *testing.T) {
	api := newCRUDServer(t, "", "header_items").withHook(requireAll(func(r *http.Request) bool {
		return r.Header.Get("X-API-Key") == "s3-key"
	}))
	tc := authFactories(t, api, nil)
	tc.Steps = lifecycleSteps(`  token       = "s3-unused-token"
  credentials = { keyHeader = "s3-key" }`, "header_item")
	tc.CheckDestroy = checkEmpty(map[*crudServer]string{api: "header_items"})
	resource.Test(t, tc)
	assertEvery(t, api, crudMethods, func(r recordedRequest) error {
		return noOtherCredentials(r, "apikey")
	})
}

// (4) API key in the query string, and no query secret in any error.
func TestAccAuth_apiKeyQuery(t *testing.T) {
	const secret = "s4-query-secret"
	api := newCRUDServer(t, "", "query_items")
	api.withHook(func(r *http.Request) (int, string) {
		if r.URL.Query().Get("api_key") != secret {
			return http.StatusUnauthorized, `{"detail":"invalid key"}`
		}
		if r.Method == http.MethodPatch {
			// Echo the full URL, query string included, as some APIs do in error bodies.
			return http.StatusBadRequest, fmt.Sprintf(`{"detail":"rejected %s"}`, r.URL.String())
		}
		return 0, ""
	})
	sawError := false
	tc := authFactories(t, api, nil)
	provider := `  credentials = { keyQuery = "` + secret + `" }`
	tc.Steps = []resource.TestStep{
		{Config: itemConfig(provider, "query_item", "one", true)},
		{Config: itemConfig(provider, "query_item", "two", true)},
	}
	tc.ErrorCheck = func(err error) error {
		sawError = true
		if strings.Contains(err.Error(), secret) {
			return errors.New("the query string API key appears in a Terraform error")
		}
		if !regexp.MustCompile(`HTTP\s+400`).MatchString(err.Error()) ||
			!strings.Contains(err.Error(), "api_key=[REDACTED]") {
			return fmt.Errorf("unexpected error: %w", err)
		}
		return nil
	}
	tc.CheckDestroy = checkEmpty(map[*crudServer]string{api: "query_items"})
	resource.Test(t, tc)
	if t.Skipped() {
		return
	}
	if !sawError {
		t.Error("the update was expected to fail with HTTP 400")
	}
	assertEvery(t, api, crudMethods, func(r recordedRequest) error {
		if r.RawQuery != "api_key="+secret {
			return errors.New("missing query credential")
		}
		return noOtherCredentials(r, "query")
	})
}

// (5a) AND: both schemes of the first alternative are sent together.
func TestAccAuth_andAlternative(t *testing.T) {
	api := newCRUDServer(t, "", "combo_items").withHook(requireAll(func(r *http.Request) bool {
		c, err := r.Cookie("session")
		return r.Header.Get("X-API-Key") == "s5-key" && err == nil && c.Value == "s5-cookie"
	}))
	tc := authFactories(t, api, nil)
	tc.Steps = lifecycleSteps(`  credentials = {
    keyHeader = "s5-key"
    keyCookie = "s5-cookie"
    basicAuth = "unused:pw"
  }`, "combo_item")
	tc.CheckDestroy = checkEmpty(map[*crudServer]string{api: "combo_items"})
	resource.Test(t, tc)
	assertEvery(t, api, crudMethods, func(r recordedRequest) error {
		if cookieValue(r.Header, "session") != "s5-cookie" {
			return errors.New("missing cookie credential")
		}
		return noOtherCredentials(r, "apikey", "cookie")
	})
}

// (5b) OR: the first alternative lacks its cookie, so the second one (basic) is used.
func TestAccAuth_orFallback(t *testing.T) {
	api := newCRUDServer(t, "", "combo_items").withHook(requireAll(func(r *http.Request) bool {
		u, p, ok := r.BasicAuth()
		return ok && u == "bob" && p == "s5-pw"
	}))
	tc := authFactories(t, api, nil)
	tc.Steps = lifecycleSteps(`  credentials = {
    keyHeader = "s5-key-alone"
    basicAuth = "bob:s5-pw"
  }`, "combo_item")
	tc.CheckDestroy = checkEmpty(map[*crudServer]string{api: "combo_items"})
	resource.Test(t, tc)
	assertEvery(t, api, crudMethods, func(r recordedRequest) error {
		return noOtherCredentials(r, "authorization")
	})
}

// (6) Per-operation override: reads declare `security: []` and are anonymous, writes inherit
// the root bearer requirement.
func TestAccAuth_perOperationOverride(t *testing.T) {
	api := newCRUDServer(t, "", "mixed_items").withHook(requireAll(func(r *http.Request) bool {
		if r.Method == http.MethodGet {
			return r.Header.Get("Authorization") == ""
		}
		return r.Header.Get("Authorization") == "Bearer s6-token"
	}))
	tc := authFactories(t, api, nil)
	tc.Steps = lifecycleSteps(`  credentials = { bearerAuth = "s6-token" }`, "mixed_item")
	tc.CheckDestroy = checkEmpty(map[*crudServer]string{api: "mixed_items"})
	resource.Test(t, tc)
	assertEvery(t, api, crudMethods, func(r recordedRequest) error {
		want := "Bearer s6-token"
		if r.Method == http.MethodGet {
			want = ""
		}
		if r.Authorization != want {
			return fmt.Errorf("Authorization present=%v, want present=%v",
				r.Authorization != "", want != "")
		}
		return noOtherCredentials(r, "authorization")
	})
}

// (7) No alternative can be satisfied: error before any request.
func TestAccAuth_missingCredentialFailsBeforeRequests(t *testing.T) {
	api := newCRUDServer(t, "", "locked_items")
	tc := authFactories(t, api, nil)
	tc.Steps = []resource.TestStep{{
		Config: itemConfig(`  credentials = { bearerAuth = "s7-token" }`, "locked_item", "one", false),
		ExpectError: regexp.MustCompile(`(?s)create\s+\(POST\s+/api/v1/locked_items/\).*` +
			`alternative\s+1\s+\[oauth\]:\s+"oauth"\s+has\s+the\s+unsupported\s+type\s+oauth2.*` +
			`alternative\s+2\s+\[basicAuth\]:\s+no\s+credential\s+for\s+"basicAuth"`),
	}}
	resource.Test(t, tc)
	assertNoRequests(t, map[string]*crudServer{"locked": api})
}

// (8) Legacy: only token, the spec declares apiKey security: Bearer on every request as before.
func TestAccAuth_legacyTokenIgnoresSpecSecurity(t *testing.T) {
	api := newCRUDServer(t, "s8-legacy-token", "header_items")
	tc := authFactories(t, api, map[string]string{"OPENAPI_TOKEN": "s8-legacy-token"})
	tc.Steps = lifecycleSteps("", "header_item")
	tc.CheckDestroy = checkEmpty(map[*crudServer]string{api: "header_items"})
	resource.Test(t, tc)
	assertEvery(t, api, crudMethods, func(r recordedRequest) error {
		if r.Authorization != "Bearer s8-legacy-token" {
			return errors.New("missing legacy bearer token")
		}
		return noOtherCredentials(r, "authorization")
	})
}

// (9a) A configured header is sent only on the operations that declare it.
func TestAccAuth_headerOnlyOnDeclaringOperations(t *testing.T) {
	api := newCRUDServer(t, "s9-token", "traced_items")
	tc := authFactories(t, api, map[string]string{"OPENAPI_TOKEN": "s9-token"})
	tc.Steps = lifecycleSteps(`  headers = { "X-TRACE" = "s9-trace" }`, "traced_item")
	tc.CheckDestroy = checkEmpty(map[*crudServer]string{api: "traced_items"})
	resource.Test(t, tc)
	assertEvery(t, api, crudMethods, func(r recordedRequest) error {
		// Declared on the collection POST and on the item GET only.
		declared := r.Method == http.MethodPost ||
			(r.Method == http.MethodGet && r.Path != "/api/v1/traced_items/")
		got := r.Header.Get("X-Trace")
		if declared && got != "s9-trace" || !declared && got != "" {
			return fmt.Errorf("X-Trace present=%v, declared=%v", got != "", declared)
		}
		return nil
	})
}

// (9b) A required header without a value fails before any request.
func TestAccAuth_requiredHeaderMissing(t *testing.T) {
	api := newCRUDServer(t, "", "tenant_items")
	tc := authFactories(t, api, nil)
	tc.Steps = []resource.TestStep{{
		Config: itemConfig(`  headers = { "X-Trace" = "s9-trace" }`, "tenant_item", "one", false),
		ExpectError: regexp.MustCompile(`(?s)create\s+\(POST\s+/api/v1/tenant_items/\)\s+requires\s+` +
			`the\s+header\s+"X-Tenant".*OPENAPI_HEADER_X_TENANT`),
	}}
	resource.Test(t, tc)
	assertNoRequests(t, map[string]*crudServer{"tenant": api})
}

// (10) Manifest mode: two services, each with its own scheme, credential and header. Each mock
// sees only its own; the global OPENAPI_CREDENTIAL_* and OPENAPI_HEADER_* are ignored.
func TestAccAuth_manifestCredentialsStayWithTheirService(t *testing.T) {
	alpha := newCRUDServer(t, "", "alphas").withHook(requireAll(func(r *http.Request) bool {
		return r.Header.Get("X-API-Key") == "alpha-key" && r.Header.Get("X-Tenant") == "alpha-tenant"
	}))
	beta := newCRUDServer(t, "", "betas").withHook(requireAll(func(r *http.Request) bool {
		return r.Header.Get("Authorization") == "Bearer beta-key" && r.Header.Get("X-Region") == "beta-region"
	}))
	providers := binaryProviders(t, map[string]string{
		"OPENAPI_MANIFEST": writeManifest(t,
			map[string]string{"alpha": "acc_alpha.yaml", "beta": "acc_beta.yaml"}, nil),
		"OPENAPI_ALPHA_URL":             alpha.URL(),
		"OPENAPI_BETA_URL":              beta.URL(),
		"OPENAPI_ALPHA_CREDENTIAL_KEY":  "alpha-key",
		"OPENAPI_ALPHA_HEADER_X_TENANT": "alpha-tenant",
		// Global variables must be ignored in manifest mode.
		"OPENAPI_CREDENTIAL_KEY":  "global-key",
		"OPENAPI_HEADER_X_TENANT": "global-tenant",
		"OPENAPI_HEADER_X_REGION": "global-region",
		"OPENAPI_TOKEN":           "global-token",
	})
	config := func(name string) string {
		return fmt.Sprintf(`
provider "openapi" {
  alias   = "alpha"
  service = "alpha"
}

provider "openapi" {
  alias       = "beta"
  service     = "beta"
  credentials = { key = "beta-key" }
  headers     = { "x-region" = "beta-region" }
}

resource "openapi_alpha_alpha" "a" {
  provider = openapi.alpha
  name     = %[1]q
}

resource "openapi_beta_beta" "b" {
  provider = openapi.beta
  name     = %[1]q
}
`, name)
	}
	resource.Test(t, resource.TestCase{
		ExternalProviders: providers,
		CheckDestroy:      checkEmpty(map[*crudServer]string{alpha: "alphas", beta: "betas"}),
		Steps: []resource.TestStep{
			{Config: config("one")},
			{Config: config("two")},
		},
	})
	if t.Skipped() {
		return
	}
	for name, s := range map[string]*crudServer{"alpha": alpha, "beta": beta} {
		for _, r := range s.Requests() {
			text := fmt.Sprint(r.Header, r.RawQuery)
			for _, foreign := range []string{"global-key", "global-tenant", "global-region", "global-token"} {
				if strings.Contains(text, foreign) {
					t.Errorf("%s: %s %s carried a global value", name, r.Method, r.Path)
				}
			}
		}
	}
	// The binary is built without a version, so its User-Agent ends in "dev".
	assertEveryWithAgent(t, alpha, userAgentPrefix+"dev", []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete},
		func(r recordedRequest) error {
			if r.Header.Get("X-Region") != "" || strings.Contains(fmt.Sprint(r.Header), "beta-") {
				return errors.New("beta value reached alpha")
			}
			return noOtherCredentials(r, "apikey")
		})
	assertEveryWithAgent(t, beta, userAgentPrefix+"dev", []string{http.MethodGet, http.MethodPost, http.MethodPatch, http.MethodDelete},
		func(r recordedRequest) error {
			if r.Header.Get("X-Tenant") != "" || strings.Contains(fmt.Sprint(r.Header), "alpha-") {
				return errors.New("alpha value reached beta")
			}
			return noOtherCredentials(r, "authorization")
		})
}
