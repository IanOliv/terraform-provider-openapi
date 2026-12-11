package spec

import (
	"reflect"
	"testing"
)

func TestDiscoverSecuritySchemes_Classification(t *testing.T) {
	schemes := DiscoverSecuritySchemes(mustParseFixture(t, "security.yaml"))
	cases := []struct {
		name     string
		kind     SchemeKind
		in       string
		param    string
		declared string
	}{
		{"bearerAuth", SchemeBearer, "", "", "http bearer"},
		{"basicAuth", SchemeBasic, "", "", "http basic"},
		{"digestAuth", SchemeUnsupported, "", "", "http digest"},
		{"apiKeyHeader", SchemeAPIKey, APIKeyInHeader, "X-API-Key", "apiKey in header"},
		{"apiKeyQuery", SchemeAPIKey, APIKeyInQuery, "api_key", "apiKey in query"},
		{"apiKeyCookie", SchemeAPIKey, APIKeyInCookie, "session", "apiKey in cookie"},
		{"apiKeyNoName", SchemeUnsupported, "", "", "apiKey without name"},
		{"apiKeyBadIn", SchemeUnsupported, "", "", "apiKey in body"},
		{"oauth", SchemeUnsupported, "", "", "oauth2"},
		{"oidc", SchemeUnsupported, "", "", "openIdConnect"},
		{"mtls", SchemeUnsupported, "", "", "mutualTLS"},
	}
	if len(schemes) != len(cases) {
		t.Fatalf("got %d schemes, want %d", len(schemes), len(cases))
	}
	for _, tc := range cases {
		s, ok := schemes[tc.name]
		if !ok {
			t.Errorf("%s: missing", tc.name)
			continue
		}
		if s.Name != tc.name || s.Kind != tc.kind || s.In != tc.in || s.Param != tc.param ||
			s.Declared != tc.declared {
			t.Errorf("%s = %+v, want kind %s in %q param %q declared %q",
				tc.name, s, tc.kind, tc.in, tc.param, tc.declared)
		}
		if s.Supported() != (tc.kind != SchemeUnsupported) {
			t.Errorf("%s: Supported() = %v", tc.name, s.Supported())
		}
	}
}

func TestDiscoverSecuritySchemes_NoComponents(t *testing.T) {
	schemes := DiscoverSecuritySchemes(mustParseFixture(t, "widgets.yaml"))
	if len(schemes) != 0 {
		t.Errorf("got %v, want none", schemes)
	}
	if got := DiscoverSecuritySchemes(nil); len(got) != 0 {
		t.Errorf("nil model: got %v", got)
	}
	var none *SecurityScheme
	if none.Supported() {
		t.Error("a nil scheme must not be supported")
	}
}

func TestDiscoverResources_OperationAuth(t *testing.T) {
	specs := mustDiscover(t, mustParseFixture(t, "security.yaml"))
	if len(specs) != 1 {
		t.Fatalf("got %d resources, want 1", len(specs))
	}
	auth := specs[0].Auth
	if auth == nil {
		t.Fatal("Auth is nil")
	}

	// list: security: [] replaces the root requirement; path-level header only, Accept skipped.
	want := &OperationAuth{Method: "GET", Path: "/widgets/",
		Headers: []HeaderParam{{Name: "X-Trace"}}}
	if !reflect.DeepEqual(auth.List, want) {
		t.Errorf("List = %+v, want %+v", auth.List, want)
	}

	// create: basic OR anonymous; the operation overrides X-Trace by case-insensitive name and
	// adds the $ref'd X-Tenant; Content-Type, Authorization and query parameters are skipped.
	want = &OperationAuth{Method: "POST", Path: "/widgets/",
		Security: []SecurityRequirement{{"basicAuth"}, {}},
		Headers:  []HeaderParam{{Name: "X-Tenant", Required: true}, {Name: "x-trace", Required: true}}}
	if !reflect.DeepEqual(auth.Create, want) {
		t.Errorf("Create = %+v, want %+v", auth.Create, want)
	}

	// read: the root requirement, OR across alternatives, AND within the second.
	want = &OperationAuth{Method: "GET", Path: "/widgets/{id}/",
		Security: []SecurityRequirement{{"bearerAuth"}, {"apiKeyHeader", "apiKeyQuery"}}}
	if !reflect.DeepEqual(auth.Read, want) {
		t.Errorf("Read = %+v, want %+v", auth.Read, want)
	}

	// update: PUT is used when there is no PATCH; declared order within the alternative.
	want = &OperationAuth{Method: "PUT", Path: "/widgets/{id}/",
		Security: []SecurityRequirement{{"oauth", "apiKeyCookie"}}}
	if !reflect.DeepEqual(auth.Update, want) {
		t.Errorf("Update = %+v, want %+v", auth.Update, want)
	}

	want = &OperationAuth{Method: "DELETE", Path: "/widgets/{id}/"}
	if !reflect.DeepEqual(auth.Delete, want) {
		t.Errorf("Delete = %+v, want %+v", auth.Delete, want)
	}
	if n := len(auth.Operations()); n != 5 {
		t.Errorf("Operations() has %d entries, want 5", n)
	}
}

func TestDiscoverResources_NoAuthWithoutDeclarations(t *testing.T) {
	for _, specs := range [][]*ResourceSpec{
		mustDiscover(t, mustParseFixture(t, "widgets.yaml")),
		mustDiscover(t, mustParseFixture(t, "nested.yaml")),
	} {
		for _, s := range specs {
			if s.Auth != nil {
				t.Errorf("%s: Auth = %+v, want nil", s.SingularName, s.Auth)
			}
		}
	}
	var none *ResourceAuth
	if none.Operations() != nil {
		t.Error("nil ResourceAuth must have no operations")
	}
}

func TestDiscoverResources_OnlyRootSecurity(t *testing.T) {
	model := parseSpec(t, `
openapi: "3.0.3"
info: {title: t, version: "1"}
security:
  - key: []
components:
  securitySchemes:
    key: {type: apiKey, in: header, name: X-Key}
paths:
  /things/:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                name: {type: string}
      responses:
        "201": {description: ok}
  /things/{id}/:
    get:
      responses:
        "200":
          content:
            application/json:
              schema:
                type: object
                properties:
                  id: {type: integer, readOnly: true}
                  name: {type: string}
    patch:
      responses:
        "200": {description: ok}
`)
	specs := mustDiscover(t, model)
	if len(specs) != 1 || specs[0].Auth == nil {
		t.Fatalf("specs = %+v", specs)
	}
	auth := specs[0].Auth
	if auth.List != nil || auth.Delete != nil {
		t.Errorf("absent operations must be nil: %+v", auth)
	}
	for _, op := range []*OperationAuth{auth.Create, auth.Read, auth.Update} {
		if !reflect.DeepEqual(op.Security, []SecurityRequirement{{"key"}}) {
			t.Errorf("%s %s: Security = %v", op.Method, op.Path, op.Security)
		}
	}
	if auth.Update.Method != "PATCH" {
		t.Errorf("Update method = %s, want PATCH", auth.Update.Method)
	}
}
