package spec

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pb33f/libopenapi"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3high "github.com/pb33f/libopenapi/datamodel/high/v3"
)

// parseSpec parses an inline YAML string into a document model.
func parseSpec(t *testing.T, yaml string) *libopenapi.DocumentModel[v3high.Document] {
	t.Helper()
	doc, err := libopenapi.NewDocument([]byte(yaml))
	if err != nil {
		t.Fatalf("NewDocument: %v", err)
	}
	model, err := doc.BuildV3Model()
	if err != nil {
		t.Fatalf("BuildV3Model: %v", err)
	}
	return model
}

// mustParseFixture loads a YAML file from testdata/ and parses it into a document model.
func mustParseFixture(t *testing.T, name string) *libopenapi.DocumentModel[v3high.Document] {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read testdata/%s: %v", name, err)
	}
	return parseSpec(t, string(b))
}

func fieldsByName(fields []*FieldSpec) map[string]*FieldSpec {
	m := make(map[string]*FieldSpec, len(fields))
	for _, f := range fields {
		m[f.Name] = f
	}
	return m
}

// mustDiscover runs DiscoverResources and fails the test on a discovery error.
func mustDiscover(t *testing.T, model *libopenapi.DocumentModel[v3high.Document]) []*ResourceSpec {
	t.Helper()
	specs, err := DiscoverResources(model)
	if err != nil {
		t.Fatalf("DiscoverResources: %v", err)
	}
	return specs
}

// mustBuildFieldSpecs runs buildFieldSpecs and fails the test on an error.
func mustBuildFieldSpecs(
	t *testing.T,
	schema *base.Schema,
	resourceName string,
	writeFields map[string]bool,
) []*FieldSpec {
	t.Helper()
	fields, err := buildFieldSpecs(schema, resourceName, writeFields)
	if err != nil {
		t.Fatalf("buildFieldSpecs: %v", err)
	}
	return fields
}

// mustBuildFieldSpec runs buildFieldSpec for a resource named "res" and fails the test on an
// error.
func mustBuildFieldSpec(
	t *testing.T,
	schema *base.Schema,
	name string,
	required, writable bool,
) *FieldSpec {
	t.Helper()
	f, err := buildFieldSpec(schema, "res", name, required, writable)
	if err != nil {
		t.Fatalf("buildFieldSpec: %v", err)
	}
	return f
}
