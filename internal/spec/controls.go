package spec

import (
	"fmt"
	"regexp"
	"strings"

	v3high "github.com/pb33f/libopenapi/datamodel/high/v3"
	"github.com/pb33f/libopenapi/orderedmap"
	yaml "go.yaml.in/yaml/v4"
)

// Discovery-control extensions, see ADR 0013.
const (
	// extExclude removes a resource from discovery.
	extExclude = "x-tf-exclude"
	// extName replaces the path-derived singular resource name.
	extName = "x-tf-name"
	// extFieldName replaces the automatic snake_case attribute name of a property.
	extFieldName = "x-tf-field-name"
)

// tfNameRE is the syntax of x-tf-name and x-tf-field-name values.
var tfNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// DiscoveryError is a startup error found while discovering the resources of one spec. It names
// the resource when one is known, otherwise the OpenAPI path, so the provider can label it with
// the owning service in manifest mode.
type DiscoveryError struct {
	// Resource is the singular resource name; empty when the error concerns a path only.
	Resource string
	// Path is the OpenAPI path the error was found on.
	Path string
	// Msg describes the problem and how to fix it.
	Msg string
}

// Error renders the error without a service label, as in legacy single-spec mode.
func (self *DiscoveryError) Error() string {
	return self.Labelled("")
}

// Labelled renders the error with the resource labelled as service/resource, or the path
// prefixed by its service, when service is not empty.
func (self *DiscoveryError) Labelled(service string) string {
	if self.Resource != "" {
		owner := self.Resource
		if service != "" {
			owner = service + "/" + self.Resource
		}
		return fmt.Sprintf("resource %q (%s): %s", owner, self.Path, self.Msg)
	}
	if service != "" {
		return fmt.Sprintf("service %q, path %q: %s", service, self.Path, self.Msg)
	}
	return fmt.Sprintf("path %q: %s", self.Path, self.Msg)
}

// namedOperation is one operation of a path item with its lower-case HTTP method.
type namedOperation struct {
	method string
	op     *v3high.Operation
}

// pathOperations returns the operations of a path item in a fixed method order.
func pathOperations(item *v3high.PathItem) []namedOperation {
	if item == nil {
		return nil
	}
	var ops []namedOperation
	for _, candidate := range []namedOperation{
		{"get", item.Get}, {"put", item.Put}, {"post", item.Post}, {"delete", item.Delete},
		{"options", item.Options}, {"head", item.Head}, {"patch", item.Patch},
		{"trace", item.Trace},
	} {
		if candidate.op != nil {
			ops = append(ops, candidate)
		}
	}
	return ops
}

// extensionNode returns the node of an extension, or nil when it is absent.
func extensionNode(ext *orderedmap.Map[string, *yaml.Node], key string) *yaml.Node {
	if ext == nil {
		return nil
	}
	node, ok := ext.Get(key)
	if !ok {
		return nil
	}
	return node
}

// nodeText describes a YAML node for an error message: its scalar text, or its kind.
func nodeText(node *yaml.Node) string {
	switch node.Kind {
	case yaml.ScalarNode:
		return fmt.Sprintf("%q", node.Value)
	case yaml.MappingNode:
		return "a mapping"
	case yaml.SequenceNode:
		return "a sequence"
	default:
		return "an unsupported value"
	}
}

// strictBool decodes a YAML boolean. Quoted strings and any other value are rejected.
func strictBool(node *yaml.Node, key string) (bool, error) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!bool" {
		return false, fmt.Errorf("%s must be the boolean true or false, got %s", key, nodeText(node))
	}
	var v bool
	if err := node.Decode(&v); err != nil {
		return false, fmt.Errorf("%s must be the boolean true or false, got %s", key, nodeText(node))
	}
	return v, nil
}

// strictName decodes an x-tf-name or x-tf-field-name value: a string matching tfNameRE.
func strictName(node *yaml.Node, key string) (string, error) {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return "", fmt.Errorf("%s must be a string matching %s, got %s",
			key, tfNameRE.String(), nodeText(node))
	}
	if !tfNameRE.MatchString(node.Value) {
		return "", fmt.Errorf("%s %q must match %s: lower-case letters, digits and "+
			"underscores, starting with a letter", key, node.Value, tfNameRE.String())
	}
	return node.Value, nil
}

// pathExcluded reports whether a path item or one of its operations sets x-tf-exclude: true.
// Every occurrence is validated, so a non-boolean value is an error even next to a true one.
func pathExcluded(info *pathInfo) (bool, error) {
	if info == nil {
		return false, nil
	}
	excluded := false
	check := func(ext *orderedmap.Map[string, *yaml.Node], where string) error {
		node := extensionNode(ext, extExclude)
		if node == nil {
			return nil
		}
		v, err := strictBool(node, extExclude)
		if err != nil {
			return &DiscoveryError{Path: info.path, Msg: where + ": " + err.Error()}
		}
		excluded = excluded || v
		return nil
	}
	if err := check(info.item.Extensions, "path item"); err != nil {
		return false, err
	}
	for _, op := range pathOperations(info.item) {
		if err := check(op.op.Extensions, op.method+" operation"); err != nil {
			return false, err
		}
	}
	return excluded, nil
}

// validatePathControls validates the x-tf-exclude and x-tf-name values of one path. Collection
// and item paths also have the placement of x-tf-name checked; on other paths only the values
// are checked, since they do not affect any resource.
func validatePathControls(info *pathInfo, role pathRole) error {
	if _, err := pathExcluded(info); err != nil {
		return err
	}
	if role == roleCollection || role == roleItem {
		_, err := pathNames(info)
		return err
	}
	check := func(ext *orderedmap.Map[string, *yaml.Node], where string) error {
		node := extensionNode(ext, extName)
		if node == nil {
			return nil
		}
		if _, err := strictName(node, extName); err != nil {
			return &DiscoveryError{Path: info.path, Msg: where + ": " + err.Error()}
		}
		return nil
	}
	if err := check(info.item.Extensions, "path item"); err != nil {
		return err
	}
	for _, op := range pathOperations(info.item) {
		if err := check(op.op.Extensions, op.method+" operation"); err != nil {
			return err
		}
	}
	return nil
}

// nameSource is one place an x-tf-name value was read from.
type nameSource struct {
	where string
	value string
}

// pathNames validates x-tf-name on a path item and its operations and returns the values found in
// supported places: the path item itself and, on a collection path, the POST operation. x-tf-name
// on any other operation is an error, so a misplaced value is never silently ignored.
func pathNames(info *pathInfo) ([]nameSource, error) {
	if info == nil {
		return nil, nil
	}
	var found []nameSource
	if node := extensionNode(info.item.Extensions, extName); node != nil {
		v, err := strictName(node, extName)
		if err != nil {
			return nil, &DiscoveryError{Path: info.path, Msg: "path item: " + err.Error()}
		}
		found = append(found, nameSource{where: "path item " + info.path, value: v})
	}
	for _, op := range pathOperations(info.item) {
		node := extensionNode(op.op.Extensions, extName)
		if node == nil {
			continue
		}
		if info.hasID || op.method != "post" {
			return nil, &DiscoveryError{Path: info.path, Msg: fmt.Sprintf(
				"%s operation: %s is only read on the collection path item, the item path "+
					"item or the collection POST operation; move it to one of those",
				op.method, extName)}
		}
		v, err := strictName(node, extName)
		if err != nil {
			return nil, &DiscoveryError{Path: info.path, Msg: "post operation: " + err.Error()}
		}
		found = append(found, nameSource{where: "post operation of " + info.path, value: v})
	}
	return found, nil
}

// resolveResourceName returns the singular name of a resource group: the agreed x-tf-name when
// one is set, otherwise defaultName, the path-derived singular name.
func resolveResourceName(defaultName string, g *resourceGroup) (string, error) {
	var sources []nameSource
	for _, info := range []*pathInfo{g.listPath, g.itemPath} {
		found, err := pathNames(info)
		if err != nil {
			return "", err
		}
		sources = append(sources, found...)
	}
	if len(sources) == 0 {
		return defaultName, nil
	}
	for _, s := range sources[1:] {
		if s.value != sources[0].value {
			parts := make([]string, 0, len(sources))
			for _, src := range sources {
				parts = append(parts, fmt.Sprintf("%q on the %s", src.value, src.where))
			}
			return "", &DiscoveryError{
				Resource: defaultName,
				Path:     g.itemPath.path,
				Msg: fmt.Sprintf("conflicting %s values %s; set one value, or the same "+
					"value everywhere", extName, strings.Join(parts, ", ")),
			}
		}
	}
	return sources[0].value, nil
}

// fieldName returns the Terraform attribute name of a property: its x-tf-field-name when set,
// otherwise the automatic snake_case conversion of the OAS property name.
func fieldName(ext *orderedmap.Map[string, *yaml.Node], oasName string) (string, error) {
	node := extensionNode(ext, extFieldName)
	if node == nil {
		return toSnakeCase(oasName), nil
	}
	return strictName(node, extFieldName)
}
