package spec

import (
	"strings"
	"testing"
)

// onChangeSpec renders a resource whose item schema holds the given extra properties.
func onChangeSpec(props string) string {
	return `openapi: "3.0.3"
info: {title: t, version: "1"}
paths:
  /servers/:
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
  /servers/{id}/:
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
` + props
}

func TestOnChange_Valid(t *testing.T) {
	specs := mustDiscover(t, parseSpec(t, onChangeSpec(`
                  region: {type: string, x-immutable: true, x-tf-on-change: error}
                  zone: {type: string, x-immutable: true, x-tf-on-change: replace}
                  size: {type: integer, x-immutable: true}
                  settings:
                    type: object
                    properties:
                      tier: {type: string, x-immutable: true, x-tf-on-change: "error"}
                  disks:
                    type: array
                    items:
                      type: object
                      properties:
                        label: {type: boolean, x-immutable: "true", x-tf-on-change: error}
`)))
	if len(specs) != 1 {
		t.Fatalf("got %d resources", len(specs))
	}
	f := fieldsByName(specs[0].Fields)
	if !f["region"].RejectChange || f["zone"].RejectChange || f["size"].RejectChange {
		t.Errorf("region/zone/size RejectChange = %v/%v/%v, want true/false/false",
			f["region"].RejectChange, f["zone"].RejectChange, f["size"].RejectChange)
	}
	if !f["zone"].Immutable || !f["size"].Immutable {
		t.Error("x-immutable must stay set")
	}
	if !fieldsByName(f["settings"].Nested)["tier"].RejectChange {
		t.Error("nested object property must reject changes")
	}
	if !fieldsByName(f["disks"].ItemSpec.Nested)["label"].RejectChange {
		t.Error("property of a list item object must reject changes")
	}
}

func TestOnChange_Errors(t *testing.T) {
	cases := []struct {
		name  string
		props string
		want  string
	}{
		{"unknown value", `
                  region: {type: string, x-immutable: true, x-tf-on-change: reject}`,
			`property "region": x-tf-on-change must be "replace" or "error", got "reject"`},
		{"mapping value", `
                  region: {type: string, x-immutable: true, x-tf-on-change: {a: b}}`,
			`got a mapping`},
		{"not immutable", `
                  region: {type: string, x-tf-on-change: error}`,
			`property "region": x-tf-on-change applies only to a property with x-immutable: true`},
		{"immutable false", `
                  region: {type: string, x-immutable: false, x-tf-on-change: replace}`,
			`applies only to a property with x-immutable: true`},
		{"object", `
                  settings:
                    type: object
                    x-immutable: true
                    x-tf-on-change: error
                    properties:
                      tier: {type: string}`,
			`property "settings": x-tf-on-change is not supported on an object property`},
		{"array", `
                  tags:
                    type: array
                    x-immutable: true
                    x-tf-on-change: error
                    items: {type: string}`,
			`not supported on an array property`},
		{"array items", `
                  tags:
                    type: array
                    items: {type: string, x-immutable: true, x-tf-on-change: error}`,
			`property "tags[]": x-tf-on-change on an array items schema`},
		{"nested not immutable", `
                  settings:
                    type: object
                    properties:
                      tier: {type: string, x-tf-on-change: error}`,
			`property "settings.tier": x-tf-on-change applies only`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DiscoverResources(parseSpec(t, onChangeSpec(tc.props)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestOnChange_IdentityRejected(t *testing.T) {
	spec := strings.Replace(onChangeSpec(""), "id: {type: integer, readOnly: true}",
		"id: {type: integer, readOnly: true, x-immutable: true, x-tf-on-change: error}", 1)
	_, err := DiscoverResources(parseSpec(t, spec))
	if err == nil || !strings.Contains(err.Error(), `property "id" is the identity`) {
		t.Errorf("err = %v", err)
	}
}
