package provider

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// pathValue renders a string or integer attribute as a path parameter value. Null, unknown and
// other values give the empty string, which spec.ResolvePath rejects.
func pathValue(v attr.Value) string {
	if v == nil || v.IsNull() || v.IsUnknown() {
		return ""
	}
	switch t := v.(type) {
	case types.String:
		return t.ValueString()
	case types.Int64:
		return strconv.FormatInt(t.ValueInt64(), 10)
	}
	return ""
}

// importFormatText renders an import ID format, e.g. "{project}/{key}".
func importFormatText(parts []spec.ImportPart) string {
	var b strings.Builder
	for _, p := range parts {
		b.WriteString("{" + p.Param + "}" + p.Sep)
	}
	return b.String()
}

// parseImportID splits an import ID by the separators of its format and returns the value of
// every part by attribute name. Each separator is matched at its first occurrence, so only the
// last value may contain a separator. Every value must be non-empty and free of "/". Errors state
// the expected format and the failing part, never the ID or its values, which may be sensitive.
func parseImportID(id string, parts []spec.ImportPart) (map[string]string, error) {
	format := importFormatText(parts)
	malformed := func(reason string) error {
		return fmt.Errorf("the import ID does not match the format %q: %s", format, reason)
	}
	values := make(map[string]string, len(parts))
	rest := id
	for _, p := range parts {
		v := rest
		if p.Sep != "" {
			i := strings.Index(rest, p.Sep)
			if i < 0 {
				return nil, malformed(fmt.Sprintf("separator %q after {%s} not found", p.Sep, p.Param))
			}
			v, rest = rest[:i], rest[i+len(p.Sep):]
		}
		switch {
		case v == "":
			return nil, malformed(fmt.Sprintf("the value of {%s} is empty", p.Param))
		case strings.Contains(v, "/"):
			return nil, malformed(fmt.Sprintf(`the value of {%s} contains "/"`, p.Param))
		}
		values[p.Attr] = v
	}
	return values, nil
}

// apiFields returns the fields read from API responses, without synthetic parent attributes.
func apiFields(fields []*spec.FieldSpec) []*spec.FieldSpec {
	out := make([]*spec.FieldSpec, 0, len(fields))
	for _, f := range fields {
		if !f.Synthetic {
			out = append(out, f)
		}
	}
	return out
}
