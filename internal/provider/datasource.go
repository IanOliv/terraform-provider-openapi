package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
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

// Read GETs the collection endpoint and saves the items into Terraform state.
func (self *DynamicDataSource) Read(
	ctx context.Context,
	_ datasource.ReadRequest,
	resp *datasource.ReadResponse,
) {
	if !clientConfigured(self.client, self.typeName, &resp.Diagnostics) {
		return
	}

	if self.spec.ListPath == "" {
		resp.Diagnostics.AddError(
			"No Collection Endpoint",
			fmt.Sprintf(
				"Resource %q has no list path and cannot be used as a data source.",
				self.spec.PluralName))
		return
	}

	readTimeout := resolveTimeout(nullTimeoutsBlock, "read", self.spec.Timeouts.List)
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()

	raw, err := self.client.List(ctx, self.spec.ListPath, readTimeout)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to list "+self.spec.PluralName,
			fmt.Sprintf("Unable to list %s, got error: %s", self.spec.PluralName, err))
		return
	}

	itemsType := types.ObjectType{AttrTypes: self.attrTypes}
	elems := make([]attr.Value, 0, len(raw))
	for _, item := range raw {
		obj, diags := jsonToObject(item, self.spec.Fields, self.attrTypes)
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

	// Save updated items into Terraform state.
	resp.Diagnostics.Append(resp.State.Set(ctx, &listState{Items: list})...)
}
