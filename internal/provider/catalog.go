package provider

import (
	"fmt"
	"sort"
	"strings"

	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// catalogEntry is one discovered resource together with its owning service and its Terraform
// type names.
type catalogEntry struct {
	// Service is the owning service name; empty in legacy single-spec mode.
	Service string
	// ResourceTypeName is the Terraform resource type name.
	ResourceTypeName string
	// DataSourceTypeName is the Terraform data source type name; empty when the resource has no
	// list path and therefore no data source.
	DataSourceTypeName string
	// Spec is the discovered resource.
	Spec *spec.ResourceSpec
}

// owner returns the human-readable owner of an entry, as service/resource in manifest mode and
// as the bare resource name in legacy mode.
func (self catalogEntry) owner() string {
	if self.Service == "" {
		return self.Spec.SingularName
	}
	return self.Service + "/" + self.Spec.SingularName
}

// catalog is the ordered union of every resource the provider registers.
type catalog struct {
	// manifestMode is true when the catalog was built from OPENAPI_MANIFEST.
	manifestMode bool
	// services lists the manifest service names in ascending order; nil in legacy mode.
	services []string
	// entries are ordered by service name, then by singular resource name.
	entries []catalogEntry
	// schemes holds the security schemes of every service by service name; the empty name in
	// legacy mode.
	schemes map[string]map[string]*spec.SecurityScheme
}

// serviceSchemes returns the security schemes of a service; never nil.
func (self *catalog) serviceSchemes(service string) map[string]*spec.SecurityScheme {
	if s, ok := self.schemes[service]; ok && s != nil {
		return s
	}
	return map[string]*spec.SecurityScheme{}
}

// declaredHeaders returns the header parameters declared by any operation of the service's
// resources, keyed by lower-cased name. The value is the first declared spelling in catalog
// order.
func (self *catalog) declaredHeaders(service string) map[string]string {
	out := map[string]string{}
	for _, e := range self.entries {
		if e.Service != service {
			continue
		}
		for _, op := range e.Spec.Auth.Operations() {
			for _, h := range op.Headers {
				key := strings.ToLower(h.Name)
				if _, ok := out[key]; !ok {
					out[key] = h.Name
				}
			}
		}
	}
	return out
}

// catalogService is the input of buildCatalog for one service.
type catalogService struct {
	// Name is the service name; empty in legacy mode.
	Name string
	// Prefix is the service prefix; empty in legacy mode or when the manifest declares "".
	Prefix string
	// Specs are the resources discovered for the service.
	Specs []*spec.ResourceSpec
	// Schemes are the security schemes of the service's spec.
	Schemes map[string]*spec.SecurityScheme
}

// typeNames returns the resource and data source type names of a resource, following ADR 0012:
// P_<singular> and P_<plural> with an empty service prefix, P_S_<singular> and P_S_<plural>
// otherwise. The data source name is empty when the resource has no list path.
func typeNames(prefix, servicePrefix string, s *spec.ResourceSpec) (string, string) {
	base := prefix + "_"
	if servicePrefix != "" {
		base += servicePrefix + "_"
	}
	dataSource := ""
	if s.ListPath != "" {
		dataSource = base + s.PluralName
	}
	return base + s.SingularName, dataSource
}

// buildLegacyCatalog builds the catalog for single-spec mode.
func buildLegacyCatalog(prefix string, specs []*spec.ResourceSpec) (*catalog, error) {
	return buildCatalog(prefix, false, []catalogService{{Specs: specs}})
}

// buildCatalog orders the services and their resources deterministically, computes type names
// and rejects any name collision before a single type is registered.
func buildCatalog(prefix string, manifestMode bool, services []catalogService) (*catalog, error) {
	sorted := make([]catalogService, len(services))
	copy(sorted, services)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })

	c := &catalog{manifestMode: manifestMode, schemes: map[string]map[string]*spec.SecurityScheme{}}
	manifestDataSource := prefix + "_manifest"
	resourceOwners := map[string]catalogEntry{}
	dataSourceOwners := map[string]catalogEntry{}

	for _, svc := range sorted {
		if manifestMode {
			c.services = append(c.services, svc.Name)
		}
		c.schemes[svc.Name] = svc.Schemes
		specs := make([]*spec.ResourceSpec, len(svc.Specs))
		copy(specs, svc.Specs)
		sort.SliceStable(specs, func(i, j int) bool {
			if specs[i].SingularName != specs[j].SingularName {
				return specs[i].SingularName < specs[j].SingularName
			}
			return specs[i].ItemPath < specs[j].ItemPath
		})
		for _, s := range specs {
			resourceName, dataSourceName := typeNames(prefix, svc.Prefix, s)
			entry := catalogEntry{
				Service:            svc.Name,
				ResourceTypeName:   resourceName,
				DataSourceTypeName: dataSourceName,
				Spec:               s,
			}
			if other, ok := resourceOwners[resourceName]; ok {
				return nil, collisionError("resource", resourceName, other, entry)
			}
			resourceOwners[resourceName] = entry
			if dataSourceName != "" {
				if dataSourceName == manifestDataSource {
					return nil, fmt.Errorf(
						"data source type %q of %s clashes with the built-in catalog data "+
							"source %q; %s",
						dataSourceName, entry.owner(), manifestDataSource,
						collisionHint(entry, entry)+nestedCollisionHint(entry))
				}
				if other, ok := dataSourceOwners[dataSourceName]; ok {
					return nil, collisionError("data source", dataSourceName, other, entry)
				}
				dataSourceOwners[dataSourceName] = entry
			}
			c.entries = append(c.entries, entry)
		}
	}
	return c, nil
}

// collisionError reports two catalog entries that produce the same type name.
func collisionError(kind, name string, first, second catalogEntry) error {
	return fmt.Errorf("%s type %q is produced by both %s (%s) and %s (%s); %s%s",
		kind, name,
		first.owner(), first.Spec.ItemPath,
		second.owner(), second.Spec.ItemPath,
		collisionHint(first, second), nestedCollisionHint(first, second))
}

// nestedCollisionHint names the nested resources of a collision: their types are discovered
// from nested paths, which earlier versions ignored, and renaming or excluding them resolves it.
func nestedCollisionHint(entries ...catalogEntry) string {
	var nested []string
	for _, e := range entries {
		if len(e.Spec.ParentParams) > 0 {
			nested = append(nested, e.Spec.ItemPath)
		}
	}
	if len(nested) == 0 {
		return ""
	}
	return fmt.Sprintf("; the type of %s comes from a nested path discovered since nested "+
		"resources are supported: set `x-tf-name` on it, or `x-tf-exclude: true` to keep it "+
		"out", strings.Join(nested, " and "))
}

// collisionHint suggests how to resolve a collision.
func collisionHint(first, second catalogEntry) string {
	switch {
	case first.Service == "" && second.Service == "":
		return "rename one of the conflicting paths in the OpenAPI spec or set a distinct " +
			"`x-tf-name` on one of them"
	case first.Service != second.Service:
		return fmt.Sprintf(
			"set a distinct `prefix` for service %q or %q in the manifest, or a distinct "+
				"`x-tf-name` in one of their OpenAPI specs",
			first.Service, second.Service)
	default:
		return fmt.Sprintf(
			"set a distinct `prefix` for service %q in the manifest, or rename one of the "+
				"conflicting paths or set a distinct `x-tf-name` in its OpenAPI spec",
			first.Service)
	}
}
