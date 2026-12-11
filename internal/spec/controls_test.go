package spec

import (
	"errors"
	"strings"
	"testing"
)

// --- happy paths ---------------------------------------------------------------------------------

func TestDiscoverResources_Controls(t *testing.T) {
	specs := mustDiscover(t, mustParseFixture(t, "controls.yaml"))

	var names []string
	byName := map[string]*ResourceSpec{}
	for _, s := range specs {
		names = append(names, s.SingularName)
		byName[s.SingularName] = s
	}
	// Sorted by final name; secrets, admins, jobs and tasks are excluded.
	want := []string{"content_delivery_network", "gizmo_device", "zone"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("resources = %v, want %v", names, want)
	}

	cdn := byName["content_delivery_network"]
	if cdn.PluralName != "content_delivery_networks" {
		t.Errorf("PluralName = %q, want content_delivery_networks", cdn.PluralName)
	}
	if cdn.ListPath != "/api/cdns/" || cdn.ItemPath != "/api/cdns/{id}/" {
		t.Errorf("paths = %q, %q; x-tf-name must not change the paths", cdn.ListPath, cdn.ItemPath)
	}
	if cdn.IDField != "id" {
		t.Errorf("IDField = %q, want id", cdn.IDField)
	}

	fields := fieldsByName(cdn.Fields)
	label := fields["label"]
	if label == nil {
		t.Fatalf("attribute label missing; got %v", attributeNames(cdn.Fields))
	}
	if label.OASName != "displayName" || !label.Required || !label.Writable || label.Computed {
		t.Errorf("label: OASName=%q Required=%v Writable=%v Computed=%v, want displayName/true/true/false",
			label.OASName, label.Required, label.Writable, label.Computed)
	}
	if _, ok := fields["display_name"]; ok {
		t.Error("automatic name display_name must be replaced by the override")
	}
	if f := fields["origin_host"]; f == nil || f.OASName != "originHost" {
		t.Errorf("origin_host keeps the automatic name, got %+v", f)
	}
	if id := fields["id"]; id == nil || !id.IsID {
		t.Errorf("id must stay the identifier, got %+v", id)
	}

	nested := fieldsByName(fields["settings"].Nested)
	if f := nested["ttl_seconds"]; f == nil || f.OASName != "cacheTTL" {
		t.Errorf("nested override: got %v", attributeNames(fields["settings"].Nested))
	}
	if f := nested["gzip"]; f == nil {
		t.Error("nested gzip missing")
	}

	item := fields["rules"].ItemSpec
	if item == nil {
		t.Fatal("rules item spec missing")
		return
	}
	if f := fieldsByName(item.Nested)["pattern"]; f == nil || f.OASName != "matchPath" {
		t.Errorf("array item override: got %v", attributeNames(item.Nested))
	}

	if s := byName["gizmo_device"]; s.PluralName != "gizmo_devices" || s.ListPath != "/api/gizmos/" {
		t.Errorf("gizmo_device: PluralName=%q ListPath=%q", s.PluralName, s.ListPath)
	}
}

func TestDiscoverResources_NameOnPostOperation(t *testing.T) {
	specs := mustDiscover(t, parseSpec(t, controlSpec(`
  /things/:
    post:
      x-tf-name: super_widget
      responses: {"201": {description: OK}}
  /things/{id}/:
`+okGet+`
`)))
	if len(specs) != 1 || specs[0].SingularName != "super_widget" || specs[0].PluralName != "super_widgets" {
		t.Fatalf("got %+v", specs)
	}
}

func TestDiscoverResources_AgreeingNames(t *testing.T) {
	specs := mustDiscover(t, parseSpec(t, controlSpec(`
  /things/:
    x-tf-name: gadget
    post:
      x-tf-name: gadget
      responses: {"201": {description: OK}}
  /things/{id}/:
    x-tf-name: gadget
`+okGet+`
`)))
	if len(specs) != 1 || specs[0].SingularName != "gadget" {
		t.Fatalf("got %+v", specs)
	}
}

func TestDiscoverResources_ExcludeOnEveryOperation(t *testing.T) {
	for _, method := range []string{"get", "post", "put", "patch", "delete"} {
		t.Run(method, func(t *testing.T) {
			specs := mustDiscover(t, parseSpec(t, controlSpec(`
  /things/:
    `+method+`:
      x-tf-exclude: true
      responses: {"200": {description: OK}}
  /things/{id}/:
`+okGet+`
`)))
			if len(specs) != 0 {
				t.Fatalf("x-tf-exclude on the %s operation: got %d resources", method, len(specs))
			}
		})
	}
}

// --- errors --------------------------------------------------------------------------------------

func TestDiscoverResources_ControlErrors(t *testing.T) {
	tests := []struct {
		name  string
		paths string
		want  []string
	}{
		{
			name: "exclude quoted string",
			paths: `
  /things/:
    x-tf-exclude: "true"
  /things/{id}/:
` + okGet,
			want: []string{`path "/things/"`, "path item", "x-tf-exclude must be the boolean true or false", `"true"`},
		},
		{
			name: "exclude integer on operation",
			paths: `
  /things/{id}/:
` + okGet + `
    delete:
      x-tf-exclude: 1
      responses: {"204": {description: OK}}
`,
			want: []string{`path "/things/{id}/"`, "delete operation", "x-tf-exclude must be the boolean"},
		},
		{
			name: "exclude mapping",
			paths: `
  /things/{id}/:
    x-tf-exclude: {value: true}
` + okGet,
			want: []string{"x-tf-exclude must be the boolean true or false, got a mapping"},
		},
		{
			name: "exclude invalid on unused path",
			paths: `
  /things/{id}/:
` + okGet + `
  /things/{id}/parts/{part}/:
    x-tf-exclude: yes
` + okGet,
			want: []string{`path "/things/{id}/parts/{part}/"`, "x-tf-exclude must be the boolean"},
		},
		{
			name: "name with upper case",
			paths: `
  /things/{id}/:
    x-tf-name: BadName
` + okGet,
			want: []string{`path "/things/{id}/"`, `x-tf-name "BadName" must match ^[a-z][a-z0-9_]*$`},
		},
		{
			name: "name with hyphen",
			paths: `
  /things/:
    post:
      x-tf-name: my-thing
      responses: {"201": {description: OK}}
  /things/{id}/:
` + okGet,
			want: []string{"post operation", `x-tf-name "my-thing" must match`},
		},
		{
			name: "name starting with a digit",
			paths: `
  /things/{id}/:
    x-tf-name: "1thing"
` + okGet,
			want: []string{`x-tf-name "1thing" must match`},
		},
		{
			name: "name empty",
			paths: `
  /things/{id}/:
    x-tf-name: ""
` + okGet,
			want: []string{`x-tf-name "" must match`},
		},
		{
			name: "name not a string",
			paths: `
  /things/{id}/:
    x-tf-name: 42
` + okGet,
			want: []string{"x-tf-name must be a string", `"42"`},
		},
		{
			name: "name on a get operation",
			paths: `
  /things/{id}/:
    get:
      x-tf-name: thing
` + okGetResponses,
			want: []string{`path "/things/{id}/"`, "get operation", "x-tf-name is only read on"},
		},
		{
			name: "name on an item post operation",
			paths: `
  /things/{id}/:
` + okGet + `
    post:
      x-tf-name: thing
      responses: {"200": {description: OK}}
`,
			want: []string{"post operation", "x-tf-name is only read on"},
		},
		{
			name: "conflicting names",
			paths: `
  /things/:
    x-tf-name: alpha
    post:
      x-tf-name: beta
      responses: {"201": {description: OK}}
  /things/{id}/:
` + okGet,
			want: []string{
				`resource "thing" (/things/{id}/)`, "conflicting x-tf-name values",
				`"alpha" on the path item /things/`, `"beta" on the post operation of /things/`,
			},
		},
		{
			name: "conflicting names on item path",
			paths: `
  /things/:
    x-tf-name: alpha
  /things/{id}/:
    x-tf-name: gamma
` + okGet,
			want: []string{"conflicting x-tf-name values", `"gamma" on the path item /things/{id}/`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertDiscoveryError(t, controlSpec(tt.paths), tt.want...)
		})
	}
}

func TestDiscoverResources_FieldNameErrors(t *testing.T) {
	tests := []struct {
		name       string
		properties string
		want       []string
	}{
		{
			name: "automatic collision",
			properties: `
        fooBar: {type: string}
        foo_bar: {type: string}`,
			want: []string{
				`resource "thing" (/things/{id}/)`,
				`properties "fooBar" and "foo_bar" of the resource schema both map to attribute "foo_bar"`,
				"set a distinct x-tf-field-name on one of them",
			},
		},
		{
			name: "override collision",
			properties: `
        title: {type: string}
        displayName: {type: string, x-tf-field-name: title}`,
			want: []string{`properties "title" and "displayName"`, `attribute "title"`, "x-tf-field-name"},
		},
		{
			name: "nested collision",
			properties: `
        settings:
          type: object
          properties:
            cacheTtl: {type: integer}
            ttl: {type: integer, x-tf-field-name: cache_ttl}`,
			want: []string{
				`properties "cacheTtl" and "ttl" of object "settings" both map to attribute "cache_ttl"`,
			},
		},
		{
			name: "invalid value",
			properties: `
        title: {type: string, x-tf-field-name: Title}`,
			want: []string{`resource "thing"`, `property "title"`, `x-tf-field-name "Title" must match`},
		},
		{
			name: "non-string value",
			properties: `
        title: {type: string, x-tf-field-name: true}`,
			want: []string{`property "title"`, "x-tf-field-name must be a string"},
		},
		{
			name: "invalid nested value",
			properties: `
        settings:
          type: object
          properties:
            ttl: {type: integer, x-tf-field-name: "ttl-seconds"}`,
			want: []string{`property "settings": property "ttl"`, `x-tf-field-name "ttl-seconds"`},
		},
		{
			name: "identifier renamed",
			properties: `
        id: {type: integer, x-tf-field-name: thing_id}`,
			want: []string{`property "id" is the resource identifier`, `remove x-tf-field-name "thing_id"`},
		},
		{
			name: "renamed to id",
			properties: `
        uuid: {type: string, x-tf-field-name: id}`,
			want: []string{`property "uuid": x-tf-field-name "id" is reserved for the resource identifier`},
		},
		{
			name: "renamed to timeouts",
			properties: `
        limits: {type: object, x-tf-field-name: timeouts}`,
			want: []string{`property "limits": x-tf-field-name "timeouts" is reserved`},
		},
		{
			name: "on array items",
			properties: `
        tags:
          type: array
          items: {type: string, x-tf-field-name: tag}`,
			want: []string{`property "tags": x-tf-field-name on an array items schema`},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assertDiscoveryError(t, controlSpec(`
  /things/{id}/:
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                type: object
                properties:`+strings.ReplaceAll(tt.properties, "\n", "\n          ")+`
`), tt.want...)
		})
	}
}

func TestDiscoverResources_FieldNameRenamedResourceLabel(t *testing.T) {
	assertDiscoveryError(t, controlSpec(`
  /things/{id}/:
    x-tf-name: gadget
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                type: object
                properties:
                  a_b: {type: string}
                  aB: {type: string}
`), `resource "gadget" (/things/{id}/)`)
}

func TestDiscoveryError_Labelled(t *testing.T) {
	withResource := &DiscoveryError{Resource: "widget", Path: "/w/{id}/", Msg: "boom"}
	if got, want := withResource.Error(), `resource "widget" (/w/{id}/): boom`; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if got, want := withResource.Labelled("compute"), `resource "compute/widget" (/w/{id}/): boom`; got != want {
		t.Errorf("Labelled() = %q, want %q", got, want)
	}
	pathOnly := &DiscoveryError{Path: "/w/", Msg: "boom"}
	if got, want := pathOnly.Error(), `path "/w/": boom`; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	if got, want := pathOnly.Labelled("compute"), `service "compute", path "/w/": boom`; got != want {
		t.Errorf("Labelled() = %q, want %q", got, want)
	}
}

// --- helpers -------------------------------------------------------------------------------------

// okGetResponses completes a get operation with a readable item schema.
const okGetResponses = `      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                type: object
                properties:
                  id: {type: integer, readOnly: true}
                  name: {type: string}`

// okGet is a get operation with a readable item schema, indented for a path item.
const okGet = `    get:
` + okGetResponses

// controlSpec wraps path items in a minimal OpenAPI document.
func controlSpec(paths string) string {
	return `
openapi: "3.0.3"
info:
  title: Controls
  version: "1"
paths:` + paths
}

// assertDiscoveryError asserts that discovery fails with a *DiscoveryError containing want.
func assertDiscoveryError(t *testing.T, doc string, want ...string) {
	t.Helper()
	specs, err := DiscoverResources(parseSpec(t, doc))
	if err == nil {
		t.Fatalf("expected an error, got %d resources", len(specs))
	}
	if specs != nil {
		t.Errorf("expected no resources with an error, got %d", len(specs))
	}
	var de *DiscoveryError
	if !errors.As(err, &de) {
		t.Errorf("error %T is not a *DiscoveryError: %v", err, err)
	}
	for _, w := range want {
		if !strings.Contains(err.Error(), w) {
			t.Errorf("error %q does not contain %q", err.Error(), w)
		}
	}
}

// attributeNames lists the attribute names of fields, for failure messages.
func attributeNames(fields []*FieldSpec) []string {
	names := make([]string, 0, len(fields))
	for _, f := range fields {
		names = append(names, f.Name)
	}
	return names
}
