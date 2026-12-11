package spec

import (
	"strings"
	"testing"
)

// keyedSpec returns a single-resource spec whose item schema has the given extra schema-level
// lines (indented as schema keys) and properties.
func keyedSpec(schemaLines, properties string) string {
	return controlSpec(`
  /things/:
    post:
      requestBody:
        content:
          application/json:
            schema:
              type: object
              properties:
                slug: {type: string}
                name: {type: string}
      responses: {"201": {description: OK}}
  /things/{slug}/:
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                type: object` + schemaLines + `
                properties:` + properties + `
`)
}

func TestPrimaryKey_SingleField(t *testing.T) {
	specs := mustDiscover(t, parseSpec(t, keyedSpec(`
                x-primary-key: slug`, `
                  id: {type: integer, readOnly: true}
                  slug: {type: string}
                  name: {type: string}`)))
	if len(specs) != 1 {
		t.Fatalf("got %d resources", len(specs))
	}
	s := specs[0]
	if s.IDField != "slug" || s.IDPathParam != "slug" {
		t.Errorf("IDField = %q, IDPathParam = %q, want slug/slug", s.IDField, s.IDPathParam)
	}
	fields := fieldsByName(s.Fields)
	if f := fields["slug"]; !f.IsID || !f.PrimaryKey || !f.Writable {
		t.Errorf("slug: IsID=%v PrimaryKey=%v Writable=%v, want true/true/true", f.IsID, f.PrimaryKey, f.Writable)
	}
	if f := fields["id"]; f.IsID || f.PrimaryKey {
		t.Errorf("id must be an ordinary attribute, got IsID=%v PrimaryKey=%v", f.IsID, f.PrimaryKey)
	}
}

func TestPrimaryKey_FromReferencedSchema(t *testing.T) {
	specs := mustDiscover(t, parseSpec(t, controlSpec(`
  /things/{code}/:
    get:
      responses:
        "200":
          description: OK
          content:
            application/json:
              schema:
                $ref: "#/components/schemas/Thing"
components:
  schemas:
    Thing:
      type: object
      x-primary-key: code
      properties:
        code: {type: integer, readOnly: true}
        name: {type: string}
`)))
	if len(specs) != 1 || specs[0].IDField != "code" {
		t.Fatalf("got %+v", specs)
	}
	if f := fieldsByName(specs[0].Fields)["code"]; !f.IsID || f.Writable {
		t.Errorf("code: IsID=%v Writable=%v, want true/false", f.IsID, f.Writable)
	}
}

func TestPrimaryKey_HonoursFieldName(t *testing.T) {
	specs := mustDiscover(t, parseSpec(t, keyedSpec(`
                x-primary-key: slug`, `
                  slug: {type: string, x-tf-field-name: handle}
                  id: {type: integer, x-tf-field-name: number}
                  name: {type: string, x-tf-field-name: id}`)))
	s := specs[0]
	if s.IDField != "handle" {
		t.Errorf("IDField = %q, want handle", s.IDField)
	}
	fields := fieldsByName(s.Fields)
	if f := fields["handle"]; f == nil || !f.IsID || f.OASName != "slug" {
		t.Errorf("handle = %+v", f)
	}
	// With a declared key, a property may be renamed to or from "id".
	if f := fields["id"]; f == nil || f.IsID || f.OASName != "name" {
		t.Errorf("id = %+v, want the ordinary renamed property name", f)
	}
	if f := fields["number"]; f == nil || f.IsID || f.OASName != "id" {
		t.Errorf("number = %+v", f)
	}
}

func TestPrimaryKey_ExplicitID(t *testing.T) {
	specs := mustDiscover(t, parseSpec(t, keyedSpec(`
                x-primary-key: id`, `
                  id: {type: string, readOnly: true}
                  name: {type: string}`)))
	if specs[0].IDField != "id" || !fieldsByName(specs[0].Fields)["id"].PrimaryKey {
		t.Errorf("got %+v", specs[0])
	}
}

func TestPrimaryKey_AbsentKeepsIDFallback(t *testing.T) {
	specs := mustDiscover(t, parseSpec(t, keyedSpec("", `
                  id: {type: integer, readOnly: true}
                  slug: {type: string}`)))
	f := fieldsByName(specs[0].Fields)["id"]
	if specs[0].IDField != "id" || !f.IsID || f.PrimaryKey {
		t.Errorf("IDField = %q, id = %+v", specs[0].IDField, f)
	}
}

// TestPrimaryKey_NoIdentityKeepsTodayBehaviour records the behaviour kept for a flat resource with
// neither x-primary-key nor an id property: it is still registered, with IDField "id" and no
// identity field, and fails at read time with a missing-ID error.
func TestPrimaryKey_NoIdentityKeepsTodayBehaviour(t *testing.T) {
	specs := mustDiscover(t, parseSpec(t, keyedSpec("", `
                  slug: {type: string}
                  name: {type: string}`)))
	if len(specs) != 1 || specs[0].IDField != "id" {
		t.Fatalf("got %+v", specs)
	}
	for _, f := range specs[0].Fields {
		if f.IsID {
			t.Errorf("%s must not be the identity", f.Name)
		}
	}
}

func TestPrimaryKey_Errors(t *testing.T) {
	props := `
                  id: {type: integer, readOnly: true}
                  slug: {type: string}
                  ratio: {type: number}
                  flag: {type: boolean}
                  meta: {type: object, properties: {a: {type: string}}}
                  tags: {type: array, items: {type: string}}
                  blob: {description: anything}`
	tests := []struct {
		name  string
		value string
		want  []string
	}{
		{"missing property", "nope", []string{`x-primary-key "nope" names no property of the item schema`, `"slug"`}},
		{"number", "ratio", []string{`x-primary-key "ratio": the identity property must have type string or integer, got number`}},
		{"boolean", "flag", []string{`got boolean`}},
		{"object", "meta", []string{`got object`}},
		{"array", "tags", []string{`got array`}},
		{"untyped", "blob", []string{`got untyped (no declared type)`}},
		{"integer value", "5", []string{`x-primary-key must be a string naming a property`, `"5"`}},
		{"sequence value", "[slug]", []string{`x-primary-key must be a string naming a property`, `a sequence`}},
		{"mapping value", "{name: slug}", []string{`x-primary-key must be a string`, `a mapping`}},
		{"empty", `""`, []string{`x-primary-key must name a property of the item schema, got an empty string`}},
		{"braces with two identity placeholders", `"{slug}:{name}"`, []string{
			`placeholders {slug}, {name} are not parent path parameters; only one placeholder may name the identity property`}},
		{"braces naming no property", `"{nope}"`, []string{`x-primary-key "nope" names no property`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := append([]string{`resource "thing" (/things/{slug}/)`}, tt.want...)
			assertDiscoveryError(t, keyedSpec(`
                x-primary-key: `+tt.value, props), want...)
		})
	}
}

func TestPrimaryKey_NotCheckedOnExcludedResource(t *testing.T) {
	doc := strings.Replace(keyedSpec(`
                x-primary-key: nope`, `
                  slug: {type: string}`), "  /things/{slug}/:\n", "  /things/{slug}/:\n    x-tf-exclude: true\n", 1)
	if specs := mustDiscover(t, parseSpec(t, doc)); len(specs) != 0 {
		t.Fatalf("got %d resources, want the excluded resource skipped", len(specs))
	}
}

func TestPrimaryKey_SinglePlaceholderEqualsSingleField(t *testing.T) {
	specs := mustDiscover(t, parseSpec(t, keyedSpec(`
                x-primary-key: "{slug}"`, `
                  slug: {type: string}`)))
	s := specs[0]
	if s.IDField != "slug" || s.ImportID != nil || s.ParentParams != nil {
		t.Errorf("IDField = %q, ImportID = %v, ParentParams = %v; want slug and the plain form",
			s.IDField, s.ImportID, s.ParentParams)
	}
}
