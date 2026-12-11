package provider

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	tfschema "github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/republique-et-canton-de-geneve/terraform-provider-openapi/internal/spec"
)

// DynamicResource defines the resource implementation.
type DynamicResource struct {
	spec         *spec.ResourceSpec
	tfSchema     tfschema.Schema
	attrTypes    map[string]attr.Type
	timeoutsType types.ObjectType
	typeName     string // full Terraform type name from the catalog entry
	service      string // owning service; empty in legacy mode
	client       *Client
}

// Ensure provider defined types fully satisfy framework interfaces.
var _ resource.Resource = &DynamicResource{}
var _ resource.ResourceWithConfigure = &DynamicResource{}
var _ resource.ResourceWithImportState = &DynamicResource{}

// Metadata sets the resource type name computed by the catalog.
func (self *DynamicResource) Metadata(
	ctx context.Context,
	req resource.MetadataRequest,
	resp *resource.MetadataResponse,
) {
	resp.TypeName = self.typeName
}

// Schema returns the Terraform schema built from the OAS3 item schema at startup.
func (self *DynamicResource) Schema(
	ctx context.Context,
	_ resource.SchemaRequest,
	resp *resource.SchemaResponse,
) {
	resp.Schema = self.tfSchema
}

// Configure receives the service binding from the provider. It stores the client only when the
// provider configuration is bound to the service that owns this resource; otherwise it returns an
// error diagnostic and leaves the client unset, so no API request can be made.
func (self *DynamicResource) Configure(
	ctx context.Context,
	req resource.ConfigureRequest,
	resp *resource.ConfigureResponse,
) {
	if req.ProviderData == nil {
		return
	}
	binding, ok := req.ProviderData.(*serviceBinding)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected Resource Configure Type",
			fmt.Sprintf(
				"Expected *serviceBinding, got: %T. "+
					"Please report this issue to the provider developers.",
				req.ProviderData))
		return
	}
	if binding.Service != self.service {
		resp.Diagnostics.AddError(
			"Resource Bound to Another Service",
			serviceMismatchDetail("Resource", self.typeName, self.service, binding.Service))
		return
	}
	self.client = binding.Client
}

// serviceMismatchDetail explains a resource or data source used through a provider configuration
// bound to another service. It names services only, never URLs or credentials.
func serviceMismatchDetail(kind, typeName, owner, bound string) string {
	return fmt.Sprintf(
		"%s type %q belongs to service %q, but its provider configuration is bound to "+
			"service %q. Set `provider = openapi.<alias>` on it, where the alias is a provider "+
			"configuration with service = %q. No API request was made.",
		kind, typeName, owner, bound, owner)
}

// clientConfigured reports whether a client was stored by Configure, adding an error diagnostic
// when it was not. CRUD and read methods call it first so a missing client never panics and
// never sends a request.
func clientConfigured(client *Client, typeName string, diags *diag.Diagnostics) bool {
	if client != nil {
		return true
	}
	diags.AddError(
		"Unconfigured API Client",
		fmt.Sprintf(
			"%s has no API client: its provider configuration was not configured or is bound "+
				"to another service. Fix the earlier diagnostics; no API request was made.",
			typeName))
	return false
}

// Create POSTs the plan to the collection endpoint and stores the API response as state.
func (self *DynamicResource) Create(
	ctx context.Context,
	req resource.CreateRequest,
	resp *resource.CreateResponse,
) {
	if !clientConfigured(self.client, self.typeName, &resp.Diagnostics) {
		return
	}
	ctx = withResourceAuth(ctx, self.spec.Auth)

	var plan types.Object
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeoutsBlock := extractTimeoutsBlock(plan.Attributes(), self.timeoutsType)
	timeout := resolveTimeout(timeoutsBlock, "create", self.spec.Timeouts.Create)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	listPath, err := self.collectionPath(plan)
	if err != nil {
		resp.Diagnostics.AddError("Invalid Path Parameter",
			fmt.Sprintf("Unable to create %s: %s. No API request was made.", self.spec.SingularName, err))
		return
	}

	body := self.requestBody(plan)
	for _, f := range self.spec.Fields {
		if !f.IsID {
			continue
		}
		if !f.Writable {
			delete(body, f.OASName) // server assigns the ID, strip it from the POST body
		} else if err := identityToAPI(body, f); err != nil {
			resp.Diagnostics.AddAttributeError(path.Root(f.Name), "Invalid "+f.Name, err.Error())
			return
		}
		break
	}

	raw, err := self.client.Create(ctx, listPath, body)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to create "+self.spec.SingularName,
			fmt.Sprintf("Unable to create %s, got error: %s", self.spec.SingularName, err))
		return
	}

	tflog.Debug(ctx, fmt.Sprintf("Created %s successfully", self.spec.SingularName),
		map[string]any{"id": raw[self.identityOASName()]})

	state, diags := self.buildStateWithTimeouts(withPlannedIdentity(raw, body, self.spec.Fields), timeoutsBlock, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	if self.identityField() != nil && extractID(state, self.spec.IDField) == "" {
		resp.Diagnostics.AddError(
			"Created "+self.spec.SingularName+" Has No Identity",
			fmt.Sprintf("The API created a %s at collection path %s, but its response carries no "+
				"value for the identity attribute %q, so Terraform cannot track it. The object "+
				"exists in the API and must be found and removed or imported manually.",
				self.spec.SingularName, self.spec.ListPath, self.spec.IDField))
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, state)...)
}

// identityField returns the field of the identity property, or nil when the resource has none.
func (self *DynamicResource) identityField() *spec.FieldSpec {
	for _, f := range self.spec.Fields {
		if f.IsID {
			return f
		}
	}
	return nil
}

// withPlannedIdentity fills a create response that lacks a user-set identity, declared by
// x-primary-key on a writable property, with the value sent in the create body.
func withPlannedIdentity(raw, body map[string]any, fields []*spec.FieldSpec) map[string]any {
	for _, f := range fields {
		if !f.IsID || !f.PrimaryKey || !f.Writable || raw[f.OASName] != nil || body[f.OASName] == nil {
			continue
		}
		filled := make(map[string]any, len(raw)+1)
		for k, v := range raw {
			filled[k] = v
		}
		filled[f.OASName] = body[f.OASName]
		return filled
	}
	return raw
}

// Read GETs the item endpoint and refreshes state; removes the resource if it returns 404.
func (self *DynamicResource) Read(
	ctx context.Context,
	req resource.ReadRequest,
	resp *resource.ReadResponse,
) {
	if !clientConfigured(self.client, self.typeName, &resp.Diagnostics) {
		return
	}
	ctx = withResourceAuth(ctx, self.spec.Auth)

	var state types.Object
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeoutsBlock := extractTimeoutsBlock(state.Attributes(), self.timeoutsType)
	timeout := resolveTimeout(timeoutsBlock, "read", self.spec.Timeouts.Read)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	id := extractID(state, self.spec.IDField)
	if id == "" {
		resp.Diagnostics.AddError(
			"Missing ID",
			fmt.Sprintf("Unable to read %s, id is empty", self.spec.SingularName))
		return
	}

	itemPath, ok := self.itemPath(state, "read", &resp.Diagnostics)
	if !ok {
		return
	}

	raw, found, err := self.client.Read(ctx, itemPath, timeout)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to read "+self.spec.SingularName,
			fmt.Sprintf("Unable to read %s %s, got error: %s", self.spec.SingularName, id, err))
		return
	}
	if !found {
		resp.State.RemoveResource(ctx)
		return
	}

	newState, diags := self.buildStateWithTimeouts(raw, timeoutsBlock, state)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, newState)...)
}

// Update sends the plan to the item endpoint using PUT or PATCH and refreshes state.
func (self *DynamicResource) Update(
	ctx context.Context,
	req resource.UpdateRequest,
	resp *resource.UpdateResponse,
) {
	if !clientConfigured(self.client, self.typeName, &resp.Diagnostics) {
		return
	}
	ctx = withResourceAuth(ctx, self.spec.Auth)

	var plan types.Object
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state types.Object
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// x-tf-on-change: error, for a value that was unknown at plan time.
	if rejected := rejectedChanges(self.spec.Fields, plan.Attributes(), state.Attributes(), path.Empty()); len(rejected) > 0 {
		for _, p := range rejected {
			resp.Diagnostics.AddAttributeError(p, "Immutable Attribute Cannot Change", rejectChangeDetail(p, true))
		}
		return
	}

	timeoutsBlock := extractTimeoutsBlock(plan.Attributes(), self.timeoutsType)
	timeout := resolveTimeout(timeoutsBlock, "update", self.spec.Timeouts.Update)
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	id := extractID(state, self.spec.IDField)
	if id == "" {
		resp.Diagnostics.AddError(
			"Missing ID",
			fmt.Sprintf("Unable to update %s, id is empty", self.spec.SingularName))
		return
	}

	itemPath, ok := self.itemPath(state, "update", &resp.Diagnostics)
	if !ok {
		return
	}

	body := self.requestBody(plan)
	for _, f := range self.spec.Fields {
		if f.IsID {
			delete(body, f.OASName) // never send the ID in an update body
			break
		}
	}

	method := self.spec.UpdateMethod
	if method == "" {
		method = "PATCH"
	}

	raw, err := self.client.Update(ctx, itemPath, method, body)
	if err != nil {
		resp.Diagnostics.AddError(
			"Unable to update "+self.spec.SingularName,
			fmt.Sprintf("Unable to update %s %s, got error: %s", self.spec.SingularName, id, err))
		return
	}

	tflog.Debug(ctx, fmt.Sprintf("Updated %s %s successfully", self.spec.SingularName, id))

	newState, diags := self.buildStateWithTimeouts(raw, timeoutsBlock, plan)
	resp.Diagnostics.Append(diags...)
	resp.Diagnostics.Append(resp.State.Set(ctx, newState)...)
}

// Delete sends a DELETE to the item endpoint.
func (self *DynamicResource) Delete(
	ctx context.Context,
	req resource.DeleteRequest,
	resp *resource.DeleteResponse,
) {
	if !clientConfigured(self.client, self.typeName, &resp.Diagnostics) {
		return
	}
	ctx = withResourceAuth(ctx, self.spec.Auth)

	var state types.Object
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	timeoutsBlock := extractTimeoutsBlock(state.Attributes(), self.timeoutsType)
	deleteTimeout := resolveTimeout(timeoutsBlock, "delete", self.spec.Timeouts.Delete)
	readTimeout := resolveTimeout(timeoutsBlock, "read", self.spec.Timeouts.Read)
	ctx, cancel := context.WithTimeout(ctx, deleteTimeout)
	defer cancel()

	id := extractID(state, self.spec.IDField)
	if id == "" {
		resp.Diagnostics.AddError(
			"Missing ID",
			fmt.Sprintf("Unable to delete %s, id is empty", self.spec.SingularName))
		return
	}

	itemPath, ok := self.itemPath(state, "delete", &resp.Diagnostics)
	if !ok {
		return
	}

	if err := self.client.Delete(ctx, itemPath, readTimeout); err != nil {
		resp.Diagnostics.AddError(
			"Unable to delete "+self.spec.SingularName,
			fmt.Sprintf("Unable to delete %s %s, got error: %s", self.spec.SingularName, id, err))
	}
}

// ImportState writes the import ID to the identity attribute, then Read fetches the rest. A
// nested resource, or one with a braces x-primary-key, parses the ID into its parent and identity
// attributes first; a malformed ID is an error and no request is made. It refuses to import
// through a provider configuration that supplied no client.
func (self *DynamicResource) ImportState(
	ctx context.Context,
	req resource.ImportStateRequest,
	resp *resource.ImportStateResponse,
) {
	if !clientConfigured(self.client, self.typeName, &resp.Diagnostics) {
		return
	}
	if self.spec.ImportID == nil {
		resource.ImportStatePassthroughID(ctx, path.Root(self.spec.IDField), req, resp)
		return
	}
	values, err := parseImportID(req.ID, self.spec.ImportID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid Import ID",
			fmt.Sprintf("Unable to import %s: %s. No API request was made.", self.typeName, err))
		return
	}
	for _, part := range self.spec.ImportID {
		resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(part.Attr),
			types.StringValue(values[part.Attr]))...)
	}
}

// pathValues collects the path parameter values held by a plan or state object: the parent
// attributes and, when withIdentity is set, the identity attribute.
func (self *DynamicResource) pathValues(obj types.Object, withIdentity bool) map[string]string {
	attrs := obj.Attributes()
	values := make(map[string]string, len(self.spec.ParentParams)+1)
	for _, p := range self.spec.ParentParams {
		values[p.Param] = pathValue(attrs[p.Attr])
	}
	if withIdentity && self.spec.IDPathParam != "" {
		values[self.spec.IDPathParam] = extractID(obj, self.spec.IDField)
	}
	return values
}

// collectionPath resolves the collection path of the resource from the parent attributes of a
// plan.
func (self *DynamicResource) collectionPath(plan types.Object) (string, error) {
	if len(self.spec.ParentParams) == 0 {
		return self.spec.ListPath, nil
	}
	return spec.ResolvePath(self.spec.ListPath, self.pathValues(plan, false))
}

// itemPath resolves the item path of the resource from a state object, adding an error
// diagnostic naming the operation when a value cannot be placed in the path. A flat resource
// keeps the substitution it always had: the identity is placed in the path as is, unescaped.
// A nested resource escapes every value and refuses empty values and values containing "/".
func (self *DynamicResource) itemPath(state types.Object, op string, diags *diag.Diagnostics) (string, bool) {
	if len(self.spec.ParentParams) == 0 {
		return self.spec.ResolvedItemPath(extractID(state, self.spec.IDField)), true
	}
	p, err := spec.ResolvePath(self.spec.ItemPath, self.pathValues(state, true))
	if err != nil {
		diags.AddError("Invalid Path Parameter",
			fmt.Sprintf("Unable to %s %s: %s. No API request was made.", op, self.spec.SingularName, err))
		return "", false
	}
	return p, true
}

// requestBody converts a plan to a request body. Synthetic parent attributes are never sent.
func (self *DynamicResource) requestBody(plan types.Object) map[string]any {
	return attrMapToJSON(plan.Attributes(), self.spec.Fields)
}

// identityOASName returns the OAS property name of the identity, or IDField when no property is
// the identity.
func (self *DynamicResource) identityOASName() string {
	if f := self.identityField(); f != nil {
		return f.OASName
	}
	return self.spec.IDField
}

// identityToAPI converts a user-set identity, held as a Terraform string, back to the API type
// of its property in a request body. An integer identity must parse as an integer.
func identityToAPI(body map[string]any, f *spec.FieldSpec) error {
	v, ok := body[f.OASName].(string)
	if !ok || f.Type != "integer" {
		return nil
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return fmt.Errorf("%s is an integer property of the API; %q is not an integer", f.Name, v)
	}
	body[f.OASName] = n
	return nil
}

// buildStateWithTimeouts builds a types.Object combining the API response fields and the
// timeouts block so both are persisted to Terraform state.
func (self *DynamicResource) buildStateWithTimeouts(
	raw map[string]any,
	timeoutsBlock types.Object,
	prior types.Object,
) (types.Object, diag.Diagnostics) {
	resState, diags := jsonToObject(raw, self.spec.Fields, self.attrTypes)
	if diags.HasError() {
		return types.ObjectNull(nil), diags
	}

	allAttrTypes := make(map[string]attr.Type, len(self.attrTypes)+1)
	for k, v := range self.attrTypes {
		allAttrTypes[k] = v
	}
	allAttrTypes["timeouts"] = self.timeoutsType

	allAttrs := make(map[string]attr.Value, len(resState.Attributes())+1)
	for k, v := range resState.Attributes() {
		allAttrs[k] = v
	}
	allAttrs["timeouts"] = timeoutsBlock
	// Synthetic parent attributes are not in API responses: keep the plan or state value.
	priorAttrs := prior.Attributes()
	for _, f := range self.spec.Fields {
		if !f.Synthetic {
			continue
		}
		if v, ok := priorAttrs[f.Name]; ok {
			allAttrs[f.Name] = v
		}
	}

	return types.ObjectValue(allAttrTypes, allAttrs)
}

// extractTimeoutsBlock retrieves the "timeouts" key from a plan/state attribute map as a
// types.Object. Returns a null object (with correct type) when the block is absent.
func extractTimeoutsBlock(attrs map[string]attr.Value, timeoutsType types.ObjectType) types.Object {
	if v, ok := attrs["timeouts"]; ok {
		if obj, ok := v.(types.Object); ok {
			return obj
		}
	}
	return types.ObjectNull(timeoutsType.AttrTypes)
}

// resolveTimeout returns the effective timeout for one operation.
// Priority: user-configured value in the timeouts block > x-timeout spec default > 5m (Aria default).
func resolveTimeout(block types.Object, op string, specDefault string) time.Duration {
	const fallbackDur = 20 * time.Minute // Terraform's standard default resource timeout

	base := fallbackDur
	if specDefault != "" {
		if d, err := time.ParseDuration(specDefault); err == nil && d > 0 {
			base = d
		}
	}

	if block.IsNull() || block.IsUnknown() {
		return base
	}

	if v, ok := block.Attributes()[op]; ok {
		if s, ok := v.(types.String); ok && !s.IsNull() && !s.IsUnknown() {
			if d, err := time.ParseDuration(s.ValueString()); err == nil {
				return d
			}
		}
	}
	return base
}
