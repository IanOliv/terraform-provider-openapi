package spec

import (
	"fmt"
	"strings"

	"github.com/pb33f/libopenapi/datamodel/high/base"
	yaml "go.yaml.in/yaml/v4"
)

// extPrimaryKey names the property that identifies a resource, see ADR 0008.
const extPrimaryKey = "x-primary-key"

// primaryKey reads x-primary-key from the item schema of a resource. It returns the OAS name of
// the identity property and true when the extension is set, and an error when its value is not a
// string or names no property of the schema.
func primaryKey(schema *base.Schema) (string, bool, error) {
	if schema == nil {
		return "", false, nil
	}
	node := extensionNode(schema.Extensions, extPrimaryKey)
	if node == nil {
		return "", false, nil
	}
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", false, fmt.Errorf("%s must be a string naming a property of the item schema, "+
			"got %s", extPrimaryKey, nodeText(node))
	}
	value := node.Value
	if strings.ContainsAny(value, "{}") {
		return "", false, fmt.Errorf("%s %q: composite format strings with {placeholders} are "+
			"not supported; name a single property of the item schema", extPrimaryKey, value)
	}
	if value == "" {
		return "", false, fmt.Errorf("%s must name a property of the item schema, got an empty "+
			"string", extPrimaryKey)
	}
	if schema.Properties == nil {
		return "", false, fmt.Errorf("%s %q names no property: the item schema has no "+
			"properties", extPrimaryKey, value)
	}
	if _, ok := schema.Properties.Get(value); !ok {
		return "", false, fmt.Errorf("%s %q names no property of the item schema; properties "+
			"are %s", extPrimaryKey, value, strings.Join(propertyNames(schema), ", "))
	}
	return value, true, nil
}

// propertyNames returns the OAS property names of a schema in declaration order, quoted.
func propertyNames(schema *base.Schema) []string {
	var names []string
	if schema == nil || schema.Properties == nil {
		return names
	}
	for name := range schema.Properties.KeysFromOldest() {
		names = append(names, fmt.Sprintf("%q", name))
	}
	return names
}

// checkIdentityType rejects an identity property whose type cannot be written into a URL path
// and a Terraform string: only string and integer properties qualify.
func checkIdentityType(f *FieldSpec, source string) error {
	if f.Type == "string" || f.Type == "integer" {
		return nil
	}
	kind := f.Type
	if kind == "untyped" {
		kind = "untyped (no declared type)"
	}
	return fmt.Errorf("%s %q: the identity property must have type string or integer, got %s",
		source, f.OASName, kind)
}
