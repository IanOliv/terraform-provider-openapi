package provider

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
	"github.com/hashicorp/terraform-plugin-log/tflogtest"
)

const (
	globalToken  = "global-token-value"
	computeToken = "compute-token-value"
	networkToken = "network-token-value"
)

// mockAPI is an httptest server that counts requests and records Authorization headers.
type mockAPI struct {
	srv   *httptest.Server
	hits  atomic.Int32
	mu    sync.Mutex
	auths []string
}

func newMockAPI(t *testing.T, status int, body string) *mockAPI {
	t.Helper()
	m := &mockAPI{}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.hits.Add(1)
		m.mu.Lock()
		m.auths = append(m.auths, r.Header.Get("Authorization"))
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (self *mockAPI) authHeaders() []string {
	self.mu.Lock()
	defer self.mu.Unlock()
	return append([]string(nil), self.auths...)
}

// configureProvider runs Configure with the given provider block attributes; unset attributes
// are null.
func configureProvider(
	t *testing.T,
	p *OpenAPIProvider,
	attrs map[string]tftypes.Value,
) provider.ConfigureResponse {
	t.Helper()
	ctx := t.Context()
	var schemaResp provider.SchemaResponse
	p.Schema(ctx, provider.SchemaRequest{}, &schemaResp)
	objType, ok := schemaResp.Schema.Type().TerraformType(ctx).(tftypes.Object)
	if !ok {
		t.Fatal("provider schema is not an object")
	}
	values := make(map[string]tftypes.Value, len(objType.AttributeTypes))
	for name, typ := range objType.AttributeTypes {
		if v, ok := attrs[name]; ok {
			values[name] = v
			continue
		}
		values[name] = tftypes.NewValue(typ, nil)
	}
	req := provider.ConfigureRequest{Config: tfsdk.Config{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(objType, values),
	}}
	var resp provider.ConfigureResponse
	p.Configure(ctx, req, &resp)
	return resp
}

func str(v string) tftypes.Value { return tftypes.NewValue(tftypes.String, v) }

func bindingOf(t *testing.T, resp provider.ConfigureResponse) *serviceBinding {
	t.Helper()
	if resp.Diagnostics.HasError() {
		t.Fatalf("Configure: %v", resp.Diagnostics)
	}
	b, ok := resp.ResourceData.(*serviceBinding)
	if !ok || b == nil || b.Client == nil {
		t.Fatalf("ResourceData = %#v, want *serviceBinding with a client", resp.ResourceData)
	}
	ds, ok := resp.DataSourceData.(*serviceBinding)
	if !ok || ds != b {
		t.Fatal("DataSourceData must be the same binding as ResourceData")
	}
	return b
}

// diagText concatenates every diagnostic summary and detail.
func diagText(diags diag.Diagnostics) string {
	var b strings.Builder
	for _, d := range diags {
		b.WriteString(d.Summary())
		b.WriteString(" | ")
		b.WriteString(d.Detail())
		b.WriteString("\n")
	}
	return b.String()
}

func assertNoSecrets(t *testing.T, text string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(text, s) {
			t.Errorf("diagnostics leak %q: %s", s, text)
		}
	}
}

// --- provider Configure: legacy mode -------------------------------------------------------------

func TestConfigure_LegacyEnvFallbacks(t *testing.T) {
	p := newTestProvider(t, map[string]string{
		"OPENAPI_SPEC":     fixture("legacy.yaml"),
		"OPENAPI_URL":      "http://legacy.invalid",
		"OPENAPI_TOKEN":    globalToken,
		"OPENAPI_INSECURE": "true",
	})
	b := bindingOf(t, configureProvider(t, p, nil))
	if b.Service != "" || b.Client.host != "http://legacy.invalid" ||
		b.Client.token != globalToken || !b.Client.insecure {
		t.Errorf("unexpected binding: service=%q host=%q insecure=%v", b.Service, b.Client.host, b.Client.insecure)
	}
}

func TestConfigure_LegacyHCLWinsOverEnv(t *testing.T) {
	p := newTestProvider(t, map[string]string{
		"OPENAPI_SPEC":  fixture("legacy.yaml"),
		"OPENAPI_URL":   "http://env.invalid",
		"OPENAPI_TOKEN": globalToken,
	})
	b := bindingOf(t, configureProvider(t, p, map[string]tftypes.Value{
		"url":   str("http://hcl.invalid"),
		"token": str("hcl-token"),
	}))
	if b.Client.host != "http://hcl.invalid" || b.Client.token != "hcl-token" {
		t.Errorf("HCL values must win, got host=%q", b.Client.host)
	}
}

func TestConfigure_LegacyMissingURLMessageUnchanged(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("legacy.yaml")})
	resp := configureProvider(t, p, nil)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected error")
	}
	want := "Set the url in the provider configuration or use a non empty OPENAPI_URL."
	if resp.Diagnostics[0].Detail() != want {
		t.Errorf("detail = %q, want %q", resp.Diagnostics[0].Detail(), want)
	}
}

func TestConfigure_LegacyRejectsService(t *testing.T) {
	p := newTestProvider(t, map[string]string{
		"OPENAPI_SPEC": fixture("legacy.yaml"),
		"OPENAPI_URL":  "http://legacy.invalid",
	})
	for name, v := range map[string]tftypes.Value{
		"known":   str("compute"),
		"unknown": tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
	} {
		t.Run(name, func(t *testing.T) {
			resp := configureProvider(t, p, map[string]tftypes.Value{"service": v})
			if !resp.Diagnostics.HasError() || resp.ResourceData != nil {
				t.Fatal("expected error and no provider data")
			}
			if !strings.Contains(diagText(resp.Diagnostics), "only valid when OPENAPI_MANIFEST is set") {
				t.Errorf("unexpected diagnostics: %s", diagText(resp.Diagnostics))
			}
		})
	}
}

func TestConfigure_PrefixAndUntypedMismatchStillChecked(t *testing.T) {
	p := newTestProvider(t, map[string]string{
		"OPENAPI_MANIFEST":    fixture("manifest_one.yaml"),
		"OPENAPI_COMPUTE_URL": "http://compute.invalid",
	})
	resp := configureProvider(t, p, map[string]tftypes.Value{"prefix": str("acme")})
	if !strings.Contains(diagText(resp.Diagnostics), "Prefix Mismatch") {
		t.Errorf("expected prefix mismatch, got %s", diagText(resp.Diagnostics))
	}
	resp = configureProvider(t, p, map[string]tftypes.Value{"untyped_mode": str("error")})
	if !strings.Contains(diagText(resp.Diagnostics), "Untyped Mode Mismatch") {
		t.Errorf("expected untyped mismatch, got %s", diagText(resp.Diagnostics))
	}
}

// --- provider Configure: manifest mode -----------------------------------------------------------

func TestConfigure_ManifestSingleServiceDefault(t *testing.T) {
	p := newTestProvider(t, map[string]string{
		"OPENAPI_MANIFEST":    fixture("manifest_one.yaml"),
		"OPENAPI_COMPUTE_URL": "http://compute.invalid",
	})
	b := bindingOf(t, configureProvider(t, p, nil))
	if b.Service != "compute" || b.Client.host != "http://compute.invalid" {
		t.Errorf("binding = %q %q", b.Service, b.Client.host)
	}
}

func TestConfigure_ManifestServiceRequiredWithSeveralServices(t *testing.T) {
	p := newTestProvider(t, map[string]string{
		"OPENAPI_MANIFEST":    fixture("manifest_two.yaml"),
		"OPENAPI_COMPUTE_URL": "http://compute.invalid",
		"OPENAPI_URL":         "http://global.invalid",
	})
	resp := configureProvider(t, p, nil)
	text := diagText(resp.Diagnostics)
	if !resp.Diagnostics.HasError() || resp.ResourceData != nil {
		t.Fatal("expected error and no provider data")
	}
	if !strings.Contains(text, "Missing Service") || !strings.Contains(text, "compute, network") {
		t.Errorf("unexpected diagnostics: %s", text)
	}
}

func TestConfigure_ManifestUnknownService(t *testing.T) {
	p := newTestProvider(t, map[string]string{
		"OPENAPI_MANIFEST":    fixture("manifest_two.yaml"),
		"OPENAPI_STORAGE_URL": "http://storage.invalid",
	})
	resp := configureProvider(t, p, map[string]tftypes.Value{"service": str("storage")})
	text := diagText(resp.Diagnostics)
	if !resp.Diagnostics.HasError() || resp.ResourceData != nil {
		t.Fatal("expected error and no provider data")
	}
	for _, want := range []string{"Unknown Service", `"storage"`, "Known services: compute, network."} {
		if !strings.Contains(text, want) {
			t.Errorf("diagnostics %q do not contain %q", text, want)
		}
	}
	assertNoSecrets(t, text, "storage.invalid")
}

func TestConfigure_ManifestUnknownServiceValue(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_MANIFEST": fixture("manifest_two.yaml")})
	resp := configureProvider(t, p, map[string]tftypes.Value{
		"service": tftypes.NewValue(tftypes.String, tftypes.UnknownValue),
	})
	if !strings.Contains(diagText(resp.Diagnostics), "must be known") {
		t.Errorf("unexpected diagnostics: %s", diagText(resp.Diagnostics))
	}
}

func TestConfigure_ManifestPerServiceEnvFallbacks(t *testing.T) {
	env := map[string]string{
		"OPENAPI_MANIFEST":         fixture("manifest_two.yaml"),
		"OPENAPI_URL":              "http://global.invalid",
		"OPENAPI_TOKEN":            globalToken,
		"OPENAPI_INSECURE":         "true",
		"OPENAPI_COMPUTE_URL":      "http://compute.invalid",
		"OPENAPI_COMPUTE_TOKEN":    computeToken,
		"OPENAPI_NETWORK_URL":      "http://network.invalid",
		"OPENAPI_NETWORK_TOKEN":    networkToken,
		"OPENAPI_NETWORK_INSECURE": "true",
	}
	p := newTestProvider(t, env)

	compute := bindingOf(t, configureProvider(t, p, map[string]tftypes.Value{"service": str("compute")}))
	if compute.Service != "compute" || compute.Client.host != "http://compute.invalid" ||
		compute.Client.token != computeToken || compute.Client.insecure {
		t.Errorf("compute binding: host=%q insecure=%v", compute.Client.host, compute.Client.insecure)
	}
	// One provider process per provider configuration, as Terraform runs it.
	p = newTestProvider(t, env)
	network := bindingOf(t, configureProvider(t, p, map[string]tftypes.Value{"service": str("network")}))
	if network.Service != "network" || network.Client.host != "http://network.invalid" ||
		network.Client.token != networkToken || !network.Client.insecure {
		t.Errorf("network binding: host=%q insecure=%v", network.Client.host, network.Client.insecure)
	}
	if compute.Client == network.Client {
		t.Error("each provider configuration must build its own client")
	}

	// HCL values still win over the per-service environment.
	p = newTestProvider(t, env)
	hcl := bindingOf(t, configureProvider(t, p, map[string]tftypes.Value{
		"service": str("network"),
		"url":     str("http://hcl.invalid"),
		"token":   str("hcl-token"),
	}))
	if hcl.Client.host != "http://hcl.invalid" || hcl.Client.token != "hcl-token" {
		t.Errorf("HCL must win, got host=%q", hcl.Client.host)
	}
}

func TestConfigure_ManifestIgnoresGlobalURLAndToken(t *testing.T) {
	api := newMockAPI(t, http.StatusOK, `[]`)

	// Only the global URL is set: the provider must not use it.
	p := newTestProvider(t, map[string]string{
		"OPENAPI_MANIFEST": fixture("manifest_one.yaml"),
		"OPENAPI_URL":      api.srv.URL,
		"OPENAPI_TOKEN":    globalToken,
		"OPENAPI_INSECURE": "true",
	})
	resp := configureProvider(t, p, nil)
	text := diagText(resp.Diagnostics)
	if !resp.Diagnostics.HasError() || !strings.Contains(text, "OPENAPI_COMPUTE_URL") {
		t.Fatalf("expected missing OPENAPI_COMPUTE_URL, got %s", text)
	}
	assertNoSecrets(t, text, globalToken, api.srv.URL)

	// Per-service URL set, global token set: the token must not be sent.
	p = newTestProvider(t, map[string]string{
		"OPENAPI_MANIFEST":    fixture("manifest_one.yaml"),
		"OPENAPI_COMPUTE_URL": api.srv.URL,
		"OPENAPI_TOKEN":       globalToken,
		"OPENAPI_INSECURE":    "true",
	})
	b := bindingOf(t, configureProvider(t, p, nil))
	if b.Client.token != "" || b.Client.insecure {
		t.Error("global OPENAPI_TOKEN / OPENAPI_INSECURE must be ignored in manifest mode")
	}
	if _, err := b.Client.List(t.Context(), "/api/v1/vms/", time.Minute); err != nil {
		t.Fatalf("List: %v", err)
	}
	for _, h := range api.authHeaders() {
		if h != "" {
			t.Errorf("request carried Authorization %q, want none", h)
		}
	}
	if api.hits.Load() != 1 {
		t.Errorf("hits = %d, want 1", api.hits.Load())
	}
}

// --- resource and data source binding ------------------------------------------------------------

func findResource(t *testing.T, p *OpenAPIProvider, typeName string) *DynamicResource {
	t.Helper()
	for _, f := range p.Resources(t.Context()) {
		r, ok := f().(*DynamicResource)
		if ok && r.typeName == typeName {
			return r
		}
	}
	t.Fatalf("resource %s not registered", typeName)
	return nil
}

func findDataSource(t *testing.T, p *OpenAPIProvider, typeName string) *DynamicDataSource {
	t.Helper()
	for _, f := range p.DataSources(t.Context()) {
		d, ok := f().(*DynamicDataSource)
		if ok && d.typeName == typeName {
			return d
		}
	}
	t.Fatalf("data source %s not registered", typeName)
	return nil
}

// runResourceCRUD invokes every CRUD method with empty requests and returns their diagnostics.
func runResourceCRUD(t *testing.T, r *DynamicResource) []diag.Diagnostics {
	t.Helper()
	ctx := t.Context()
	var c resource.CreateResponse
	r.Create(ctx, resource.CreateRequest{}, &c)
	var rd resource.ReadResponse
	r.Read(ctx, resource.ReadRequest{}, &rd)
	var u resource.UpdateResponse
	r.Update(ctx, resource.UpdateRequest{}, &u)
	var d resource.DeleteResponse
	r.Delete(ctx, resource.DeleteRequest{}, &d)
	return []diag.Diagnostics{c.Diagnostics, rd.Diagnostics, u.Diagnostics, d.Diagnostics}
}

func TestResourceConfigure_ServiceMismatch(t *testing.T) {
	api := newMockAPI(t, http.StatusOK, `{}`)
	p := newTestProvider(t, map[string]string{"OPENAPI_MANIFEST": fixture("manifest_two.yaml")})
	client, err := NewClient(api.srv.URL, computeToken, false, "", "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	r := findResource(t, p, "openapi_net_vlan")

	var resp resource.ConfigureResponse
	r.Configure(t.Context(), resource.ConfigureRequest{
		ProviderData: &serviceBinding{Service: "compute", Client: client},
	}, &resp)
	text := diagText(resp.Diagnostics)
	if !resp.Diagnostics.HasError() {
		t.Fatal("expected mismatch error")
	}
	for _, want := range []string{
		`"openapi_net_vlan"`, `service "network"`, `bound to service "compute"`,
		"provider = openapi.<alias>", `service = "network"`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("diagnostics %q do not contain %q", text, want)
		}
	}
	assertNoSecrets(t, text, computeToken, api.srv.URL)
	if r.client != nil {
		t.Fatal("client must stay nil on mismatch")
	}

	for i, diags := range runResourceCRUD(t, r) {
		if !diags.HasError() || !strings.Contains(diagText(diags), "Unconfigured API Client") {
			t.Errorf("operation %d: expected unconfigured client error, got %s", i, diagText(diags))
		}
	}
	if api.hits.Load() != 0 {
		t.Errorf("mock API received %d requests, want 0", api.hits.Load())
	}
}

func TestResourceConfigure_MatchingServiceStoresClient(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_MANIFEST": fixture("manifest_two.yaml")})
	client, err := NewClient("http://network.invalid", "", false, "", "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	r := findResource(t, p, "openapi_net_vlan")
	var resp resource.ConfigureResponse
	r.Configure(t.Context(), resource.ConfigureRequest{
		ProviderData: &serviceBinding{Service: "network", Client: client},
	}, &resp)
	if resp.Diagnostics.HasError() || r.client != client {
		t.Fatalf("expected client to be stored, diags: %s", diagText(resp.Diagnostics))
	}
}

func TestResourceConfigure_LegacyBinding(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("legacy.yaml")})
	client, err := NewClient("http://legacy.invalid", "", false, "", "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	r := findResource(t, p, "openapi_widget")
	var resp resource.ConfigureResponse
	r.Configure(t.Context(), resource.ConfigureRequest{ProviderData: &serviceBinding{Client: client}}, &resp)
	if resp.Diagnostics.HasError() || r.client != client {
		t.Fatalf("legacy binding must be accepted: %s", diagText(resp.Diagnostics))
	}
}

func TestResourceConfigure_NilAndWrongProviderData(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("legacy.yaml")})
	r := findResource(t, p, "openapi_widget")

	var resp resource.ConfigureResponse
	r.Configure(t.Context(), resource.ConfigureRequest{}, &resp)
	if resp.Diagnostics.HasError() || r.client != nil {
		t.Fatal("nil provider data must be a no-op")
	}
	for _, diags := range runResourceCRUD(t, r) {
		if !strings.Contains(diagText(diags), "Unconfigured API Client") {
			t.Errorf("expected unconfigured client error, got %s", diagText(diags))
		}
	}

	r.Configure(t.Context(), resource.ConfigureRequest{ProviderData: "nope"}, &resp)
	if !strings.Contains(diagText(resp.Diagnostics), "Unexpected Resource Configure Type") {
		t.Errorf("unexpected diagnostics: %s", diagText(resp.Diagnostics))
	}
}

func TestDataSourceConfigure_ServiceMismatch(t *testing.T) {
	api := newMockAPI(t, http.StatusOK, `[]`)
	p := newTestProvider(t, map[string]string{"OPENAPI_MANIFEST": fixture("manifest_two.yaml")})
	client, err := NewClient(api.srv.URL, networkToken, false, "", "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	d := findDataSource(t, p, "openapi_compute_vms")

	var resp datasource.ConfigureResponse
	d.Configure(t.Context(), datasource.ConfigureRequest{
		ProviderData: &serviceBinding{Service: "network", Client: client},
	}, &resp)
	text := diagText(resp.Diagnostics)
	for _, want := range []string{
		`"openapi_compute_vms"`, `service "compute"`, `bound to service "network"`, "provider = openapi.<alias>",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("diagnostics %q do not contain %q", text, want)
		}
	}
	assertNoSecrets(t, text, networkToken, api.srv.URL)
	if d.client != nil {
		t.Fatal("client must stay nil on mismatch")
	}

	var read datasource.ReadResponse
	d.Read(t.Context(), datasource.ReadRequest{}, &read)
	if !strings.Contains(diagText(read.Diagnostics), "Unconfigured API Client") {
		t.Errorf("expected unconfigured client error, got %s", diagText(read.Diagnostics))
	}
	if api.hits.Load() != 0 {
		t.Errorf("mock API received %d requests, want 0", api.hits.Load())
	}

	d.Configure(t.Context(), datasource.ConfigureRequest{ProviderData: 42}, &resp)
	if !strings.Contains(diagText(resp.Diagnostics), "Unexpected Data Source Configure Type") {
		t.Errorf("unexpected diagnostics: %s", diagText(resp.Diagnostics))
	}
	d.Configure(t.Context(), datasource.ConfigureRequest{
		ProviderData: &serviceBinding{Service: "compute", Client: client},
	}, &datasource.ConfigureResponse{})
	if d.client != client {
		t.Error("matching service must store the client")
	}
}

// --- error body redaction ------------------------------------------------------------------------

func TestClientError_BodyRedacted(t *testing.T) {
	api := newMockAPI(t, http.StatusBadRequest,
		`{"detail": "bad request", "password": "hunter2", "nested": {"token": "tkn-123"}}`)
	client, err := NewClient(api.srv.URL, "", false, "", "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = client.Create(t.Context(), "/api/v1/vms/", map[string]any{"name": "a"})
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	assertNoSecrets(t, msg, "hunter2", "tkn-123")
	if !strings.Contains(msg, "HTTP 400") || !strings.Contains(msg, "<REDACTED>") ||
		!strings.Contains(msg, "bad request") {
		t.Errorf("unexpected error %q", msg)
	}
	if strings.Contains(msg, "\n") {
		t.Errorf("JSON error body must be compact, got %q", msg)
	}
}

func TestClientError_BodyTruncated(t *testing.T) {
	big := `{"password": "hunter2", "detail": "` + strings.Repeat("x", 10000) + `"}`
	api := newMockAPI(t, http.StatusInternalServerError, big)
	client, err := NewClient(api.srv.URL, "", false, "", "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = client.List(t.Context(), "/api/v1/vms/", time.Minute)
	if err == nil {
		t.Fatal("expected error")
	}
	msg := err.Error()
	assertNoSecrets(t, msg, "hunter2")
	if !strings.HasSuffix(msg, " ... (truncated)") {
		t.Errorf("error is not marked truncated: ...%q", msg[len(msg)-40:])
	}
	_, body, _ := strings.Cut(msg, "HTTP 500: ")
	body = strings.TrimSuffix(body, " ... (truncated)")
	if len(body) != maxErrorBodyBytes {
		t.Errorf("body length = %d, want %d", len(body), maxErrorBodyBytes)
	}
}

func TestErrorBody(t *testing.T) {
	if got := errorBody([]byte("  plain text  "), ""); got != "plain text" {
		t.Errorf("got %q", got)
	}
	if got := errorBody([]byte(`{"secret":"s","a":1}`), ""); got != `{"a":1,"secret":"<REDACTED>"}` {
		t.Errorf("got %q", got)
	}
	// A multi-byte rune straddling the limit is never split.
	text := strings.Repeat("a", maxErrorBodyBytes-1) + "é" + "tail"
	got := errorBody([]byte(text), "")
	if !utf8.ValidString(got) {
		t.Error("truncated body is not valid UTF-8")
	}
	if !strings.HasPrefix(got, strings.Repeat("a", maxErrorBodyBytes-1)+" ... (truncated)") {
		t.Errorf("unexpected truncation: %q", got[maxErrorBodyBytes-5:])
	}
}

// --- review hardening ----------------------------------------------------------------------------

func TestResourceImportState_NilClient(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("legacy.yaml")})
	r := findResource(t, p, "openapi_widget")
	var resp resource.ImportStateResponse
	r.ImportState(t.Context(), resource.ImportStateRequest{ID: "1"}, &resp)
	if !strings.Contains(diagText(resp.Diagnostics), "Unconfigured API Client") {
		t.Errorf("expected unconfigured client error, got %s", diagText(resp.Diagnostics))
	}
}

func TestRedactSensitiveKeys_NormalisedAndNested(t *testing.T) {
	body := []byte(`{
		"Password": "p1",
		"API-Key": "k1",
		"X_Api_Key": "k2",
		"refresh-token": "r1",
		"headers": {"Authorization": "Bearer abc", "Set-Cookie": "sid=1", "Accept": "json"},
		"Credentials": {"user": "u", "pass": "nested-secret"},
		"items": [{"Bearer": "b1"}, {"name": "keep"}]
	}`)
	got := errorBody(body, "")
	assertNoSecrets(t, got, "p1", "k1", "k2", "r1", "Bearer abc", "sid=1", "nested-secret", "b1")
	for _, want := range []string{`"Accept":"json"`, `"name":"keep"`, `"Credentials":"<REDACTED>"`} {
		if !strings.Contains(got, want) {
			t.Errorf("%q does not contain %q", got, want)
		}
	}
	logged := string(redactJSON(body, ""))
	assertNoSecrets(t, logged, "p1", "k1", "Bearer abc", "nested-secret")
}

func TestErrorBody_ScrubsOwnTokenFromAnyBody(t *testing.T) {
	const token = "tok-abc-123"
	cases := []string{
		"unauthorized: token tok-abc-123 is invalid",
		`{"detail": "bad token tok-abc-123", "echo": ["tok-abc-123"]}`,
		strings.Repeat("x", 5000) + token,
	}
	for _, body := range cases {
		got := errorBody([]byte(body), token)
		assertNoSecrets(t, got, token)
		if len(body) < maxErrorBodyBytes && !strings.Contains(got, "[REDACTED]") {
			t.Errorf("token not replaced in %q", got)
		}
	}
	if got := string(redactJSON([]byte("echo "+token), token)); strings.Contains(got, token) {
		t.Errorf("log redaction leaks the token: %q", got)
	}
	if got := errorBody([]byte("no token here"), ""); got != "no token here" {
		t.Errorf("empty token must not alter the body, got %q", got)
	}
}

func TestClientError_NonJSONBodyEchoingToken(t *testing.T) {
	const token = "s3cr3t-bearer"
	api := newMockAPI(t, http.StatusUnauthorized, "invalid credentials Bearer "+token)
	client, err := NewClient(api.srv.URL, token, false, "", "")
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = client.Create(t.Context(), "/api/v1/vms/", map[string]any{})
	if err == nil {
		t.Fatal("expected error")
	}
	assertNoSecrets(t, err.Error(), token)
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Errorf("unexpected error %q", err.Error())
	}
}

func TestConfigure_LogsRedactedURL(t *testing.T) {
	p := newTestProvider(t, map[string]string{
		"OPENAPI_MANIFEST":      fixture("manifest_one.yaml"),
		"OPENAPI_COMPUTE_URL":   "https://user:pw-secret@compute.invalid/v1?sig=query-secret#frag-secret",
		"OPENAPI_COMPUTE_TOKEN": computeToken,
	})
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
	var resp provider.ConfigureResponse
	p.Configure(ctx, provider.ConfigureRequest{Config: tfsdk.Config{
		Schema: schemaResp.Schema,
		Raw:    tftypes.NewValue(objType, values),
	}}, &resp)
	if resp.Diagnostics.HasError() {
		t.Fatalf("Configure: %s", diagText(resp.Diagnostics))
	}
	logs := buf.String()
	if !strings.Contains(logs, "https://compute.invalid/v1") {
		t.Errorf("log does not contain the redacted URL: %s", logs)
	}
	assertNoSecrets(t, logs, "pw-secret", "query-secret", "frag-secret", computeToken)
}

func TestConfigure_SecondDifferentConfigurationRefused(t *testing.T) {
	env := map[string]string{
		"OPENAPI_MANIFEST":      fixture("manifest_two.yaml"),
		"OPENAPI_COMPUTE_URL":   "http://compute.invalid",
		"OPENAPI_COMPUTE_TOKEN": computeToken,
		"OPENAPI_NETWORK_URL":   "http://network.invalid",
		"OPENAPI_NETWORK_TOKEN": networkToken,
	}
	p := newTestProvider(t, env)
	compute := map[string]tftypes.Value{"service": str("compute")}
	bindingOf(t, configureProvider(t, p, compute))
	// The same configuration again is harmless.
	bindingOf(t, configureProvider(t, p, compute))

	for name, attrs := range map[string]map[string]tftypes.Value{
		"other service":       {"service": str("network")},
		"same service, url":   {"service": str("compute"), "url": str("http://prod.invalid")},
		"same service, token": {"service": str("compute"), "token": str("other-token")},
	} {
		t.Run(name, func(t *testing.T) {
			resp := configureProvider(t, p, attrs)
			text := diagText(resp.Diagnostics)
			if !strings.Contains(text, "Provider Process Already Configured") || resp.ResourceData != nil {
				t.Fatalf("expected refusal, got %s", text)
			}
			assertNoSecrets(t, text, computeToken, networkToken, "other-token", ".invalid")
		})
	}
}
