package provider

import (
	"fmt"
	"sort"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	fwpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// resolveAuth reads the credentials and headers of a provider configuration from its attributes
// and, per key and with lower priority, from the environment variables of the bound service:
// <envPrefix>CREDENTIAL_<NAME> and <envPrefix>HEADER_<NAME>, where envPrefix is OPENAPI_ in
// single-spec mode and OPENAPI_<SERVICE>_ in manifest mode. Variables are looked up one by one
// for the scheme and header names of the bound service's spec. Every key and value is checked
// before any request; messages name keys and variables, never values.
func (self *OpenAPIProvider) resolveAuth(
	config OpenAPIProviderModel,
	service, envPrefix string,
	diags *diag.Diagnostics,
) (*authSettings, bool) {
	schemes := self.catalog.serviceSchemes(service)
	declared := self.catalog.declaredHeaders(service)
	where := "the OpenAPI spec"
	if service != "" {
		where = fmt.Sprintf("the OpenAPI spec of service %q", service)
	}

	hclCredentials, ok := configMap(config.Credentials, "credentials", diags)
	if !ok {
		return nil, false
	}
	hclHeaders, ok := configMap(config.Headers, "headers", diags)
	if !ok {
		return nil, false
	}

	auth := &authSettings{
		credentials: map[string]string{},
		schemes:     schemes,
		headers:     map[string]string{},
		envPrefix:   envPrefix,
	}

	schemeNames := sortedKeys(schemes)
	for _, name := range sortedKeys(hclCredentials) {
		attr := fwpath.Root("credentials").AtMapKey(name)
		s, known := schemes[name]
		if !known {
			diags.AddAttributeError(attr, "Unknown Security Scheme",
				fmt.Sprintf("credentials key %q is not a security scheme of %s. %s",
					name, where, knownList("Known security schemes", schemeNames,
						"The spec declares no components.securitySchemes.")))
			return nil, false
		}
		if summary, detail := checkCredential(s, hclCredentials[name], "credentials key "+
			fmt.Sprintf("%q", name)); summary != "" {
			diags.AddAttributeError(attr, summary, detail)
			return nil, false
		}
		auth.credentials[name] = hclCredentials[name]
	}
	suffixes := envSuffixes(schemeNames)
	for _, name := range schemeNames {
		suffix, unambiguous := suffixes[name]
		if _, set := auth.credentials[name]; set || !unambiguous {
			continue
		}
		variable := envPrefix + "CREDENTIAL_" + suffix
		v := self.getenv(variable)
		if v == "" {
			continue
		}
		if summary, detail := checkCredential(schemes[name], v, variable); summary != "" {
			diags.AddError(summary, detail)
			return nil, false
		}
		auth.credentials[name] = v
	}

	declaredNames := make([]string, 0, len(declared))
	for _, key := range sortedKeys(declared) {
		declaredNames = append(declaredNames, declared[key])
	}
	for _, name := range sortedKeys(hclHeaders) {
		attr := fwpath.Root("headers").AtMapKey(name)
		key := strings.ToLower(name)
		if _, dup := auth.headers[key]; dup {
			diags.AddAttributeError(attr, "Duplicate Header",
				fmt.Sprintf("headers sets %q more than once; header names are case-insensitive, "+
					"keep a single key.", name))
			return nil, false
		}
		if _, ok := declared[key]; !ok {
			diags.AddAttributeError(attr, "Undeclared Header",
				fmt.Sprintf("headers key %q is not a header parameter of any operation of %s. %s",
					name, where, knownList("Declared header parameters", declaredNames,
						"No operation declares an `in: header` parameter.")))
			return nil, false
		}
		if hclHeaders[name] == "" {
			diags.AddAttributeError(attr, "Empty Header Value",
				fmt.Sprintf("headers key %q has an empty value; set a value or remove the key.", name))
			return nil, false
		}
		auth.headers[key] = hclHeaders[name]
	}
	headerSuffixes := envSuffixes(declaredNames)
	for _, name := range declaredNames {
		suffix, unambiguous := headerSuffixes[name]
		key := strings.ToLower(name)
		if _, set := auth.headers[key]; set || !unambiguous {
			continue
		}
		if v := self.getenv(envPrefix + "HEADER_" + suffix); v != "" {
			auth.headers[key] = v
		}
	}
	// A configured header and an API key header of the same name would overwrite each other.
	for _, name := range sortedKeys(auth.credentials) {
		s := schemes[name]
		if s.Kind != spec.SchemeAPIKey || s.In != spec.APIKeyInHeader {
			continue
		}
		if _, clash := auth.headers[strings.ToLower(s.Param)]; clash {
			diags.AddAttributeError(fwpath.Root("headers"), "Header Conflicts With a Credential",
				fmt.Sprintf("headers sets %q, which is also the header of the configured apiKey "+
					"scheme %q; remove the header or the credential.", s.Param, name))
			return nil, false
		}
	}
	return auth, true
}

// checkCredential validates the value of a credential for a scheme. source names the attribute
// key or the environment variable. It returns an empty summary when the value is valid; the
// detail never contains the value.
func checkCredential(s *spec.SecurityScheme, value, source string) (string, string) {
	switch {
	case !s.Supported():
		return "Unsupported Security Scheme", fmt.Sprintf(
			"%s names security scheme %q of type %s, which the provider cannot apply. Supported "+
				"types are http bearer, http basic and apiKey in a header, query parameter or "+
				"cookie. Tokens of OAuth2 or OpenID Connect flows are obtained outside the "+
				"provider: remove every credential and set token, which is then sent as a "+
				"bearer token on every request.", source, s.Name, s.Declared)
	case value == "":
		return "Empty Credential", fmt.Sprintf(
			"%s has an empty value; set a value or remove it.", source)
	case s.Kind == spec.SchemeBasic && !strings.Contains(value, ":"):
		return "Invalid Basic Credential", fmt.Sprintf(
			"%s is the credential of http basic scheme %q and must have the form "+
				"user:password; the configured value contains no \":\" (it is not shown).",
			source, s.Name)
	}
	return "", ""
}

// configMap returns the elements of an optional map of strings; nil when the attribute is null.
// Unknown or null values are errors: credentials and headers must be known when the provider is
// configured.
func configMap(v types.Map, attr string, diags *diag.Diagnostics) (map[string]string, bool) {
	if v.IsNull() {
		return nil, true
	}
	if v.IsUnknown() {
		diags.AddAttributeError(fwpath.Root(attr), "Unknown "+attr+" Value",
			attr+" must be known when the provider is configured; do not derive it from "+
				"values computed during apply.")
		return nil, false
	}
	elems := v.Elements()
	keys := make([]string, 0, len(elems))
	for k := range elems {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make(map[string]string, len(elems))
	for _, k := range keys {
		s, ok := elems[k].(types.String)
		switch {
		case !ok || s.IsUnknown():
			diags.AddAttributeError(fwpath.Root(attr).AtMapKey(k), "Unknown "+attr+" Value",
				fmt.Sprintf("%s key %q must be known when the provider is configured.", attr, k))
			return nil, false
		case s.IsNull():
			diags.AddAttributeError(fwpath.Root(attr).AtMapKey(k), "Null "+attr+" Value",
				fmt.Sprintf("%s key %q is null; set a value or remove the key.", attr, k))
			return nil, false
		}
		out[k] = s.ValueString()
	}
	return out, true
}

// knownList renders a sorted list of names for a message, or empty when there are none.
func knownList(label string, names []string, empty string) string {
	if len(names) == 0 {
		return empty
	}
	return label + ": " + strings.Join(names, ", ") + "."
}

// sortedKeys returns the keys of a map in ascending order.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
