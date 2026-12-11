package spec

import (
	"fmt"
	"sort"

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
}

// DiscoverResources walks the OAS3 paths and returns a ResourceSpec for each detected resource
// (collection + item path pair with a readable item schema). The result is sorted by SingularName,
// then by ItemPath, so the order never depends on map iteration.
//
// The discovery-control extensions of ADR 0013 are applied here: x-tf-exclude drops a resource,
// x-tf-name replaces its path-derived name and x-tf-field-name renames attributes. An invalid
// value, conflicting x-tf-name values, two paths competing for one collection or item role, or
// two properties mapping to one attribute return a *DiscoveryError, and no resources. Only the
// collection and item paths of a group form a resource; deeper paths are left for nested
// resources.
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
	for path, pathItem := range model.Model.Paths.PathItems.FromOldest() {
		resource, role := classifyPath(path, prefix)
		info := &pathInfo{path: path, hasID: role == roleItem, item: pathItem}
		// Validate every discovery-control value on every path, including paths that are not
		// the collection or item path of a resource.
		if err := validatePathControls(info, role); err != nil {
			return nil, err
		}
		if role != roleCollection && role != roleItem {
			continue // nested paths and parameter-first paths are not resources yet
		}
		g, ok := groups[resource]
		if !ok {
			g = &resourceGroup{}
			groups[resource] = g
		}
		slot := &g.listPath
		if role == roleItem {
			slot = &g.itemPath
		}
		if *slot != nil {
			kind := "collection"
			if role == roleItem {
				kind = "item"
			}
			return nil, &DiscoveryError{Path: path, Msg: fmt.Sprintf(
				"paths %q and %q are both the %s path of resource %q; remove or rename one "+
					"of them, or exclude one resource with %s",
				(*slot).path, path, kind, singularizeName(resource), extExclude)}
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
		singular, err := resolveResourceName(name, g)
		if err != nil {
			return nil, err
		}
		spec, err := buildResourceSpec(name, singular, g.listPath, g.itemPath)
		if err != nil {
			return nil, &DiscoveryError{Resource: singular, Path: g.itemPath.path, Msg: err.Error()}
		}
		if spec != nil && len(spec.Fields) > 0 {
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

// buildResourceSpec assembles a ResourceSpec from the list and item path entries. name is the
// path-derived group name and singular the resolved singular resource name.
func buildResourceSpec(name, singular string, listInfo, itemInfo *pathInfo) (*ResourceSpec, error) {
	rs := &ResourceSpec{SingularName: singular, PluralName: pluralizeName(singular)}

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
	key, _, err := primaryKey(itemSchema)
	if err != nil {
		return nil, err
	}
	fields, err := buildKeyedFieldSpecs(itemSchema, name, writeFields, key)
	if err != nil {
		return nil, err
	}
	rs.Fields = fields

	// The identity attribute; "id" when no property is the identity, as before x-primary-key, so
	// such a resource keeps failing at read time with a missing-ID error.
	rs.IDField = "id"
	for _, f := range fields {
		if f.IsID {
			rs.IDField = f.Name
			break
		}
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
