package spec

import (
	"fmt"
	"slices"
	"strings"

	"github.com/pb33f/libopenapi/datamodel/high/base"
	yaml "go.yaml.in/yaml/v4"
)

// extPrimaryKey names the property that identifies a resource, or the import ID format of a
// nested resource, see ADR 0008 and ADR 0014.
const extPrimaryKey = "x-primary-key"

// keyDecl is a validated x-primary-key value.
type keyDecl struct {
	// property is the OAS name of the identity property.
	property string
	// placeholders and seps describe a braces format: placeholders in order, and seps[i] the
	// literal after placeholders[i] (empty for the last). Both are nil for the single-field form.
	placeholders []string
	seps         []string
}

// primaryKey reads x-primary-key from the item schema of a resource. parents are the parent path
// parameters of the item path, empty for a flat resource. It returns nil when the extension is
// absent, and an error when the value is not a string, is a malformed format, or names no
// property of the schema.
func primaryKey(schema *base.Schema, parents []string) (*keyDecl, error) {
	if schema == nil {
		return nil, nil
	}
	node := extensionNode(schema.Extensions, extPrimaryKey)
	if node == nil {
		return nil, nil
	}
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return nil, fmt.Errorf("%s must be a string naming a property of the item schema, "+
			"got %s", extPrimaryKey, nodeText(node))
	}
	value := node.Value
	if value == "" {
		return nil, fmt.Errorf("%s must name a property of the item schema, got an empty "+
			"string", extPrimaryKey)
	}
	decl := &keyDecl{property: value}
	if strings.ContainsAny(value, "{}") {
		var err error
		decl, err = parseKeyFormat(value, parents)
		if err != nil {
			return nil, err
		}
	} else if slices.Contains(parents, value) {
		return nil, fmt.Errorf("%s %q names a parent path parameter; name the property that "+
			"identifies the resource below its parents", extPrimaryKey, value)
	}
	if schema.Properties == nil {
		return nil, fmt.Errorf("%s %q names no property: the item schema has no "+
			"properties", extPrimaryKey, decl.property)
	}
	if _, ok := schema.Properties.Get(decl.property); !ok {
		return nil, fmt.Errorf("%s %q names no property of the item schema; properties "+
			"are %s", extPrimaryKey, decl.property, strings.Join(propertyNames(schema), ", "))
	}
	return decl, nil
}

// parseKeyFormat parses a braces format such as "{project}:{key}". Every placeholder is a parent
// path parameter, except exactly one, which names the identity property. Every parent appears
// exactly once, the format starts and ends with a placeholder, and the literal between two
// placeholders is not empty.
func parseKeyFormat(value string, parents []string) (*keyDecl, error) {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%s %q: %s", extPrimaryKey, value, fmt.Sprintf(format, args...))
	}
	decl := &keyDecl{}
	rest := value
	if !strings.HasPrefix(rest, "{") {
		return nil, bad("a format must start with a {placeholder}")
	}
	for rest != "" {
		if !strings.HasPrefix(rest, "{") {
			return nil, bad("a format must end with a {placeholder}")
		}
		end := strings.Index(rest, "}")
		if end < 0 {
			return nil, bad("unclosed {")
		}
		name := rest[1:end]
		if name == "" || strings.ContainsAny(name, "{") {
			return nil, bad("malformed placeholder %q", rest[:end+1])
		}
		if slices.Contains(decl.placeholders, name) {
			return nil, bad("placeholder {%s} appears twice; each value appears exactly once", name)
		}
		decl.placeholders = append(decl.placeholders, name)
		rest = rest[end+1:]
		next := strings.Index(rest, "{")
		if next < 0 {
			if rest != "" {
				return nil, bad("a format must end with a {placeholder}")
			}
			decl.seps = append(decl.seps, "")
			break
		}
		sep := rest[:next]
		if sep == "" {
			return nil, bad("placeholders {%s} and the next one need a non-empty separator "+
				"between them", name)
		}
		if strings.Contains(sep, "}") {
			return nil, bad("unexpected } in separator %q", sep)
		}
		decl.seps = append(decl.seps, sep)
		rest = rest[next:]
	}

	var identity []string
	for _, name := range decl.placeholders {
		if !slices.Contains(parents, name) {
			identity = append(identity, name)
		}
	}
	for _, p := range parents {
		if !slices.Contains(decl.placeholders, p) {
			return nil, bad("parent path parameter {%s} is missing; every path parameter of "+
				"the item path appears exactly once", p)
		}
	}
	switch len(identity) {
	case 0:
		return nil, bad("no placeholder names the identity property; add the property that " +
			"identifies the resource below its parents")
	case 1:
		decl.property = identity[0]
	default:
		return nil, bad("placeholders %s are not parent path parameters; only one placeholder "+
			"may name the identity property, the others must be parent path parameters (%s)",
			braceList(identity), braceList(parents))
	}
	return decl, nil
}

// braceList renders names as "{a}, {b}", or "none".
func braceList(names []string) string {
	if len(names) == 0 {
		return "none"
	}
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = "{" + n + "}"
	}
	return strings.Join(out, ", ")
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

// checkIdentityType rejects an identity or path parameter property whose type cannot be written
// into a URL path and a Terraform string: only string and integer properties qualify.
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
