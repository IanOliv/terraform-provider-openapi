package spec

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// wholeParamRE matches a path segment that is exactly one parameter, e.g. "{project}".
var wholeParamRE = regexp.MustCompile(`^\{([^{}]+)\}$`)

// attrNameRE is the syntax of a Terraform attribute name derived from a path parameter.
var attrNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// nestedPath is the shape of a path below one or more parent path parameters, after the common
// prefix is stripped: literal runs separated by single parameters, e.g.
// /projects/{project}/variables/{key}/ has runs [projects variables] and params [project key].
type nestedPath struct {
	// seq is the full sequence of non-parameter segments joined by "/", with "-" replaced by
	// "_"; collection and item paths of one nested resource share it.
	seq string
	// runs are the literal runs between parameters, each joined by "_".
	runs []string
	// params are the parameter names in path order.
	params []string
	// item is true when the path ends with a parameter.
	item bool
}

// classifyNested returns the shape of a path that classifyPath found to be nested, and false
// for shapes that cannot form a nested resource: two consecutive parameters, a segment mixing
// literal text and a parameter, or a path starting with a parameter.
func classifyNested(path, prefix string) (*nestedPath, bool) {
	trimmed := strings.Trim(strings.TrimPrefix(path, prefix), "/")
	if trimmed == "" {
		return nil, false
	}
	np := &nestedPath{}
	var run, seq []string
	lastWasParam := true // a path must start with a literal
	for _, seg := range strings.Split(trimmed, "/") {
		if m := wholeParamRE.FindStringSubmatch(seg); m != nil {
			if lastWasParam {
				return nil, false
			}
			np.runs = append(np.runs, strings.Join(run, "_"))
			run = nil
			np.params = append(np.params, m[1])
			lastWasParam = true
			continue
		}
		if strings.ContainsAny(seg, "{}") || seg == "" {
			return nil, false
		}
		lit := strings.ReplaceAll(seg, "-", "_")
		run = append(run, lit)
		seq = append(seq, lit)
		lastWasParam = false
	}
	if len(run) > 0 {
		np.runs = append(np.runs, strings.Join(run, "_"))
	}
	np.item = lastWasParam
	np.seq = strings.Join(seq, "/")
	if len(np.runs) < 2 {
		return nil, false
	}
	return np, true
}

// literalSequence returns the non-parameter segments of a path after the prefix, joined by "/"
// with "-" replaced by "_", the key shared by the collection and item paths of a nested resource.
func literalSequence(path, prefix string) string {
	var seq []string
	for _, seg := range strings.Split(strings.Trim(strings.TrimPrefix(path, prefix), "/"), "/") {
		if seg == "" || pathParamRE.MatchString(seg) {
			continue
		}
		seq = append(seq, strings.ReplaceAll(seg, "-", "_"))
	}
	return strings.Join(seq, "/")
}

// nestedName returns the default singular name of a nested resource: every literal run
// singularised and joined by "_", e.g. [projects variables] gives project_variable.
func nestedName(runs []string) string {
	parts := make([]string, len(runs))
	for i, r := range runs {
		parts[i] = singularizeName(r)
	}
	return strings.Join(parts, "_")
}

// collectionOf returns the collection path an item path implies: the item path without its last
// segment.
func collectionOf(itemPath string) string {
	trimmed := strings.TrimSuffix(normalizePath(itemPath), "/")
	return trimmed[:strings.LastIndex(trimmed, "/")+1]
}

// paramNames returns the parameter names of a path template in order.
func paramNames(path string) []string {
	var names []string
	for _, m := range pathParamRE.FindAllStringSubmatch(path, -1) {
		names = append(names, m[1])
	}
	return names
}

// skipError marks a nested resource that its paths and schema cannot form without an explicit
// extension. Discovery logs it and skips the resource instead of failing.
type skipError struct{ msg string }

// Error renders the reason.
func (self *skipError) Error() string { return self.msg }

// reservedParentAttrs are attribute names a parent path parameter cannot take besides the
// Terraform meta-arguments: the timeouts block of the resource and the items list of the data
// source.
var reservedParentAttrs = []string{"timeouts", "items"}

// parentAttrName converts a path parameter name to an attribute name: snake_case, with every
// character outside [a-z0-9_] replaced by "_".
func parentAttrName(param string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			return r
		}
		return '_'
	}, toSnakeCase(param))
}

// bindParents adds one synthetic required string attribute per parent path parameter of a nested
// resource. Parents never bind to a property of the item schema, even one with the parameter's
// name: that property describes the child, and its value must never select the parent in a URL.
// The attribute is named after the parameter; when that name is taken by another attribute or is
// reserved, it is parent_<name>; when that fails too, the resource is skipped.
func bindParents(fields []*FieldSpec, parents []string) ([]*FieldSpec, []ParentParam, error) {
	taken := make(map[string]bool, len(fields)+len(parents))
	for _, f := range fields {
		taken[f.Name] = true
	}
	usable := func(name string) bool {
		return attrNameRE.MatchString(name) && !taken[name] &&
			!slices.Contains(reservedParentAttrs, name) && !slices.Contains(reservedRootNames, name)
	}
	var bound []ParentParam
	for _, p := range parents {
		base := parentAttrName(p)
		name := base
		if !usable(name) {
			name = "parent_" + base
		}
		if !usable(name) {
			return nil, nil, &skipError{msg: fmt.Sprintf("parent path parameter {%s} needs an "+
				"attribute, but %q and %q are both taken, reserved or invalid; rename the path "+
				"parameter", p, base, name)}
		}
		taken[name] = true
		fields = append(fields, &FieldSpec{
			Name:        name,
			Type:        "string",
			Writable:    true,
			Required:    true,
			PathParam:   p,
			Synthetic:   true,
			Description: fmt.Sprintf("Value of the parent path parameter {%s}.", p),
		})
		bound = append(bound, ParentParam{Param: p, Attr: name})
	}
	return fields, bound, nil
}

// importFormat returns the import ID format of a resource. A braces x-primary-key orders the
// values and chooses the separators; otherwise a nested resource joins its parent values and its
// identity with "/" in path order, and a flat resource takes the identity value as is (nil).
func importFormat(decl *keyDecl, parents []ParentParam, leafParam, idAttr string) []ImportPart {
	attrOf := map[string]ImportPart{}
	for _, p := range parents {
		attrOf[p.Param] = ImportPart{Param: p.Param, Attr: p.Attr}
	}
	if decl != nil && decl.placeholders != nil && len(decl.placeholders) > 1 {
		parts := make([]ImportPart, len(decl.placeholders))
		for i, name := range decl.placeholders {
			part, ok := attrOf[name]
			if !ok {
				part = ImportPart{Param: leafParam, Attr: idAttr}
			}
			part.Sep = decl.seps[i]
			parts[i] = part
		}
		return parts
	}
	if len(parents) == 0 {
		return nil
	}
	parts := make([]ImportPart, 0, len(parents)+1)
	for _, p := range parents {
		parts = append(parts, ImportPart{Param: p.Param, Attr: p.Attr, Sep: "/"})
	}
	return append(parts, ImportPart{Param: leafParam, Attr: idAttr})
}
