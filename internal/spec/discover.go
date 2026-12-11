package spec

import (
	"errors"
	"fmt"
	"log"
	"slices"
	"sort"
	"strings"

	"github.com/pb33f/libopenapi"
	"github.com/pb33f/libopenapi/datamodel/high/base"
	v3high "github.com/pb33f/libopenapi/datamodel/high/v3"
)

type pathInfo struct {
	path  string
	hasID bool
	item  *v3high.PathItem
}

type resourceGroup struct {
	listPath *pathInfo
	itemPath *pathInfo
	// defaultName is the path-derived singular name, used when no x-tf-name is set.
	defaultName string
	// nested is the shape of the item path of a nested resource; nil for a flat resource.
	nested *nestedPath
	// conflict records two nested paths competing for one role; the group is then skipped.
	conflict error
}

// nestedGroupPrefix starts the group key of a nested resource. Flat group keys never contain
// "/", so the two kinds of keys cannot meet.
const nestedGroupPrefix = "nested/"

// DiscoverResources walks the OAS3 paths and returns a ResourceSpec for each detected resource
// (collection + item path pair with a readable item schema). The result is sorted by SingularName,
// then by ItemPath, so the order never depends on map iteration.
//
// The discovery-control extensions of ADR 0013 are applied here: x-tf-exclude drops a resource,
// x-tf-name replaces its path-derived name and x-tf-field-name renames attributes. An invalid
// value, conflicting x-tf-name values, two paths competing for one collection or item role, or
// two properties mapping to one attribute return a *DiscoveryError, and no resources.
//
// Flat resources are a collection path and an item path ending with its only parameter. Nested
// resources (ADR 0014) are a collection path and an item path below one or more parent path
// parameters, grouped by their full sequence of non-parameter segments; both paths are required.
// Paths with two consecutive parameters, or segments mixing text and a parameter, after the first
// parameter, are not resources.
func DiscoverResources(model *libopenapi.DocumentModel[v3high.Document]) ([]*ResourceSpec, error) {
	if model == nil || model.Model.Paths == nil {
		return nil, nil
	}

	var allPaths []string
	for path := range model.Model.Paths.PathItems.FromOldest() {
		allPaths = append(allPaths, path)
	}
	prefix := findCommonPathPrefix(allPaths)

	groups := map[string]*resourceGroup{}
	// flatCollections maps the literal sequence of every flat collection path to that path, to
	// detect a nested item path whose collection path lacks its parent parameters.
	flatCollections := map[string]string{}
	for path, pathItem := range model.Model.Paths.PathItems.FromOldest() {
		resource, role := classifyPath(path, prefix)
		info := &pathInfo{path: path, hasID: role == roleItem, item: pathItem}
		// Validate every discovery-control value on every path, including paths that are not
		// the collection or item path of a resource. Placement of x-tf-name on nested paths is
		// checked when they form a resource.
		if err := validatePathControls(info, role); err != nil {
			return nil, err
		}
		key, defaultName := resource, ""
		var nested *nestedPath
		switch role {
		case roleCollection:
			flatCollections[literalSequence(path, prefix)] = path
			defaultName = singularizeName(resource)
		case roleItem:
			defaultName = singularizeName(resource)
		case roleNested:
			np, ok := classifyNested(path, prefix)
			if !ok {
				continue // e.g. /widgets/{a}/{b}/: not a resource
			}
			nested, key, defaultName = np, nestedGroupPrefix+np.seq, nestedName(np.runs)
			info.hasID = np.item
		default:
			continue // parameter-first paths are not resources
		}
		g, ok := groups[key]
		if !ok {
			g = &resourceGroup{defaultName: defaultName}
			groups[key] = g
		}
		slot := &g.listPath
		if info.hasID {
			slot = &g.itemPath
			g.nested = nested
		}
		if *slot != nil {
			kind := "collection"
			if info.hasID {
				kind = "item"
			}
			if strings.HasPrefix(key, nestedGroupPrefix) {
				g.conflict = &skipError{msg: fmt.Sprintf("paths %q and %q are both the %s path "+
					"of resource %q", (*slot).path, path, kind, g.defaultName)}
				continue
			}
			return nil, &DiscoveryError{Path: path, Msg: fmt.Sprintf(
				"paths %q and %q are both the %s path of resource %q; remove or rename one "+
					"of them, or exclude one resource with %s",
				(*slot).path, path, kind, g.defaultName, extExclude)}
		}
		*slot = info
	}

	names := make([]string, 0, len(groups))
	for name := range groups {
		names = append(names, name)
	}
	sort.Strings(names)

	var specs []*ResourceSpec
	for _, name := range names {
		g := groups[name]
		if g.itemPath == nil {
			continue // need the item path for Read
		}
		excluded, err := groupExcluded(g)
		if err != nil {
			return nil, err
		}
		if excluded {
			continue
		}
		if g.conflict != nil {
			skipNested(g.defaultName, g.conflict)
			continue
		}
		if g.nested != nil && g.listPath == nil {
			skipNested(g.defaultName, checkNestedCollection(g, flatCollections))
			continue
		}
		singular, err := resolveResourceName(g.defaultName, g)
		if err != nil {
			return nil, err
		}
		if g.nested != nil {
			if err := checkNestedPaths(g); err != nil {
				skipNested(singular, err)
				continue
			}
		}
		spec, err := buildResourceSpec(name, singular, g)
		var skip *skipError
		if errors.As(err, &skip) {
			skipNested(singular, skip)
			continue
		}
		if err != nil {
			return nil, &DiscoveryError{Resource: singular, Path: g.itemPath.path, Msg: err.Error()}
		}
		if spec != nil && len(spec.Fields) > 0 {
			spec.Auth = buildResourceAuth(model.Model.Security, spec, g)
			specs = append(specs, spec)
		}
	}
	sort.SliceStable(specs, func(i, j int) bool {
		if specs[i].SingularName != specs[j].SingularName {
			return specs[i].SingularName < specs[j].SingularName
		}
		return specs[i].ItemPath < specs[j].ItemPath
	})
	return specs, nil
}

// skipNested logs why a nested resource group is not registered. Shape problems of nested paths
// that no extension asked for skip the resource instead of failing, so specs that loaded before
// nested resources existed keep loading; see ADR 0014.
func skipNested(name string, err error) {
	if err == nil {
		return
	}
	log.Printf("[WARN] nested resource %q is not registered: %s", name, err)
}

// checkNestedCollection explains why a nested item path without a nested collection path is not
// a resource: nil when nothing else shares its literal segments, otherwise the flat collection
// path that lacks its parent parameters.
func checkNestedCollection(g *resourceGroup, flatCollections map[string]string) error {
	item := g.itemPath.path
	flat, ok := flatCollections[g.nested.seq]
	if !ok {
		return nil
	}
	return &skipError{msg: fmt.Sprintf("collection path %q lacks the parent path parameters %s "+
		"of item path %q; declare the collection below the same parents, as %q",
		flat, braceList(g.nested.params[:len(g.nested.params)-1]), item, collectionOf(item))}
}

// checkNestedPaths returns a *skipError when the collection path of a nested resource does not
// declare exactly the parent parameters of its item path in the same places, or when the item
// path repeats a parameter name.
func checkNestedPaths(g *resourceGroup) error {
	item := g.itemPath.path
	if normalizePath(g.listPath.path) != collectionOf(item) {
		return &skipError{msg: fmt.Sprintf("collection path %q and item path %q do not declare "+
			"the same parent path parameters in the same places; the collection path must be %q",
			g.listPath.path, item, collectionOf(item))}
	}
	params := g.nested.params
	for i, p := range params {
		if slices.Contains(params[:i], p) {
			return &skipError{msg: fmt.Sprintf("path parameter {%s} appears twice in item path "+
				"%q; every path parameter needs a distinct name", p, item)}
		}
	}
	return nil
}

// groupExcluded reports whether x-tf-exclude: true is set on the collection or item path item of
// a resource group, or on any of their operations.
func groupExcluded(g *resourceGroup) (bool, error) {
	for _, info := range []*pathInfo{g.listPath, g.itemPath} {
		excluded, err := pathExcluded(info)
		if err != nil || excluded {
			return excluded, err
		}
	}
	return false, nil
}

// buildResourceSpec assembles a ResourceSpec from the list and item path entries of a group. name
// is the group key and singular the resolved singular resource name.
func buildResourceSpec(name, singular string, g *resourceGroup) (*ResourceSpec, error) {
	listInfo, itemInfo := g.listPath, g.itemPath
	rs := &ResourceSpec{SingularName: singular, PluralName: pluralizeName(singular)}
	if g.nested != nil {
		name = singular // the group key of a nested resource is not a name
	}

	// Paths
	if listInfo != nil {
		rs.ListPath = normalizePath(listInfo.path)
	}
	rs.ItemPath = normalizePath(itemInfo.path)
	matches := pathParamRE.FindAllStringSubmatch(rs.ItemPath, -1)
	if len(matches) > 0 {
		rs.IDPathParam = matches[len(matches)-1][1]
	}

	// Capabilities
	if listInfo != nil && listInfo.item.Post != nil {
		rs.HasCreate = true
	}
	if itemInfo.item.Patch != nil {
		rs.HasUpdate = true
		rs.UpdateMethod = "PATCH"
	} else if itemInfo.item.Put != nil {
		rs.HasUpdate = true
		rs.UpdateMethod = "PUT"
	}
	if itemInfo.item.Delete != nil {
		rs.HasDelete = true
	}

	// Timeouts
	if listInfo != nil {
		rs.Timeouts.List = operationTimeout(listInfo.item.Get)
		rs.Timeouts.Create = operationTimeout(listInfo.item.Post)
	}
	rs.Timeouts.Read = operationTimeout(itemInfo.item.Get)
	if itemInfo.item.Patch != nil {
		rs.Timeouts.Update = operationTimeout(itemInfo.item.Patch)
	} else {
		rs.Timeouts.Update = operationTimeout(itemInfo.item.Put)
	}
	rs.Timeouts.Delete = operationTimeout(itemInfo.item.Delete)

	// Schema: use GET /{id}/ 200 response
	itemSchema := extractResponseSchema(itemInfo.item.Get)
	if itemSchema == nil {
		return nil, nil
	}
	writeFields := map[string]bool{}
	if listInfo != nil && listInfo.item.Post != nil {
		writeFields = extractRequestBodyFields(listInfo.item.Post)
	}
	params := paramNames(rs.ItemPath)
	var parents []string
	if g.nested != nil {
		parents = params[:len(params)-1]
	}
	decl, err := primaryKey(itemSchema, parents)
	if err != nil {
		return nil, err
	}
	key := ""
	if decl != nil {
		key = decl.property
	}
	fields, err := buildKeyedFieldSpecs(itemSchema, name, writeFields, key)
	var collision *automaticCollisionError
	if g.nested != nil && errors.As(err, &collision) {
		return nil, &skipError{msg: err.Error()}
	}
	if err != nil {
		return nil, err
	}

	// The identity attribute; "id" when no property is the identity, as before x-primary-key, so
	// a flat resource without one keeps failing at read time with a missing-ID error.
	rs.IDField = "id"
	var identity *FieldSpec
	for _, f := range fields {
		if f.IsID {
			identity = f
			rs.IDField = f.Name
			break
		}
	}

	if identity != nil && identity.RejectChange {
		return nil, fmt.Errorf("property %q is the identity of the resource; %s is not supported "+
			"on it", identity.OASName, extOnChange)
	}

	if g.nested != nil {
		if identity == nil {
			return nil, &skipError{msg: fmt.Sprintf("no property identifies the resource for "+
				"the leaf path parameter {%s}: the item schema has no %s and no \"id\" "+
				"property; declare %s naming the property that holds {%s}",
				rs.IDPathParam, extPrimaryKey, extPrimaryKey, rs.IDPathParam)}
		}
		if err := checkIdentityType(identity, "property"); err != nil {
			return nil, &skipError{msg: err.Error()} // an explicit key was checked already
		}
		fields, rs.ParentParams, err = bindParents(fields, parents)
		if err != nil {
			return nil, err
		}
	}
	rs.Fields = fields
	if identity != nil {
		rs.ImportID = importFormat(decl, rs.ParentParams, rs.IDPathParam, identity.Name)
	}

	return rs, nil
}

// extractResponseSchema returns the JSON schema from the first 200/201 response of an operation.
func extractResponseSchema(op *v3high.Operation) *base.Schema {
	if op == nil || op.Responses == nil || op.Responses.Codes == nil {
		return nil
	}
	for _, code := range []string{"200", "201"} {
		resp, ok := op.Responses.Codes.Get(code)
		if !ok || resp == nil || resp.Content == nil {
			continue
		}
		mt, ok := resp.Content.Get("application/json")
		if !ok || mt == nil || mt.Schema == nil {
			continue
		}
		if s := mt.Schema.Schema(); s != nil {
			return s
		}
	}
	return nil
}

// operationTimeout reads the x-timeout extension value from an operation's extensions.
// Returns an empty string if the extension is absent or the operation is nil.
func operationTimeout(op *v3high.Operation) string {
	if op == nil || op.Extensions == nil {
		return ""
	}
	node, ok := op.Extensions.Get("x-timeout")
	if !ok || node == nil {
		return ""
	}
	return node.Value
}

// extractRequestBodyFields returns the top-level property names from the JSON request body schema.
func extractRequestBodyFields(op *v3high.Operation) map[string]bool {
	fields := map[string]bool{}
	if op.RequestBody == nil || op.RequestBody.Content == nil {
		return fields
	}
	mt, ok := op.RequestBody.Content.Get("application/json")
	if !ok || mt == nil || mt.Schema == nil {
		return fields
	}
	schema := mt.Schema.Schema()
	if schema == nil || schema.Properties == nil {
		return fields
	}
	for propName := range schema.Properties.FromOldest() {
		fields[propName] = true
	}
	return fields
}
