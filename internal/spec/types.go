// Package spec parses OpenAPI 3 specs and extracts resource definitions.
package spec

import (
	"fmt"
	"net/url"
	"strings"
)

// FieldSpec describes one field of a resource for Terraform.
type FieldSpec struct {

	// Identity

	Name    string // Terraform attribute name (snake_case)
	OASName string // original OAS3 property name (camelCase)
	IsID    bool   // resource identity: the x-primary-key property, else the field named "id"

	// PrimaryKey is true when the identity was declared by x-primary-key. A writable property
	// declared this way is set by the user instead of being computed.
	PrimaryKey bool `json:",omitempty"`

	// PathParam names the parent path parameter a synthetic attribute supplies; empty for
	// attributes read from the item schema.
	PathParam string `json:",omitempty"`
	// Synthetic is true for the attribute added for a parent path parameter. It is required,
	// replaces the resource when it changes, is never sent to the API nor read from it; its value
	// comes from the configuration or the import ID.
	Synthetic bool `json:",omitempty"`

	// Type

	Type   string // "string", "integer", "number", "boolean", "object", "array"
	Format string // "date-time", "uuid", "int64", etc.

	// Behaviour

	Computed  bool // readOnly: true OR not in write body
	Immutable bool // x-immutable: true triggers RequiresReplace
	// RejectChange is set by x-tf-on-change: error on an x-immutable property: a change is a plan
	// error instead of a replacement.
	RejectChange bool `json:",omitempty"`
	Required     bool // required in OAS schema and writable
	Sensitive    bool // x-sensitive: true
	Unordered    bool // x-unordered: true; API may return items in any order
	UniqueItems  bool // uniqueItems: true; elements must be distinct
	Writable     bool // present in POST request body

	// Metadata

	Description string

	// Miscellaneous

	Default any // string, int64, float64, bool, or []any (empty array); nil if absent

	// Validation

	MaxLength *int64
	MinLength *int64
	Pattern   string
	Minimum   *float64
	Maximum   *float64
	Enum      []string

	// Nested

	Nested   []*FieldSpec // for type == "object"
	ItemSpec *FieldSpec   // for type == "array"
}

// ResourceTimeouts holds the x-timeout defaults for each CRUD operation.
type ResourceTimeouts struct {
	// duration string, e.g. "2m"; empty means use provider default
	List   string // collection GET (data source)
	Create string
	Read   string
	Update string
	Delete string
}

// ResourceSpec describes a discovered API resource.
type ResourceSpec struct {

	// Identity

	SingularName string // used for resource type names, e.g. "linux_vm_instance"
	PluralName   string // used for data source type names e.g. "linux_vm_instances"
	IDField      string // Terraform attribute of the identity, default "id"

	// Paths

	ListPath    string // collection endpoint, e.g. "/apidsi/v1/vlans/"
	ItemPath    string // item endpoint, e.g. "/apidsi/v1/vlans/{id}/"
	IDPathParam string // path parameter name in ItemPath, e.g. "id"

	// Nesting and import

	// ParentParams are the parent path parameters of a nested resource, in path order; empty for
	// a flat resource.
	ParentParams []ParentParam `json:",omitempty"`
	// ImportID is the import ID format; nil means the import ID is the identity value itself.
	ImportID []ImportPart `json:",omitempty"`

	// Capabilities

	HasCreate    bool
	HasUpdate    bool
	UpdateMethod string // "PATCH" or "PUT"
	HasDelete    bool

	// Schema

	Fields []*FieldSpec

	// Timeouts

	Timeouts ResourceTimeouts // x-timeout defaults per operation

	// Authentication and headers

	// Auth holds the effective security requirement and header parameters of every operation;
	// nil when no operation declares either.
	Auth *ResourceAuth `json:",omitempty"`
}

// ParentParam binds a parent path parameter of a nested resource to a Terraform attribute.
type ParentParam struct {
	Param string // path parameter name, e.g. "project"
	Attr  string // Terraform attribute holding its value
}

// ImportPart is one value of an import ID: the attribute it is written to, the path parameter it
// supplies and the literal separating it from the next value.
type ImportPart struct {
	Param string // path parameter supplied by the value
	Attr  string // Terraform attribute the value is written to
	Sep   string // literal that follows the value; empty for the last part
}

// PathError reports a path parameter value that cannot be placed in a request path. It names the
// parameter, never the value.
type PathError struct {
	Param string
	Msg   string
}

// Error renders the error.
func (self *PathError) Error() string {
	return fmt.Sprintf("path parameter {%s}: %s", self.Param, self.Msg)
}

// ResolvePath substitutes values into the {parameters} of a path template. Every value is
// URL-path-escaped; a missing or empty value, or one containing "/", is an error, so no request
// is ever sent to a path other than the one the template describes.
func ResolvePath(template string, values map[string]string) (string, error) {
	var err error
	resolved := pathParamRE.ReplaceAllStringFunc(template, func(match string) string {
		name := match[1 : len(match)-1]
		v, ok := values[name]
		switch {
		case err != nil:
			return match
		case !ok || v == "":
			err = &PathError{Param: name, Msg: "the value is empty"}
			return match
		case strings.Contains(v, "/"):
			err = &PathError{Param: name, Msg: `the value contains "/", which cannot be ` +
				"part of a single path segment"}
			return match
		}
		return url.PathEscape(v)
	})
	if err != nil {
		return "", err
	}
	return resolved, nil
}

// ResolvedItemPath substitutes the ID into the item path template.
func (self *ResourceSpec) ResolvedItemPath(id string) string {
	if self.IDPathParam == "" {
		return self.ItemPath
	}
	return strings.ReplaceAll(self.ItemPath, "{"+self.IDPathParam+"}", id)
}
