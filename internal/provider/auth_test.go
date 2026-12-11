package provider

import (
	"bytes"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// Unit tests of spec-driven authentication, headers and the user agent (ADR 0015).

const (
	bearerSecret = "bearer-secret-value"
	basicPair    = "alice:basic-secret-pw"
	keySecret    = "key-secret-value"
	cookieSecret = "cookie-secret-value"
	headerValue  = "header-value-1"
)

// testSchemes covers every supported kind and an unsupported one.
func testSchemes() map[string]*spec.SecurityScheme {
	return map[string]*spec.SecurityScheme{
		"bearer": {Name: "bearer", Kind: spec.SchemeBearer, Declared: "http bearer"},
		"basic":  {Name: "basic", Kind: spec.SchemeBasic, Declared: "http basic"},
		"hkey": {Name: "hkey", Kind: spec.SchemeAPIKey, In: spec.APIKeyInHeader, Param: "X-API-Key",
			Declared: "apiKey in header"},
		"qkey": {Name: "qkey", Kind: spec.SchemeAPIKey, In: spec.APIKeyInQuery, Param: "api_key",
			Declared: "apiKey in query"},
		"ckey": {Name: "ckey", Kind: spec.SchemeAPIKey, In: spec.APIKeyInCookie, Param: "session",
			Declared: "apiKey in cookie"},
		"oauth": {Name: "oauth", Kind: spec.SchemeUnsupported, Declared: "oauth2"},
		"authz": {Name: "authz", Kind: spec.SchemeAPIKey, In: spec.APIKeyInHeader, Param: "authorization",
			Declared: "apiKey in header"},
	}
}

func op(security ...spec.SecurityRequirement) *spec.OperationAuth {
	return &spec.OperationAuth{Method: "POST", Path: "/api/v1/things/", Security: security}
}

func TestEnvSuffix(t *testing.T) {
	cases := map[string]string{
		"bearerAuth":  "BEARERAUTH",
		"api-key":     "API_KEY",
		"X-Tenant.Id": "X_TENANT_ID",
		"key 2":       "KEY_2",
		"café":        "CAF_",
	}
	for in, want := range cases {
		if got := envSuffix(in); got != want {
			t.Errorf("envSuffix(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEnvSuffixes_CollisionsIgnored(t *testing.T) {
	got := envSuffixes([]string{"api-key", "api_key", "API.KEY", "other"})
	want := map[string]string{"other": "OTHER"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("envSuffixes = %v, want %v", got, want)
	}
}

func TestPrepare_Compatibility(t *testing.T) {
	// No credential: the spec's security is ignored; the client sends the token itself.
	a := &authSettings{token: bearerSecret, schemes: testSchemes()}
	ra, err := a.prepare(opCreate, op(spec.SecurityRequirement{"basic"}))
	if err != nil || !reflect.DeepEqual(ra, &requestAuth{}) {
		t.Errorf("prepare = %+v, %v; want nothing added", ra, err)
	}
	if a.specDriven() || a.active() {
		t.Error("no credential and no header must not be spec-driven nor active")
	}
	var none *authSettings
	if ra, err := none.prepare(opCreate, nil); err != nil || ra == nil {
		t.Errorf("nil settings: %+v, %v", ra, err)
	}
}

func TestPrepare_Selection(t *testing.T) {
	creds := map[string]string{"basic": basicPair, "hkey": keySecret, "qkey": keySecret,
		"ckey": cookieSecret}
	a := &authSettings{token: bearerSecret, schemes: testSchemes(), credentials: creds,
		envPrefix: "OPENAPI_"}

	cases := []struct {
		name string
		op   *spec.OperationAuth
		want *requestAuth
	}{
		{"no requirement sends nothing, token included", op(), &requestAuth{}},
		{"nil operation", nil, &requestAuth{}},
		{"token stands in for bearer", op(spec.SecurityRequirement{"bearer"}),
			&requestAuth{bearer: bearerSecret}},
		{"basic", op(spec.SecurityRequirement{"basic"}),
			&requestAuth{basic: &[2]string{"alice", "basic-secret-pw"}}},
		{"apiKey header", op(spec.SecurityRequirement{"hkey"}),
			&requestAuth{headers: map[string]string{"X-API-Key": keySecret}}},
		{"apiKey query", op(spec.SecurityRequirement{"qkey"}),
			&requestAuth{query: map[string]string{"api_key": keySecret}}},
		{"apiKey cookie", op(spec.SecurityRequirement{"ckey"}),
			&requestAuth{cookies: []*http.Cookie{{Name: "session", Value: cookieSecret}}}},
		{"AND applies both", op(spec.SecurityRequirement{"hkey", "ckey"}), &requestAuth{
			headers: map[string]string{"X-API-Key": keySecret},
			cookies: []*http.Cookie{{Name: "session", Value: cookieSecret}}}},
		{"OR falls back to the first satisfiable", op(
			spec.SecurityRequirement{"oauth"}, spec.SecurityRequirement{"basic"}),
			&requestAuth{basic: &[2]string{"alice", "basic-secret-pw"}}},
		{"first satisfiable wins over anonymous", op(
			spec.SecurityRequirement{"hkey"}, spec.SecurityRequirement{}),
			&requestAuth{headers: map[string]string{"X-API-Key": keySecret}}},
		{"anonymous after unsatisfiable", op(
			spec.SecurityRequirement{"oauth"}, spec.SecurityRequirement{}), &requestAuth{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := a.prepare(opCreate, tc.op)
			if err != nil {
				t.Fatalf("prepare: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("prepare = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestPrepare_ExplicitBearerWinsOverToken(t *testing.T) {
	a := &authSettings{token: "token-value", schemes: testSchemes(),
		credentials: map[string]string{"bearer": bearerSecret}}
	got, err := a.prepare(opRead, op(spec.SecurityRequirement{"bearer"}))
	if err != nil || got.bearer != bearerSecret {
		t.Errorf("prepare = %+v, %v; want the explicit credential", got, err)
	}
}

func TestPrepare_Unsatisfiable(t *testing.T) {
	a := &authSettings{token: bearerSecret, schemes: testSchemes(),
		credentials: map[string]string{"hkey": keySecret}, envPrefix: "OPENAPI_SHOP_"}
	_, err := a.prepare(opCreate, op(
		spec.SecurityRequirement{"oauth", "basic"},
		spec.SecurityRequirement{"ghost"},
		spec.SecurityRequirement{"bearer", "authz"},
	))
	if err == nil {
		t.Fatal("want an error")
	}
	msg := err.Error()
	for _, want := range []string{
		"create (POST /api/v1/things/)",
		`alternative 1 [oauth AND basic]: "oauth" has the unsupported type oauth2, no credential for "basic"`,
		`alternative 2 [ghost]: "ghost" is not declared in components.securitySchemes`,
		`alternative 3 [bearer AND authz]: no credential for "authz", schemes "bearer", "authz" all write the header "authorization"`,
		"OPENAPI_SHOP_CREDENTIAL_<NAME>",
		"No API request was made",
	} {
		if !strings.Contains(msg, want) {
			t.Errorf("error lacks %q:\n%s", want, msg)
		}
	}
	assertNoSecrets(t, msg, bearerSecret, keySecret)
}

func TestPrepare_Headers(t *testing.T) {
	opWith := &spec.OperationAuth{Method: "POST", Path: "/x/", Headers: []spec.HeaderParam{
		{Name: "X-Trace"}, {Name: "X-Tenant", Required: true}}}
	a := &authSettings{headers: map[string]string{"x-trace": headerValue, "x-tenant": "t1"}}
	got, err := a.prepare(opCreate, opWith)
	want := map[string]string{"X-Trace": headerValue, "X-Tenant": "t1"}
	if err != nil || !reflect.DeepEqual(got.headers, want) {
		t.Errorf("prepare = %+v, %v; want headers %v", got, err, want)
	}
	if !a.active() || a.specDriven() {
		t.Error("headers alone must be active but not spec-driven")
	}

	// Not declared by the operation: not sent.
	got, err = a.prepare(opRead, &spec.OperationAuth{Method: "GET", Path: "/x/{id}/"})
	if err != nil || len(got.headers) != 0 {
		t.Errorf("undeclared operation: %+v, %v", got, err)
	}

	// Required and not configured, with header configuration active: error naming the header.
	a = &authSettings{headers: map[string]string{"x-trace": headerValue}, envPrefix: "OPENAPI_"}
	_, err = a.prepare(opCreate, opWith)
	if err == nil || !strings.Contains(err.Error(), `requires the header "X-Tenant"`) ||
		!strings.Contains(err.Error(), "OPENAPI_HEADER_X_TENANT") ||
		!strings.Contains(err.Error(), "create (POST /x/)") {
		t.Errorf("err = %v", err)
	}
	assertNoSecrets(t, err.Error(), headerValue)

	// Without any header configured, required headers are not enforced (unchanged behaviour).
	a = &authSettings{}
	if _, err := a.prepare(opCreate, opWith); err != nil {
		t.Errorf("no header configuration: %v", err)
	}
}

func TestAuthSettings_Secrets(t *testing.T) {
	a := &authSettings{
		token:       "tok",
		schemes:     testSchemes(),
		credentials: map[string]string{"basic": basicPair, "qkey": "a b&c"},
		headers:     map[string]string{"x-trace": headerValue},
	}
	got := a.secrets()
	for _, want := range []string{"tok", basicPair, "basic-secret-pw",
		base64.StdEncoding.EncodeToString([]byte(basicPair)), "a b&c", "a+b%26c", headerValue} {
		found := false
		for _, s := range got {
			found = found || s == want
		}
		if !found {
			t.Errorf("secrets %v lack %q", got, want)
		}
	}
	for _, s := range got {
		if s == "alice" {
			t.Error("the basic user name alone is not a secret")
		}
	}
	for i := 1; i < len(got); i++ {
		if len(got[i]) > len(got[i-1]) {
			t.Fatalf("secrets not ordered longest first: %v", got)
		}
	}
	var none *authSettings
	if none.secrets() != nil || none.queryRedaction() != nil {
		t.Error("nil settings have no secrets")
	}
}

func TestAuthSettings_Digest(t *testing.T) {
	a := &authSettings{credentials: map[string]string{"k": "v1"}}
	b := &authSettings{credentials: map[string]string{"k": "v2"}}
	c := &authSettings{headers: map[string]string{"k": "v1"}}
	d := &authSettings{credentials: map[string]string{"k": "v1"}}
	if a.digest() == b.digest() || a.digest() == c.digest() || a.digest() != d.digest() {
		t.Error("digest must differ exactly when credentials or headers differ")
	}
}

// echoServer answers every request with status and a body echoing the request URL and headers.
type echoServer struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []*http.Request
}

func newEchoServer(t *testing.T, status int) *echoServer {
	t.Helper()
	e := &echoServer{}
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.mu.Lock()
		e.reqs = append(e.reqs, r.Clone(r.Context()))
		e.mu.Unlock()
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(status)
		_, _ = w.Write([]byte("url=" + r.URL.String() + " auth=" + r.Header.Get("Authorization") +
			" key=" + r.Header.Get("X-API-Key") + " cookie=" + r.Header.Get("Cookie") +
			" trace=" + r.Header.Get("X-Trace")))
	}))
	t.Cleanup(e.srv.Close)
	return e
}

func (self *echoServer) requests() []*http.Request {
	self.mu.Lock()
	defer self.mu.Unlock()
	return append([]*http.Request(nil), self.reqs...)
}

func authClient(t *testing.T, url string, a *authSettings) *Client {
	t.Helper()
	c, err := newClient(clientOptions{host: url, token: "tok-secret", version: "1.2.3", auth: a})
	if err != nil {
		t.Fatalf("newClient: %v", err)
	}
	return c
}

func TestClient_ErrorsAndLogsScrubSecrets(t *testing.T) {
	api := newEchoServer(t, http.StatusForbidden)
	a := &authSettings{schemes: testSchemes(),
		credentials: map[string]string{"qkey": keySecret, "basic": basicPair, "hkey": "hk-secret"},
		headers:     map[string]string{"x-trace": headerValue}}
	c := authClient(t, api.srv.URL, a)
	ra := &spec.ResourceAuth{Create: &spec.OperationAuth{Method: "POST", Path: "/x/",
		Security: []spec.SecurityRequirement{{"qkey", "basic", "hkey"}},
		Headers:  []spec.HeaderParam{{Name: "X-Trace"}}}}

	var buf bytes.Buffer
	ctx := withResourceAuth(tflogtest.RootLogger(t.Context(), &buf), ra)
	_, err := c.Create(ctx, "/x/", map[string]any{"name": "a"})
	if err == nil {
		t.Fatal("want an error")
	}
	reqs := api.requests()
	if len(reqs) != 1 {
		t.Fatalf("got %d requests", len(reqs))
	}
	r := reqs[0]
	user, pw, ok := r.BasicAuth()
	if r.URL.Query().Get("api_key") != keySecret || !ok || user != "alice" || pw != "basic-secret-pw" ||
		r.Header.Get("X-API-Key") != "hk-secret" || r.Header.Get("X-Trace") != headerValue {
		t.Errorf("request did not carry the selected credentials: %v %v", r.URL, r.Header)
	}
	if got := r.Header.Get("User-Agent"); got != "terraform-provider-openapi/1.2.3" {
		t.Errorf("User-Agent = %q", got)
	}
	for _, text := range []string{err.Error(), buf.String()} {
		assertNoSecrets(t, text, keySecret, basicPair, "basic-secret-pw", "hk-secret", headerValue,
			base64.StdEncoding.EncodeToString([]byte(basicPair)), "tok-secret")
	}
	if !strings.Contains(err.Error(), "api_key=[REDACTED]") {
		t.Errorf("error does not show the redacted query parameter: %s", err)
	}
}

func TestClient_TransportErrorScrubsQueryKey(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	a := &authSettings{schemes: testSchemes(), credentials: map[string]string{"qkey": "q/s?cr&t"}}
	c := authClient(t, url, a)
	ra := &spec.ResourceAuth{
		Read: &spec.OperationAuth{Security: []spec.SecurityRequirement{{"qkey"}}},
		List: &spec.OperationAuth{Security: []spec.SecurityRequirement{{"qkey"}}},
	}
	ctx := withResourceAuth(t.Context(), ra)
	_, _, err := c.Read(ctx, "/x/1/", time.Second)
	if err == nil {
		t.Fatal("want a transport error")
	}
	_, listErr := c.List(ctx, "/x/", time.Second)
	if listErr == nil {
		t.Fatal("want a transport error")
	}
	for _, e := range []error{err, listErr} {
		assertNoSecrets(t, e.Error(), "q/s?cr&t", "q%2Fs%3Fcr%26t")
		if !strings.Contains(e.Error(), "api_key=[REDACTED]") {
			t.Errorf("transport error does not show the redacted parameter: %s", e)
		}
	}
	var re *redactedError
	if !errors.As(err, &re) || re.Unwrap() == nil {
		t.Errorf("transport error should unwrap to the original: %T", err)
	}
}

func TestClient_FailsClosedBeforeRequests(t *testing.T) {
	api := newEchoServer(t, http.StatusOK)
	a := &authSettings{schemes: testSchemes(), credentials: map[string]string{"hkey": keySecret}}
	c := authClient(t, api.srv.URL, a)

	// No operation in the context while credentials are configured.
	if _, err := c.Create(t.Context(), "/x/", map[string]any{}); !errors.Is(err, errNoOperation) {
		t.Errorf("err = %v, want errNoOperation", err)
	}

	// Delete authorises both the DELETE and its polling GET before the first request.
	ra := &spec.ResourceAuth{
		Delete: &spec.OperationAuth{Method: "DELETE", Path: "/x/{id}/",
			Security: []spec.SecurityRequirement{{"hkey"}}},
		Read: &spec.OperationAuth{Method: "GET", Path: "/x/{id}/",
			Security: []spec.SecurityRequirement{{"basic"}}},
		Update: &spec.OperationAuth{Method: "PATCH", Path: "/x/{id}/",
			Security: []spec.SecurityRequirement{{"oauth"}}},
	}
	ctx := withResourceAuth(t.Context(), ra)
	if err := c.Delete(ctx, "/x/1/", time.Second); err == nil ||
		!strings.Contains(err.Error(), "read (GET /x/{id}/)") {
		t.Errorf("Delete err = %v", err)
	}
	if _, err := c.Update(ctx, "/x/1/", "PATCH", map[string]any{}); err == nil {
		t.Error("Update must fail")
	}
	if _, _, err := c.Read(ctx, "/x/1/", time.Second); err == nil {
		t.Error("Read must fail")
	}
	if n := len(api.requests()); n != 0 {
		t.Errorf("got %d requests, want 0", n)
	}
}

func TestClient_CompatibilitySendsTokenEverywhere(t *testing.T) {
	api := newEchoServer(t, http.StatusOK)
	c := authClient(t, api.srv.URL, &authSettings{schemes: testSchemes()})
	// The resource declares an apiKey requirement; without credentials it is ignored.
	ctx := withResourceAuth(t.Context(), &spec.ResourceAuth{List: &spec.OperationAuth{
		Security: []spec.SecurityRequirement{{"hkey"}}}})
	if _, err := c.List(ctx, "/x/", time.Second); err != nil {
		t.Fatalf("List: %v", err)
	}
	if _, err := c.List(t.Context(), "/x/", time.Second); err != nil {
		t.Fatalf("List without operations: %v", err)
	}
	for _, r := range api.requests() {
		if r.Header.Get("Authorization") != "Bearer tok-secret" || r.Header.Get("X-API-Key") != "" {
			t.Errorf("headers = %v", r.Header)
		}
		if r.Header.Get("User-Agent") != "terraform-provider-openapi/1.2.3" {
			t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
		}
	}
	plain, err := NewClient(api.srv.URL, "", false, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := plain.List(t.Context(), "/x/", time.Second); err != nil {
		t.Fatal(err)
	}
	reqs := api.requests()
	if got := reqs[len(reqs)-1].Header.Get("User-Agent"); got != "terraform-provider-openapi/dev" {
		t.Errorf("User-Agent = %q", got)
	}
}

func TestErrorBodyAndRedactJSON_ScrubEverySecret(t *testing.T) {
	body := []byte(`{"echo":"long-secret-value and long-secret","detail":"x"}`)
	got := errorBody(body, "long-secret-value", "long-secret")
	assertNoSecrets(t, got, "long-secret")
	logged := string(redactJSON(body, "long-secret-value", "long-secret"))
	assertNoSecrets(t, logged, "long-secret")
}

// --- provider Configure ---------------------------------------------------------------------------

func strMap(m map[string]string) tftypes.Value {
	values := make(map[string]tftypes.Value, len(m))
	for k, v := range m {
		values[k] = tftypes.NewValue(tftypes.String, v)
	}
	return tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, values)
}

func authProvider(t *testing.T, env map[string]string) *OpenAPIProvider {
	t.Helper()
	base := map[string]string{"OPENAPI_SPEC": fixture("acc_auth.yaml"), "OPENAPI_URL": "http://auth.invalid"}
	for k, v := range env {
		base[k] = v
	}
	return newTestProvider(t, base)
}

func TestConfigure_CredentialValidation(t *testing.T) {
	cases := []struct {
		name    string
		creds   map[string]string
		headers map[string]string
		want    []string
	}{
		{"unknown scheme", map[string]string{"nope": "x"}, nil, []string{"Unknown Security Scheme",
			`"nope"`, "Known security schemes: basicAuth, bearerAuth, keyCookie, keyHeader, keyQuery, oauth."}},
		{"unsupported scheme", map[string]string{"oauth": "x"}, nil, []string{"Unsupported Security Scheme",
			`"oauth"`, "oauth2"}},
		{"malformed basic", map[string]string{"basicAuth": "no-colon-secret"}, nil, []string{
			"Invalid Basic Credential", "user:password"}},
		{"empty credential", map[string]string{"keyHeader": ""}, nil, []string{"Empty Credential"}},
		{"undeclared header", nil, map[string]string{"X-Nope": "v"}, []string{"Undeclared Header",
			"Declared header parameters: X-Tenant, X-Trace."}},
		{"duplicate header", nil, map[string]string{"X-Trace": "a", "x-trace": "b"}, []string{"Duplicate Header"}},
		{"empty header", nil, map[string]string{"X-Trace": ""}, []string{"Empty Header Value"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := authProvider(t, nil)
			attrs := map[string]tftypes.Value{}
			if tc.creds != nil {
				attrs["credentials"] = strMap(tc.creds)
			}
			if tc.headers != nil {
				attrs["headers"] = strMap(tc.headers)
			}
			resp := configureProvider(t, p, attrs)
			text := diagText(resp.Diagnostics)
			if !resp.Diagnostics.HasError() {
				t.Fatal("want an error")
			}
			for _, w := range tc.want {
				if !strings.Contains(text, w) {
					t.Errorf("diagnostics lack %q:\n%s", w, text)
				}
			}
			assertNoSecrets(t, text, "no-colon-secret")
			if resp.ResourceData != nil {
				t.Error("no binding may be returned on error")
			}
		})
	}
}

func TestConfigure_UnknownCredentials(t *testing.T) {
	p := authProvider(t, nil)
	unknownMap := tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, tftypes.UnknownValue)
	resp := configureProvider(t, p, map[string]tftypes.Value{"credentials": unknownMap})
	if !strings.Contains(diagText(resp.Diagnostics), "must be known") {
		t.Errorf("diagnostics = %s", diagText(resp.Diagnostics))
	}
	unknownElem := tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, map[string]tftypes.Value{
		"keyHeader": tftypes.NewValue(tftypes.String, tftypes.UnknownValue)})
	resp = configureProvider(t, authProvider(t, nil), map[string]tftypes.Value{"headers": unknownElem})
	if !strings.Contains(diagText(resp.Diagnostics), "must be known") {
		t.Errorf("diagnostics = %s", diagText(resp.Diagnostics))
	}
	nullElem := tftypes.NewValue(tftypes.Map{ElementType: tftypes.String}, map[string]tftypes.Value{
		"keyHeader": tftypes.NewValue(tftypes.String, nil)})
	resp = configureProvider(t, authProvider(t, nil), map[string]tftypes.Value{"credentials": nullElem})
	if !strings.Contains(diagText(resp.Diagnostics), "is null") {
		t.Errorf("diagnostics = %s", diagText(resp.Diagnostics))
	}
}

func TestConfigure_EnvFallbacks(t *testing.T) {
	p := authProvider(t, map[string]string{
		"OPENAPI_CREDENTIAL_KEYHEADER": "env-key",
		"OPENAPI_CREDENTIAL_BASICAUTH": "env:pw",
		"OPENAPI_HEADER_X_TRACE":       "env-trace",
		"OPENAPI_HEADER_X_TENANT":      "env-tenant",
	})
	resp := configureProvider(t, p, map[string]tftypes.Value{
		"credentials": strMap(map[string]string{"keyHeader": "hcl-key"}),
		"headers":     strMap(map[string]string{"x-TRACE": "hcl-trace"}),
	})
	b := bindingOf(t, resp)
	a := b.Client.auth
	wantCreds := map[string]string{"keyHeader": "hcl-key", "basicAuth": "env:pw"}
	wantHeaders := map[string]string{"x-trace": "hcl-trace", "x-tenant": "env-tenant"}
	if !reflect.DeepEqual(a.credentials, wantCreds) || !reflect.DeepEqual(a.headers, wantHeaders) {
		t.Errorf("credentials %v headers %v", a.credentials, a.headers)
	}
	if !a.specDriven() {
		t.Error("credentials configured: spec-driven expected")
	}

	// A malformed environment value is an error naming the variable, not the value.
	p = authProvider(t, map[string]string{"OPENAPI_CREDENTIAL_BASICAUTH": "env-no-colon"})
	resp = configureProvider(t, p, nil)
	text := diagText(resp.Diagnostics)
	if !strings.Contains(text, "OPENAPI_CREDENTIAL_BASICAUTH") {
		t.Errorf("diagnostics = %s", text)
	}
	assertNoSecrets(t, text, "env-no-colon")

	// An environment value for an unsupported scheme is an error too.
	p = authProvider(t, map[string]string{"OPENAPI_CREDENTIAL_OAUTH": "x"})
	resp = configureProvider(t, p, nil)
	if !strings.Contains(diagText(resp.Diagnostics), "Unsupported Security Scheme") {
		t.Errorf("diagnostics = %s", diagText(resp.Diagnostics))
	}
}

func TestConfigure_EnvCollisionIgnored(t *testing.T) {
	path := writeSpec(t, `openapi: "3.0.3"
info: {title: t, version: "1"}
components:
  securitySchemes:
    api-key: {type: apiKey, in: header, name: X-A}
    api_key: {type: apiKey, in: header, name: X-B}
    other: {type: apiKey, in: header, name: X-C}
paths: {}
`)
	p := newTestProvider(t, map[string]string{
		"OPENAPI_SPEC": path, "OPENAPI_URL": "http://x.invalid",
		"OPENAPI_CREDENTIAL_API_KEY": "ambiguous", "OPENAPI_CREDENTIAL_OTHER": "o",
	})
	b := bindingOf(t, configureProvider(t, p, nil))
	if want := map[string]string{"other": "o"}; !reflect.DeepEqual(b.Client.auth.credentials, want) {
		t.Errorf("credentials = %v, want %v", b.Client.auth.credentials, want)
	}
}

func TestConfigure_NoCredentialKeepsTokenBehaviour(t *testing.T) {
	p := authProvider(t, map[string]string{"OPENAPI_TOKEN": "legacy-tok"})
	b := bindingOf(t, configureProvider(t, p, nil))
	if b.Client.auth.active() || b.Client.auth.specDriven() {
		t.Error("no credential or header: compatibility mode expected")
	}
}

func TestConfigure_ManifestModeBindsVariablesToService(t *testing.T) {
	manifest := writeManifest(t, map[string]string{"alpha": "acc_alpha.yaml", "beta": "acc_beta.yaml"}, nil)
	env := map[string]string{
		"OPENAPI_MANIFEST":              manifest,
		"OPENAPI_ALPHA_URL":             "http://alpha.invalid",
		"OPENAPI_BETA_URL":              "http://beta.invalid",
		"OPENAPI_CREDENTIAL_KEY":        "global-key",
		"OPENAPI_HEADER_X_TENANT":       "global-tenant",
		"OPENAPI_ALPHA_CREDENTIAL_KEY":  "alpha-key",
		"OPENAPI_ALPHA_HEADER_X_TENANT": "alpha-tenant",
		"OPENAPI_BETA_HEADER_X_TENANT":  "beta-tenant-ignored",
	}
	p := newTestProvider(t, env)
	b := bindingOf(t, configureProvider(t, p, map[string]tftypes.Value{"service": str("alpha")}))
	if !reflect.DeepEqual(b.Client.auth.credentials, map[string]string{"key": "alpha-key"}) ||
		!reflect.DeepEqual(b.Client.auth.headers, map[string]string{"x-tenant": "alpha-tenant"}) {
		t.Errorf("alpha: %v %v", b.Client.auth.credentials, b.Client.auth.headers)
	}

	// beta does not declare X-Tenant: global and alpha variables never reach it.
	p = newTestProvider(t, env)
	b = bindingOf(t, configureProvider(t, p, map[string]tftypes.Value{"service": str("beta")}))
	if len(b.Client.auth.credentials) != 0 || len(b.Client.auth.headers) != 0 {
		t.Errorf("beta: %v %v", b.Client.auth.credentials, b.Client.auth.headers)
	}

	// Header names resolve against the bound service only.
	p = newTestProvider(t, env)
	resp := configureProvider(t, p, map[string]tftypes.Value{
		"service": str("beta"), "headers": strMap(map[string]string{"X-Tenant": "t"})})
	text := diagText(resp.Diagnostics)
	if !strings.Contains(text, "Undeclared Header") || !strings.Contains(text, `service "beta"`) ||
		!strings.Contains(text, "Declared header parameters: X-Region.") {
		t.Errorf("diagnostics = %s", text)
	}
}

func TestConfigure_ClaimTellsCredentialsApart(t *testing.T) {
	p := authProvider(t, nil)
	first := configureProvider(t, p, map[string]tftypes.Value{
		"credentials": strMap(map[string]string{"keyHeader": "claim-first-key"})})
	bindingOf(t, first)
	same := configureProvider(t, p, map[string]tftypes.Value{
		"credentials": strMap(map[string]string{"keyHeader": "claim-first-key"})})
	bindingOf(t, same)
	other := configureProvider(t, p, map[string]tftypes.Value{
		"credentials": strMap(map[string]string{"keyHeader": "claim-second-key"})})
	if !strings.Contains(diagText(other.Diagnostics), "Provider Process Already Configured") {
		t.Errorf("diagnostics = %s", diagText(other.Diagnostics))
	}
	assertNoSecrets(t, diagText(other.Diagnostics), "claim-first-key", "claim-second-key")
	headers := configureProvider(t, p, map[string]tftypes.Value{
		"credentials": strMap(map[string]string{"keyHeader": "claim-first-key"}),
		"headers":     strMap(map[string]string{"X-Trace": "t"})})
	if !headers.Diagnostics.HasError() {
		t.Error("a different header configuration must be refused")
	}
}

func TestConfigure_LogsNoCredentialValues(t *testing.T) {
	p := authProvider(t, map[string]string{"OPENAPI_CREDENTIAL_KEYQUERY": "env-query-secret"})
	var buf bytes.Buffer
	ctx := tflogtest.RootLogger(t.Context(), &buf)
	var schemaResp provider.SchemaResponse
	p.Schema(ctx, provider.SchemaRequest{}, &schemaResp)
	objType, ok := schemaResp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	if !ok {
		t.Fatal("provider schema is not an object")
	}
	values := map[string]tftypes.Value{}
	for name, typ := range objType.AttributeTypes {
		values[name] = tftypes.NewValue(typ, nil)
	}
	values["credentials"] = strMap(map[string]string{"basicAuth": "u:hcl-basic-secret"})
	var resp provider.ConfigureResponse
	p.Configure(ctx, provider.ConfigureRequest{Config: tfsdk.Config{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(objType, values),
	}}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Configure: %s", diagText(resp.Diagnostics))
	}
	logs := buf.String()
	if !strings.Contains(logs, "basicAuth") || !strings.Contains(logs, "keyQuery") {
		t.Errorf("log should name the configured schemes: %s", logs)
	}
	assertNoSecrets(t, logs, "env-query-secret", "hcl-basic-secret")
}

func TestProviderSchema_SecretsAreSensitive(t *testing.T) {
	p := authProvider(t, nil)
	var resp provider.SchemaResponse
	p.Schema(t.Context(), provider.SchemaRequest{}, &resp)
	for _, name := range []string{"credentials", "headers", "token"} {
		a, ok := resp.Schema.Attributes[name]
		if !ok || !a.IsSensitive() || !a.IsOptional() {
			t.Errorf("%s must be an optional sensitive attribute", name)
		}
	}
}

func TestPrepare_SlotCollisionsUnsatisfiable(t *testing.T) {
	schemes := testSchemes()
	schemes["hkey2"] = &spec.SecurityScheme{Name: "hkey2", Kind: spec.SchemeAPIKey,
		In: spec.APIKeyInHeader, Param: "x-api-KEY", Declared: "apiKey in header"}
	schemes["qkey2"] = &spec.SecurityScheme{Name: "qkey2", Kind: spec.SchemeAPIKey,
		In: spec.APIKeyInQuery, Param: "API_KEY", Declared: "apiKey in query"}
	schemes["ckey2"] = &spec.SecurityScheme{Name: "ckey2", Kind: spec.SchemeAPIKey,
		In: spec.APIKeyInCookie, Param: "Session", Declared: "apiKey in cookie"}
	creds := map[string]string{}
	for name := range schemes {
		creds[name] = "v-" + name
	}
	delete(creds, "oauth")
	creds["basic"] = "u:p"
	a := &authSettings{schemes: schemes, credentials: creds}
	for _, tc := range []struct {
		alt  spec.SecurityRequirement
		slot string
	}{
		{spec.SecurityRequirement{"hkey", "hkey2"}, `schemes "hkey", "hkey2" all write the header "x-api-key"`},
		{spec.SecurityRequirement{"qkey", "qkey2"}, `the query parameter "api_key"`},
		{spec.SecurityRequirement{"ckey", "ckey2"}, `the cookie "session"`},
		{spec.SecurityRequirement{"basic", "bearer"}, `the header "authorization"`},
	} {
		// Repeated runs give the same answer: no map-order dependence.
		for range 20 {
			_, err := a.prepare(opCreate, op(tc.alt))
			if err == nil || !strings.Contains(err.Error(), tc.slot) {
				t.Fatalf("%v: err = %v, want %q", tc.alt, err, tc.slot)
			}
		}
		got, err := a.prepare(opCreate, op(tc.alt, spec.SecurityRequirement{"hkey"}))
		if err != nil || got.headers["X-API-Key"] != "v-hkey" || len(got.query) != 0 || got.basic != nil {
			t.Errorf("%v: fallback = %+v, %v", tc.alt, got, err)
		}
	}
}

func TestConfigure_HeaderClashesWithAPIKeyCredential(t *testing.T) {
	path := writeSpec(t, `openapi: "3.0.3"
info: {title: t, version: "1"}
components:
  securitySchemes:
    key: {type: apiKey, in: header, name: X-Api-Key}
paths:
  /things/:
    post:
      parameters:
        - {name: x-api-key, in: header, schema: {type: string}}
      requestBody:
        content:
          application/json:
            schema: {type: object, properties: {name: {type: string}}}
      responses: {"201": {description: ok}}
  /things/{id}/:
    get:
      responses:
        "200":
          content:
            application/json:
              schema: {type: object, properties: {id: {type: integer, readOnly: true}, name: {type: string}}}
`)
	env := map[string]string{"OPENAPI_SPEC": path, "OPENAPI_URL": "http://x.invalid"}
	resp := configureProvider(t, newTestProvider(t, env), map[string]tftypes.Value{
		"credentials": strMap(map[string]string{"key": "clash-key"}),
		"headers":     strMap(map[string]string{"X-API-KEY": "clash-header"}),
	})
	text := diagText(resp.Diagnostics)
	if !strings.Contains(text, "Header Conflicts With a Credential") || !strings.Contains(text, `"key"`) {
		t.Errorf("diagnostics = %s", text)
	}
	assertNoSecrets(t, text, "clash-key", "clash-header")
	// Either one alone is accepted.
	bindingOf(t, configureProvider(t, newTestProvider(t, env), map[string]tftypes.Value{
		"headers": strMap(map[string]string{"X-API-KEY": "h"})}))
}

func TestAuthSettings_SecretForms(t *testing.T) {
	secret := `a"b\c/d e&<f>`
	a := &authSettings{token: secret}
	got := a.secrets()
	for _, want := range []string{secret, `a%22b%5Cc%2Fd+e%26%3Cf%3E`, `a%22b%5Cc%2Fd%20e&%3Cf%3E`,
		`a\"b\\c/d e&<f>`, `a\"b\\c/d e&<f>`} {
		found := false
		for _, s := range got {
			found = found || s == want
		}
		if !found {
			t.Errorf("secrets %q lack %q", got, want)
		}
	}
	// A JSON error body echoing the secret is scrubbed in every form.
	body := []byte(`{"detail":"` + `a\"b\\c/d e&<f>` + `","q":"a%22b%5Cc%2Fd+e%26%3Cf%3E"}`)
	text := errorBody(body, got...)
	logged := string(redactJSON(body, got...))
	for _, out := range []string{text, logged} {
		if strings.Contains(out, `b\\c`) || strings.Contains(out, "%5Cc") || strings.Contains(out, `b\c`) {
			t.Errorf("secret survived: %s", out)
		}
	}
}
