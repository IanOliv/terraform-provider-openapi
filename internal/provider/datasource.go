package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// nullTimeoutsBlock is a null object with the correct timeouts attr types, used by data sources
// which have no user-configurable timeouts block.
var nullTimeoutsBlock = types.ObjectNull(timeoutsAttrTypes)

// Ensure provider defined types fully satisfy framework interfaces.
var _ datasource.DataSource = &DynamicDataSource{}
var _ datasource.DataSourceWithConfigure = &DynamicDataSource{}

// DynamicDataSource defines the data source implementation.
type DynamicDataSource struct {
	spec        *spec.ResourceSpec
	typeName    string // full Terraform type name from the catalog entry
	service     string // owning service; empty in legacy mode
	untypedMode UntypedFieldMode
	attrTypes   map[string]attr.Type
	client      *Client
}

type listState struct {
	Items types.List `tfsdk:"items"`
}

// Metadata sets the data source type name computed by the catalog.
func (self *DynamicDataSource) Metadata(
	ctx context.Context,
	req datasource.MetadataRequest,
	resp *datasource.MetadataResponse,
) {
	resp.TypeName = self.typeName
}

// Schema returns a single computed "items" list containing one object per API item.
func (self *DynamicDataSource) Schema(
	ctx context.Context,
	_ datasource.SchemaRequest,
	resp *datasource.SchemaResponse,
) {
	if len(self.spec.ParentParams) > 0 {
		resp.Schema = buildNestedDataSourceSchema(self.spec)
		return
	}
	resp.Schema = buildDataSourceSchema(self.spec.Fields)
}

// Configure receives the service binding from the provider. It stores the client only when the
// provider configuration is bound to the service that owns this data source.
func (self *DynamicDataSource) Configure(
	ctx context.Context,
	req datasource.ConfigureRequest,
	resp *datasource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	binding, ok := req.ProviderData.(*serviceBinding)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Data Source Configure Type",
			fmt.Sprintf(
				"Expected *serviceBinding, got: %T. "+
					"Please report this issue to the provider developers.",
				req.ProviderData))
		return
	}
	if binding.Service != self.service {
		resp.Diagnostics.AddError(
			"Data Source Bound to Another Service",
			serviceMismatchDetail("Data source", self.typeName, self.service, binding.Service))
		return
	}
	self.client = binding.Client
}

// Read GETs the collection endpoint and saves the items into Terraform state. A nested data
// source reads its parent arguments from the configuration to build the collection path.
func (self *DynamicDataSource) Read(
	ctx context.Context,
	req datasource.ReadRequest,
	resp *datasource.ReadResponse,
) {
	if !clientConfigured(self.client, self.typeName, &resp.Diagnostics) {
		return
	}
	ctx = withResourceAuth(ctx, self.spec.Auth)

	if self.spec.ListPath == "" {
		resp.Diagnostics.AddError(
			"No Collection Endpoint",
			fmt.Sprintf(
				"Resource %q has no list path and cannot be used as a data source.",
				self.spec.PluralName))
		return
	}

	parents := make(map[string]types.String, len(self.spec.ParentParams))
	values := make(map[string]string, len(self.spec.ParentParams))
	for _, p := range self.spec.ParentParams {
		var v types.String
		resp.Diagnostics.Append(req.Config.GetAttribute(ctx, path.Root(p.Attr), &v)...)
		if resp.Diagnostics.HasError() {
			return
		}
		parents[p.Attr] = v
		values[p.Param] = pathValue(v)
	}
	listPath, err := spec.ResolvePath(self.spec.ListPath, values)
	if err != nil {
		resp.Diagnostics.AddError("Invalid Path Parameter",
			fmt.Sprintf("Unable to list %s: %s. No API request was made.", self.spec.PluralName, err))
		return
	}

	readTimeout := resolveTimeout(nullTimeoutsBlock, "read", self.spec.Timeouts.List)
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()

	raw, err := self.client.List(ctx, listPath, readTimeout)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to list "+self.spec.PluralName,
			fmt.Sprintf("Unable to list %s, got error: %s", self.spec.PluralName, err))
		return
	}

	itemsType := types.ObjectType{AttrTypes: self.attrTypes}
	elems := make([]attr.Value, 0, len(raw))
	fields := apiFields(self.spec.Fields)
	for _, item := range raw {
		obj, diags := jsonToObject(item, fields, self.attrTypes)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		elems = append(elems, obj)
	}

	list, diags := types.ListValue(itemsType, elems)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	if len(self.spec.ParentParams) > 0 {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("items"), list)...)
		for _, p := range self.spec.ParentParams {
			resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(p.Attr), parents[p.Attr])...)
		}
		return
	}

	// Save updated items into Terraform state.
	resp.Diagnostics.Append(resp.State.Set(ctx, &listState{Items: list})...)
}
