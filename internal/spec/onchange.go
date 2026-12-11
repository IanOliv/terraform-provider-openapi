package spec

import (
	"fmt"
	"strings"

	"github.com/pb33f/libopenapi/datamodel/high/base"
	yaml "go.yaml.in/yaml/v4"
)

// extOnChange chooses what a change to an x-immutable property does in a plan, see ADR 0016:
// "replace" (the default) plans a replacement, "error" rejects the plan.
const extOnChange = "x-tf-on-change"

// Values of x-tf-on-change.
const (
	onChangeReplace = "replace"
	onChangeError   = "error"
)

// rejectsChange reads x-tf-on-change on a property. It returns true for "error". The extension is
// valid only on an x-immutable property of a primitive or untyped type, the places where
// x-immutable acts; any other value or placement is an error naming the property.
func rejectsChange(schema *base.Schema, f *FieldSpec, oasPath string) (bool, error) {
	if schema == nil {
		return false, nil
	}
	node := extensionNode(schema.Extensions, extOnChange)
	if node == nil {
		return false, nil
	}
	if node.Kind != yaml.ScalarNode || (node.Value != onChangeReplace && node.Value != onChangeError) {
		return false, fmt.Errorf("property %q: %s must be %q or %q, got %s",
			oasPath, extOnChange, onChangeReplace, onChangeError, nodeText(node))
	}
	if !f.Immutable {
		return false, fmt.Errorf("property %q: %s applies only to a property with "+
			"x-immutable: true; add x-immutable: true or remove %s", oasPath, extOnChange, extOnChange)
	}
	switch {
	case f.Type == "object" || f.Type == "array":
		return false, fmt.Errorf("property %q: %s is not supported on an %s property, where "+
			"x-immutable has no effect; set it on the immutable properties inside it",
			oasPath, extOnChange, f.Type)
	case strings.HasSuffix(oasPath, "[]"):
		return false, fmt.Errorf("property %q: %s on an array items schema has no attribute to "+
			"apply to", oasPath, extOnChange)
	}
	return node.Value == onChangeError, nil
}
