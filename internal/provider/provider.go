// Package provider implements the OpenAPI dynamic Terraform provider.
package provider

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	fwpath "github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	pfschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// Ensure OpenAPIProvider satisfies various provider interfaces.
var _ provider.Provider = &OpenAPIProvider{}

// OpenAPIProvider is initialised once per Terraform run. The OpenAPI spec (OPENAPI_SPEC) or the
// service manifest (OPENAPI_MANIFEST) is loaded at New() time so that Resources() can return the
// full list of dynamically discovered resource types before Configure() is called.
type OpenAPIProvider struct {
	version     string
	prefix      string           // resource name prefix, e.g. "openapi" produces openapi_<name>
	untypedMode UntypedFieldMode // how untyped OAS fields are exposed
	catalog     *catalog         // ordered union of every registered resource
	getenv      func(string) string

	// mu guards configured, the settings of the first Configure call of this instance.
	mu         sync.Mutex
	configured *clientSettings
}

// clientSettings are the resolved settings one provider configuration builds its client from.
type clientSettings struct {
	service, url, token, okLevel, koLevel string
	insecure                              bool
	// authDigest summarises the credentials and headers.
	authDigest [sha256.Size]byte
}

type OpenAPIProviderModel struct {
	URL         types.String `tfsdk:"url"`
	Token       types.String `tfsdk:"token"`
	Insecure    types.Bool   `tfsdk:"insecure"`
	Prefix      types.String `tfsdk:"prefix"`
	OKLevel     types.String `tfsdk:"ok_api_calls_log_level"`
	KOLevel     types.String `tfsdk:"ko_api_calls_log_level"`
	UntypedMode types.String `tfsdk:"untyped_mode"`
	Service     types.String `tfsdk:"service"`
	Credentials types.Map    `tfsdk:"credentials"`
	Headers     types.Map    `tfsdk:"headers"`
}

// Metadata sets the provider type name.
func (self *OpenAPIProvider) Metadata(
	ctx context.Context,
	_ provider.MetadataRequest,
	resp *provider.MetadataResponse,
) {
	resp.TypeName = "openapi"
	resp.Version = self.version
}

// Schema declares the provider-level HCL configuration attributes.
func (self *OpenAPIProvider) Schema(
	ctx context.Context,
	_ provider.SchemaRequest,
	resp *provider.SchemaResponse,
) {
	resp.Schema = pfschema.Schema{
		MarkdownDescription: "Dynamic Terraform provider driven by an OpenAPI 3 specification. " +
			"Point `OPENAPI_SPEC` at the spec file or URL, or `OPENAPI_MANIFEST` at a service " +
			"manifest, before running Terraform.",
		Attributes: map[string]pfschema.Attribute{
			"url": pfschema.StringAttribute{
				MarkdownDescription: "Base URL of the API (e.g. `https://api.example.com/v1`). " +
					"May also be provided via OPENAPI_URL environment variable, or " +
					"OPENAPI_<SERVICE>_URL in manifest mode.",
				Optional: true,
			},
			"token": pfschema.StringAttribute{
				MarkdownDescription: "Bearer token for API authentication. " +
					"May also be provided via OPENAPI_TOKEN environment variable, or " +
					"OPENAPI_<SERVICE>_TOKEN in manifest mode.",
				Optional:  true,
				Sensitive: true,
			},
			"credentials": pfschema.MapAttribute{
				MarkdownDescription: "Credentials by security scheme name, as declared in " +
					"`components.securitySchemes` of the OpenAPI spec (of the bound service in " +
					"manifest mode): the token of an http bearer scheme, the key of an apiKey " +
					"scheme, `user:password` for an http basic scheme. When at least one " +
					"credential is set, each request carries the credentials selected by the " +
					"`security` requirement of its operation, and `token` stands in for http " +
					"bearer schemes without an entry. Without any credential, `token` is sent " +
					"as a bearer token on every request and the spec's security is ignored. " +
					"Each key may also be provided via OPENAPI_CREDENTIAL_<NAME>, or " +
					"OPENAPI_<SERVICE>_CREDENTIAL_<NAME> in manifest mode.",
				ElementType: types.StringType,
				Optional:    true,
				Sensitive:   true,
			},
			"headers": pfschema.MapAttribute{
				MarkdownDescription: "Values of `in: header` parameters by header name " +
					"(case-insensitive). A header is sent only on the operations that declare " +
					"it; once any header is set, a required header without a value is an error " +
					"before the request. Each key may also be provided via " +
					"OPENAPI_HEADER_<NAME>, or OPENAPI_<SERVICE>_HEADER_<NAME> in manifest mode.",
				ElementType: types.StringType,
				Optional:    true,
				Sensitive:   true,
			},
			"insecure": pfschema.BoolAttribute{
				MarkdownDescription: "Skip TLS certificate verification. " +
					"May also be provided via OPENAPI_INSECURE environment variable, or " +
					"OPENAPI_<SERVICE>_INSECURE in manifest mode.",
				Optional: true,
			},
			"ok_api_calls_log_level": pfschema.StringAttribute{
				MarkdownDescription: "Successful API calls log level. " +
					"One of `TRACE` (default), `DEBUG` or `INFO`. " +
					"May also be provided via OPENAPI_OK_LOG_LEVEL environment variable.",
				Optional: true,
			},
			"ko_api_calls_log_level": pfschema.StringAttribute{
				MarkdownDescription: "Failed API calls log level. " +
					"One of `ERROR` (default), `WARN`, `DEBUG` or `TRACE`. " +
					"May also be provided via OPENAPI_KO_LOG_LEVEL environment variable.",
				Optional: true,
			},
			"untyped_mode": pfschema.StringAttribute{
				MarkdownDescription: "How OAS fields with no declared type are exposed. " +
					"One of `json` (default) or `error`. " +
					"May also be provided via the OPENAPI_UNTYPED_MODE environment variable.",
				Optional: true,
			},
			"service": pfschema.StringAttribute{
				MarkdownDescription: "Service of the OPENAPI_MANIFEST this provider configuration " +
					"is bound to. Required when the manifest declares several services; " +
					"must not be set in single-spec OPENAPI_SPEC mode. Resources of another " +
					"service are rejected before any API request.",
				Optional: true,
			},
			"prefix": pfschema.StringAttribute{
				MarkdownDescription: "Prefix for all resource type names (default `openapi`). " +
					"For example, prefix `openapi` produces `openapi_vlans`.\n\n" +
					"~> **Setting this explicitly is strongly recommended.** " +
					"Resource type names are registered from OPENAPI_PREFIX before the provider " +
					"block is read, so the env var is the source of truth. " +
					"Declaring `prefix` here lets Terraform detect a mismatch early: " +
					"if `prefix` disagrees with OPENAPI_PREFIX, the provider errors at " +
					"configure time instead of silently producing wrong resource type names " +
					"or a broken state.",
				Optional: true,
			},
		},
	}
}

// serviceBinding is the provider data handed to every resource and data source: the service this
// provider configuration is bound to (empty in legacy mode) and the client built for it.
type serviceBinding struct {
	Service string
	Client  *Client
}

// Configure reads the provider HCL config and env. variables, resolves the bound service, then
// creates the Client of this provider configuration.
func (self *OpenAPIProvider) Configure(
	ctx context.Context,
	req provider.ConfigureRequest,
	resp *provider.ConfigureResponse,
) {
	var config OpenAPIProviderModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if !config.Prefix.IsNull() && !config.Prefix.IsUnknown() {
		if config.Prefix.ValueString() != self.prefix {
			resp.Diagnostics.AddAttributeError(
				fwpath.Root("prefix"),
				"Prefix Mismatch",
				fmt.Sprintf(
					"Resource type names were registered with prefix %q (from OPENAPI_PREFIX). "+
						"Set OPENAPI_PREFIX=%s before running terraform init/plan/apply.",
					self.prefix, config.Prefix.ValueString()))
			return
		}
	}

	if !config.UntypedMode.IsNull() && !config.UntypedMode.IsUnknown() {
		if UntypedFieldMode(config.UntypedMode.ValueString()) != self.untypedMode {
			resp.Diagnostics.AddAttributeError(
				fwpath.Root("untyped_mode"),
				"Untyped Mode Mismatch",
				fmt.Sprintf(
					"Schemas were built with untyped_mode=%q (from OPENAPI_UNTYPED_MODE). "+
						"Set OPENAPI_UNTYPED_MODE=%s before running terraform init/plan/apply.",
					self.untypedMode, config.UntypedMode.ValueString()))
			return
		}
	}

	service, ok := self.resolveService(config.Service, &resp.Diagnostics)
	if !ok {
		return
	}

	// Legacy mode reads OPENAPI_URL, OPENAPI_TOKEN and OPENAPI_INSECURE. Manifest mode reads only
	// the variables of the bound service, so one service's credential never reaches another.
	envPrefix := "OPENAPI_"
	if service != "" {
		envPrefix = "OPENAPI_" + strings.ToUpper(service) + "_"
	}
	urlVar, tokenVar, insecureVar := envPrefix+"URL", envPrefix+"TOKEN", envPrefix+"INSECURE"

	url := self.getenv(urlVar)
	if !config.URL.IsNull() && !config.URL.IsUnknown() {
		url = config.URL.ValueString()
	}
	if url == "" {
		resp.Diagnostics.AddAttributeError(
			fwpath.Root("url"),
			"Missing OpenAPI API URL",
			"Set the url in the provider configuration or use a non empty "+urlVar+".")
		return
	}

	token := self.getenv(tokenVar)
	if !config.Token.IsNull() && !config.Token.IsUnknown() {
		token = config.Token.ValueString()
	}

	insecure := self.getenv(insecureVar) == "true"
	if !config.Insecure.IsNull() && !config.Insecure.IsUnknown() {
		insecure = config.Insecure.ValueBool()
	}

	okLevel := lookupOr(self.getenv, "OPENAPI_OK_LOG_LEVEL", "TRACE")
	if !config.OKLevel.IsNull() && !config.OKLevel.IsUnknown() {
		okLevel = config.OKLevel.ValueString()
	}

	koLevel := lookupOr(self.getenv, "OPENAPI_KO_LOG_LEVEL", "ERROR")
	if !config.KOLevel.IsNull() && !config.KOLevel.IsUnknown() {
		koLevel = config.KOLevel.ValueString()
	}

	auth, ok := self.resolveAuth(config, service, envPrefix, &resp.Diagnostics)
	if !ok {
		return
	}

	settings := clientSettings{
		service: service, url: url, token: token, okLevel: okLevel, koLevel: koLevel,
		insecure: insecure, authDigest: auth.digest(),
	}
	if !self.claim(settings) {
		resp.Diagnostics.AddError(
			"Provider Process Already Configured",
			fmt.Sprintf(
				"This provider process was already configured by another provider "+
					"configuration (service %q); this one requests service %q. Terraform "+
					"normally starts one provider process per provider configuration. Several "+
					"configurations sharing one process, as in a debug or reattach session, "+
					"cannot be routed safely, so this configuration is refused.",
				self.configuredService(), service))
		return
	}

	tflog.Debug(ctx, "Creating OpenAPI client", map[string]any{
		"url":                spec.RedactURL(url),
		"insecure":           insecure,
		"service":            service,
		"credential_schemes": sortedKeys(auth.credentials),
		"configured_headers": sortedKeys(auth.headers),
		"spec_driven_auth":   auth.specDriven(),
	})

	client, err := newClient(clientOptions{
		host: url, token: token, insecure: insecure, okLevel: okLevel, koLevel: koLevel,
		version: self.version, auth: auth,
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to create OpenAPI client", err.Error())
		return
	}

	tflog.Debug(ctx, "Configured OpenAPI client")
	binding := &serviceBinding{Service: service, Client: client}
	resp.ResourceData = binding
	resp.DataSourceData = binding
}

// claim records the settings of the first Configure call and reports whether settings match
// them. One provider process serves one provider configuration: a second, different
// configuration in the same process would make every resource use whichever client was
// configured last, so it is refused.
func (self *OpenAPIProvider) claim(settings clientSettings) bool {
	self.mu.Lock()
	defer self.mu.Unlock()
	if self.configured == nil {
		self.configured = &settings
		return true
	}
	return *self.configured == settings
}

// configuredService returns the service of the first Configure call.
func (self *OpenAPIProvider) configuredService() string {
	self.mu.Lock()
	defer self.mu.Unlock()
	if self.configured == nil {
		return ""
	}
	return self.configured.service
}

// resolveService returns the service this provider configuration is bound to. In legacy mode it
// is always empty and setting the attribute is an error. In manifest mode the attribute must name
// a declared service, and may be omitted only when the manifest declares exactly one service.
func (self *OpenAPIProvider) resolveService(attr types.String, diags *diag.Diagnostics) (string, bool) {
	if !self.catalog.manifestMode {
		if !attr.IsNull() {
			diags.AddAttributeError(
				fwpath.Root("service"),
				"Service Not Supported Without a Manifest",
				"The service attribute is only valid when OPENAPI_MANIFEST is set. "+
					"In single-spec mode (OPENAPI_SPEC) remove service from the provider "+
					"configuration.")
			return "", false
		}
		return "", true
	}

	known := strings.Join(self.catalog.services, ", ")
	if attr.IsUnknown() {
		diags.AddAttributeError(
			fwpath.Root("service"),
			"Unknown Service Value",
			"The service attribute must be known when the provider is configured. "+
				"Set it to a literal service name; known services: "+known+".")
		return "", false
	}
	if attr.IsNull() {
		if len(self.catalog.services) == 1 {
			return self.catalog.services[0], true
		}
		diags.AddAttributeError(
			fwpath.Root("service"),
			"Missing Service",
			"OPENAPI_MANIFEST declares several services, so every provider configuration must "+
				"set service to one of: "+known+". Use one provider alias per service.")
		return "", false
	}
	name := attr.ValueString()
	if !slices.Contains(self.catalog.services, name) {
		diags.AddAttributeError(
			fwpath.Root("service"),
			"Unknown Service",
			fmt.Sprintf("Service %q is not declared in OPENAPI_MANIFEST. Known services: %s.",
				name, known))
		return "", false
	}
	return name, true
}

// Resources returns one resource factory per catalog entry, in catalog order.
func (self *OpenAPIProvider) Resources(ctx context.Context) []func() resource.Resource {
	factories := make([]func() resource.Resource, 0, len(self.catalog.entries))
	for _, e := range self.catalog.entries {
		tfSchema, attrTypes, timeoutsType := buildResourceSchema(e.Spec.Fields, e.Spec.Timeouts)
		tflog.Debug(
			ctx,
			"registered resource",
			map[string]any{"type": e.ResourceTypeName, "service": e.Service})
		factories = append(factories, func() resource.Resource {
			return &DynamicResource{
				spec:         e.Spec,
				tfSchema:     tfSchema,
				attrTypes:    attrTypes,
				timeoutsType: timeoutsType,
				typeName:     e.ResourceTypeName,
				service:      e.Service,
			}
		})
	}
	return factories
}

// DataSources returns one data source factory per catalog entry that has a list path, plus the
// built-in catalog data source.
func (self *OpenAPIProvider) DataSources(ctx context.Context) []func() datasource.DataSource {
	factories := make([]func() datasource.DataSource, 0, len(self.catalog.entries)+1)
	factories = append(factories, func() datasource.DataSource {
		return &ManifestDataSource{entries: self.catalog.entries, prefix: self.prefix}
	})
	tflog.Debug(ctx, "registered data source", map[string]any{"type": self.prefix + "_manifest"})
	for _, e := range self.catalog.entries {
		if e.DataSourceTypeName == "" {
			continue
		}
		attrTypes := buildDataSourceAttrTypes(e.Spec.Fields)
		tflog.Debug(
			ctx,
			"registered data source",
			map[string]any{"type": e.DataSourceTypeName, "service": e.Service})
		factories = append(factories, func() datasource.DataSource {
			return &DynamicDataSource{
				spec:        e.Spec,
				typeName:    e.DataSourceTypeName,
				service:     e.Service,
				untypedMode: self.untypedMode,
				attrTypes:   attrTypes,
			}
		})
	}
	return factories
}

// New returns the provider factory used by providerserver.Serve. The spec or manifest is loaded at
// call time so Resources() is fully populated before Configure() runs. On any startup error the
// process prints the error and exits with status 1: there is nothing useful the provider can do
// without its catalog.
func New(version string) func() provider.Provider {
	factory, err := NewWithEnv(version, os.Getenv)
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", err)
		os.Exit(1)
	}
	return factory
}

// NewWithEnv is the error-returning provider constructor. It reads every environment variable
// through getenv, selects the legacy or manifest mode, loads and discovers every spec, builds the
// catalog and validates it. It never exits the process.
func NewWithEnv(version string, getenv func(string) string) (func() provider.Provider, error) {
	if getenv == nil {
		return nil, errors.New("internal error: no environment lookup function")
	}
	prefix := lookupOr(getenv, "OPENAPI_PREFIX", "openapi")

	specSource := getenv("OPENAPI_SPEC")
	manifestSource := getenv("OPENAPI_MANIFEST")
	switch {
	case specSource != "" && manifestSource != "":
		return nil, errors.New("OPENAPI_SPEC and OPENAPI_MANIFEST are both set. " +
			"Unset one of them: OPENAPI_SPEC selects single-spec mode, " +
			"OPENAPI_MANIFEST selects multi-spec manifest mode")
	case specSource == "" && manifestSource == "":
		return nil, errors.New("neither OPENAPI_SPEC nor OPENAPI_MANIFEST is set. " +
			"Export OPENAPI_SPEC to the path or URL of your OpenAPI 3 spec, or " +
			"OPENAPI_MANIFEST to the path or URL of a service manifest, before running Terraform")
	}

	rawMode := lookupOr(getenv, "OPENAPI_UNTYPED_MODE", string(UntypedFieldModeJSON))
	untypedMode := UntypedFieldMode(rawMode)
	switch untypedMode {
	case UntypedFieldModeJSON, UntypedFieldModeError:
	default:
		return nil, fmt.Errorf("invalid OPENAPI_UNTYPED_MODE %q, must be json or error", rawMode)
	}

	var (
		cat *catalog
		err error
	)
	if specSource != "" {
		cat, err = loadLegacyCatalog(prefix, specSource)
	} else {
		cat, err = loadManifestCatalog(prefix, manifestSource)
	}
	if err != nil {
		return nil, err
	}
	if err := validateCatalog(cat, untypedMode); err != nil {
		return nil, err
	}

	return func() provider.Provider {
		return &OpenAPIProvider{
			version:     version,
			prefix:      prefix,
			untypedMode: untypedMode,
			catalog:     cat,
			getenv:      getenv,
		}
	}, nil
}

// loadLegacyCatalog loads the single spec named by OPENAPI_SPEC with the legacy loader.
func loadLegacyCatalog(prefix, source string) (*catalog, error) {
	model, err := spec.LoadModel(source)
	if err != nil {
		return nil, fmt.Errorf("unable to load spec from %s: %s", spec.RedactURL(source), err)
	}
	specs, err := spec.DiscoverResources(model)
	if err != nil {
		return nil, discoveryError("", err)
	}
	cat, err := buildLegacyCatalog(prefix, specs)
	if err != nil {
		return nil, err
	}
	cat.schemes[""] = spec.DiscoverSecuritySchemes(model)
	return cat, nil
}

// loadManifestCatalog loads the service manifest and every spec it lists, in service name order.
func loadManifestCatalog(prefix, source string) (*catalog, error) {
	manifest, err := spec.LoadManifest(source)
	if err != nil {
		return nil, fmt.Errorf("unable to load OPENAPI_MANIFEST: %w", err)
	}
	services := make([]catalogService, 0, len(manifest.Services))
	for _, svc := range manifest.Services {
		model, err := spec.LoadModelWithTimeout(svc.ResolvedSpec)
		if err != nil {
			return nil, fmt.Errorf("unable to load spec for service %q from %s: %w",
				svc.Name, spec.RedactURL(svc.ResolvedSpec), err)
		}
		specs, err := spec.DiscoverResources(model)
		if err != nil {
			return nil, discoveryError(svc.Name, err)
		}
		services = append(services, catalogService{
			Name:    svc.Name,
			Prefix:  svc.Prefix,
			Specs:   specs,
			Schemes: spec.DiscoverSecuritySchemes(model),
		})
	}
	return buildCatalog(prefix, true, services)
}

// discoveryError labels a discovery error with its owning service: resources appear as
// service/resource in manifest mode and as the bare resource name in legacy mode, as in every
// other startup error.
func discoveryError(service string, err error) error {
	var de *spec.DiscoveryError
	if errors.As(err, &de) {
		return errors.New("invalid OpenAPI spec: " + de.Labelled(service))
	}
	if service != "" {
		return fmt.Errorf("invalid OpenAPI spec of service %q: %w", service, err)
	}
	return fmt.Errorf("invalid OpenAPI spec: %w", err)
}

// validateCatalog runs the startup checks on every entry: x-timeout values must be positive
// durations and, with OPENAPI_UNTYPED_MODE=error, no field may be untyped.
func validateCatalog(cat *catalog, untypedMode UntypedFieldMode) error {
	for _, e := range cat.entries {
		s := e.Spec
		for _, op := range []struct{ name, val string }{
			{"list", s.Timeouts.List},
			{"create", s.Timeouts.Create},
			{"read", s.Timeouts.Read},
			{"update", s.Timeouts.Update},
			{"delete", s.Timeouts.Delete},
		} {
			if op.val == "" {
				continue
			}
			d, err := time.ParseDuration(op.val)
			if err != nil || d <= 0 {
				return fmt.Errorf("resource %q x-timeout %q=%q is not a valid positive duration",
					e.owner(), op.name, op.val)
			}
		}
	}

	if untypedMode == UntypedFieldModeError {
		for _, e := range cat.entries {
			if paths := collectUntypedFields(e.Spec.Fields, ""); len(paths) > 0 {
				return fmt.Errorf("resource %q has untyped fields %s and OPENAPI_UNTYPED_MODE=error",
					e.owner(), strings.Join(paths, ", "))
			}
		}
	}
	return nil
}

// envOr returns the value of the process environment variable key, or fallback if unset or
// empty. Provider code reads the environment through the injected lookup function instead; envOr
// remains for the acceptance test harness.
func envOr(key, fallback string) string {
	return lookupOr(os.Getenv, key, fallback)
}

// lookupOr returns getenv(key), or fallback if the value is empty.
func lookupOr(getenv func(string) string, key, fallback string) string {
	if v := getenv(key); v != "" {
		return v
	}
	return fallback
}

// collectUntypedFields returns dot-notation paths of all fields with type "untyped".
func collectUntypedFields(fields []*spec.FieldSpec, prefix string) []string {
	var paths []string
	for _, f := range fields {
		name := f.Name
		if prefix != "" {
			name = prefix + "." + f.Name
		}
		if f.Type == "untyped" {
			paths = append(paths, name)
		}
		paths = append(paths, collectUntypedFields(f.Nested, name)...)
		if f.ItemSpec != nil {
			paths = append(paths, collectUntypedFields([]*spec.FieldSpec{f.ItemSpec}, name+"[]")...)
		}
	}
	return paths
}
