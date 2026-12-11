package spec

import (
	"sort"
	"strings"

	"github.com/pb33f/libopenapi"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3high "github.com/pb33f/libopenapi/datamodel/high/v3"
)

// SchemeKind classifies an OpenAPI security scheme by how the provider applies it.
type SchemeKind string

// Security scheme kinds. Every scheme the provider cannot apply is SchemeUnsupported.
const (
	SchemeBearer      SchemeKind = "http-bearer"
	SchemeBasic       SchemeKind = "http-basic"
	SchemeAPIKey      SchemeKind = "apiKey"
	SchemeUnsupported SchemeKind = "unsupported"
)

// API key locations of an apiKey security scheme.
const (
	APIKeyInHeader = "header"
	APIKeyInQuery  = "query"
	APIKeyInCookie = "cookie"
)

// SecurityScheme is one entry of components.securitySchemes.
type SecurityScheme struct {
	// Name is the key of the scheme in components.securitySchemes.
	Name string
	// Kind tells how the scheme is applied; SchemeUnsupported when it cannot be.
	Kind SchemeKind
	// In is the location of an apiKey: header, query or cookie.
	In string
	// Param is the header, query parameter or cookie name of an apiKey.
	Param string
	// Declared describes the declared type for messages, e.g. "oauth2" or "http digest".
	Declared string
}

// Supported reports whether the provider can apply the scheme.
func (self *SecurityScheme) Supported() bool {
	return self != nil && self.Kind != SchemeUnsupported
}

// SecurityRequirement is one alternative of a security requirement list: every scheme it names
// must be applied together (AND). An empty requirement means anonymous access is acceptable.
type SecurityRequirement []string

// HeaderParam is an `in: header` parameter of an operation.
type HeaderParam struct {
	Name     string // header name as declared
	Required bool   // required: true
}

// OperationAuth is what one operation declares about authentication and request headers.
type OperationAuth struct {
	// Method and Path identify the operation in diagnostics, e.g. "POST /api/v1/vms/".
	Method string
	Path   string
	// Security lists the alternatives of the effective security requirement (OR across
	// alternatives). Empty means the operation declares no requirement.
	Security []SecurityRequirement `json:",omitempty"`
	// Headers are the header parameters of the path item and the operation, sorted by
	// lower-cased name; Accept, Content-Type and Authorization are never listed.
	Headers []HeaderParam `json:",omitempty"`
}

// declares reports whether the operation declares a security requirement or a header.
func (self *OperationAuth) declares() bool {
	return self != nil && (len(self.Security) > 0 || len(self.Headers) > 0)
}

// ResourceAuth holds the OperationAuth of every operation of a resource; an operation the resource
// does not have is nil.
type ResourceAuth struct {
	List   *OperationAuth `json:",omitempty"` // collection GET
	Create *OperationAuth `json:",omitempty"` // collection POST
	Read   *OperationAuth `json:",omitempty"` // item GET, also used by delete polling
	Update *OperationAuth `json:",omitempty"` // item PATCH or PUT
	Delete *OperationAuth `json:",omitempty"` // item DELETE
}

// Operations returns every non-nil operation of the resource, in list, create, read, update,
// delete order.
func (self *ResourceAuth) Operations() []*OperationAuth {
	if self == nil {
		return nil
	}
	var out []*OperationAuth
	for _, op := range []*OperationAuth{self.List, self.Create, self.Read, self.Update, self.Delete} {
		if op != nil {
			out = append(out, op)
		}
	}
	return out
}

// ignoredHeaders are the header parameters OAS3 says to ignore: they are controlled elsewhere.
var ignoredHeaders = map[string]bool{"accept": true, "content-type": true, "authorization": true}

// DiscoverSecuritySchemes returns the entries of components.securitySchemes by name. Schemes the
// provider cannot apply (oauth2, openIdConnect, mutualTLS, other http schemes, malformed apiKey)
// are recorded as SchemeUnsupported, never as an error.
func DiscoverSecuritySchemes(model *libopenapi.DocumentModel[v3high.Document]) map[string]*SecurityScheme {
	out := map[string]*SecurityScheme{}
	if model == nil || model.Model.Components == nil || model.Model.Components.SecuritySchemes == nil {
		return out
	}
	for name, s := range model.Model.Components.SecuritySchemes.FromOldest() {
		out[name] = classifyScheme(name, s)
	}
	return out
}

// classifyScheme converts one security scheme object.
func classifyScheme(name string, s *v3high.SecurityScheme) *SecurityScheme {
	out := &SecurityScheme{Name: name, Kind: SchemeUnsupported}
	if s == nil {
		out.Declared = "empty"
		return out
	}
	out.Declared = s.Type
	switch s.Type {
	case "http":
		scheme := strings.ToLower(s.Scheme)
		out.Declared = strings.TrimSpace("http " + scheme)
		switch scheme {
		case "bearer":
			out.Kind = SchemeBearer
		case "basic":
			out.Kind = SchemeBasic
		}
	case "apiKey":
		out.Declared = strings.TrimSpace("apiKey in " + s.In)
		switch s.In {
		case APIKeyInHeader, APIKeyInQuery, APIKeyInCookie:
			if s.Name != "" {
				out.Kind, out.In, out.Param = SchemeAPIKey, s.In, s.Name
			} else {
				out.Declared = "apiKey without name"
			}
		}
	}
	if out.Declared == "" {
		out.Declared = "no type"
	}
	return out
}

// buildResourceAuth computes the effective requirement and the header parameters of every
// operation of a resource. It returns nil when no operation declares either, so resources of
// specs without security or header parameters are unchanged.
func buildResourceAuth(root []*base.SecurityRequirement, rs *ResourceSpec, g *resourceGroup) *ResourceAuth {
	ra := &ResourceAuth{}
	if g.listPath != nil {
		item := g.listPath.item
		ra.List = operationAuth(root, item, item.Get, "GET", rs.ListPath)
		ra.Create = operationAuth(root, item, item.Post, "POST", rs.ListPath)
	}
	item := g.itemPath.item
	ra.Read = operationAuth(root, item, item.Get, "GET", rs.ItemPath)
	if item.Patch != nil {
		ra.Update = operationAuth(root, item, item.Patch, "PATCH", rs.ItemPath)
	} else {
		ra.Update = operationAuth(root, item, item.Put, "PUT", rs.ItemPath)
	}
	ra.Delete = operationAuth(root, item, item.Delete, "DELETE", rs.ItemPath)
	for _, op := range ra.Operations() {
		if op.declares() {
			return ra
		}
	}
	return nil
}

// operationAuth returns the OperationAuth of one operation, or nil when the operation does not
// exist. Operation-level security replaces the root requirement; `security: []` means none.
func operationAuth(
	root []*base.SecurityRequirement,
	item *v3high.PathItem,
	op *v3high.Operation,
	method, path string,
) *OperationAuth {
	if op == nil {
		return nil
	}
	reqs := root
	if op.Security != nil {
		reqs = op.Security
	}
	return &OperationAuth{
		Method:   method,
		Path:     path,
		Security: requirements(reqs),
		Headers:  headerParams(item.Parameters, op.Parameters),
	}
}

// requirements converts security requirement objects into alternatives, keeping the declared
// order of alternatives and of the schemes within one alternative.
func requirements(reqs []*base.SecurityRequirement) []SecurityRequirement {
	var out []SecurityRequirement
	for _, r := range reqs {
		if r == nil {
			continue
		}
		alt := SecurityRequirement{}
		if r.Requirements != nil {
			for name := range r.Requirements.FromOldest() {
				alt = append(alt, name)
			}
		}
		out = append(out, alt)
	}
	return out
}

// headerParams returns the header parameters of a path item and an operation. An operation
// parameter replaces a path item parameter of the same name; names compare case-insensitively.
func headerParams(pathLevel, opLevel []*v3high.Parameter) []HeaderParam {
	byName := map[string]HeaderParam{}
	for _, params := range [][]*v3high.Parameter{pathLevel, opLevel} {
		for _, p := range params {
			if p == nil || p.In != "header" || p.Name == "" {
				continue
			}
			key := strings.ToLower(p.Name)
			if ignoredHeaders[key] {
				continue
			}
			byName[key] = HeaderParam{Name: p.Name, Required: p.Required != nil && *p.Required}
		}
	}
	keys := make([]string, 0, len(byName))
	for k := range byName {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]HeaderParam, 0, len(keys))
	for _, k := range keys {
		out = append(out, byName[k])
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
