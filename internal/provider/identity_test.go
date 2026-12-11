package provider

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

func TestFieldToResourceSchemaAttr_PrimaryKey(t *testing.T) {
	tests := []struct {
		name                         string
		field                        spec.FieldSpec
		required, optional, computed bool
		replaces                     bool
	}{
		{"server-assigned", spec.FieldSpec{Type: "integer", PrimaryKey: true}, false, false, true, false},
		{"client-assigned required", spec.FieldSpec{Type: "string", PrimaryKey: true, Writable: true, Required: true},
			true, false, false, true},
		{"client-assigned optional", spec.FieldSpec{Type: "string", PrimaryKey: true, Writable: true},
			false, true, true, true},
		// Without x-primary-key a writable id stays computed, as before.
		{"implicit writable id", spec.FieldSpec{Type: "string", Writable: true, Required: true}, false, false, true, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := tt.field
			f.Name, f.OASName, f.IsID = "key", "key", true
			got, ok := fieldToResourceSchemaAttr(&f).(schema.StringAttribute)
			if !ok {
				t.Fatalf("expected StringAttribute, got %T", fieldToResourceSchemaAttr(&f))
			}
			if got.Required != tt.required || got.Optional != tt.optional || got.Computed != tt.computed {
				t.Errorf("Required/Optional/Computed = %v/%v/%v, want %v/%v/%v",
					got.Required, got.Optional, got.Computed, tt.required, tt.optional, tt.computed)
			}
			var descs []string
			for _, m := range got.PlanModifiers {
				descs = append(descs, m.Description(t.Context()))
			}
			joined := strings.Join(descs, "|")
			if !strings.Contains(joined, "Once set to a non-null value, the value of this attribute in state will not change") {
				t.Errorf("missing UseNonNullStateForUnknown in %q", joined)
			}
			if hasReplace := strings.Contains(joined, "destroy and recreate"); hasReplace != tt.replaces {
				t.Errorf("RequiresReplace = %v, want %v (%q)", hasReplace, tt.replaces, joined)
			}
			if fieldToResourceAttrType(&f).String() != "basetypes.StringType" {
				t.Errorf("identity attr type = %v, want string", fieldToResourceAttrType(&f))
			}
		})
	}
}

func TestIdentityToAPI(t *testing.T) {
	intKey := &spec.FieldSpec{Name: "number", OASName: "serial", Type: "integer", IsID: true}
	body := map[string]any{"serial": "42"}
	if err := identityToAPI(body, intKey); err != nil || body["serial"] != int64(42) {
		t.Fatalf("got %v, %v; want int64 42", body["serial"], err)
	}
	body = map[string]any{"serial": "4x"}
	err := identityToAPI(body, intKey)
	if err == nil || !strings.Contains(err.Error(), `number is an integer property of the API; "4x" is not an integer`) {
		t.Fatalf("got %v", err)
	}
	strKey := &spec.FieldSpec{Name: "slug", OASName: "slug", Type: "string", IsID: true}
	body = map[string]any{"slug": "007"}
	if err := identityToAPI(body, strKey); err != nil || body["slug"] != "007" {
		t.Fatalf("string identity must pass unchanged, got %v, %v", body["slug"], err)
	}
	body = map[string]any{}
	if err := identityToAPI(body, intKey); err != nil || len(body) != 0 {
		t.Fatalf("absent identity must stay absent, got %v, %v", body, err)
	}
}

func TestNewWithEnv_PrimaryKeyErrorLabelled(t *testing.T) {
	body := strings.Replace(collidingFieldsSpec, "                properties:\n",
		"                x-primary-key: missing\n                properties:\n", 1)
	_, err := NewWithEnv("test", envMap(map[string]string{
		"OPENAPI_MANIFEST": writeSingleServiceManifest(t, body),
	}))
	want := `invalid OpenAPI spec: resource "compute/api_widget" (/api/widgets/{id}/): x-primary-key ` +
		`"missing" names no property of the item schema`
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("error = %v, want prefix %q", err, want)
	}
}

func TestNewWithEnv_PrimaryKeyRegistration(t *testing.T) {
	p := newTestProvider(t, map[string]string{"OPENAPI_SPEC": fixture("acc_keyed.yaml")})
	team := findResource(t, p, "openapi_team")
	if team.spec.IDField != "slug" {
		t.Errorf("team IDField = %q, want slug", team.spec.IDField)
	}
	if _, ok := team.tfSchema.Attributes["id"].(schema.Int64Attribute); !ok {
		t.Errorf("team id must be an ordinary computed integer, got %T", team.tfSchema.Attributes["id"])
	}
	token := findResource(t, p, "openapi_token")
	if token.spec.IDField != "number" || token.attrTypes["number"].String() != "basetypes.StringType" {
		t.Errorf("token IDField = %q, number type %v", token.spec.IDField, token.attrTypes["number"])
	}
}
