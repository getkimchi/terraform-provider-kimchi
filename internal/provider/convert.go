package provider

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

type workspaceTemplateModel struct {
	ID             types.String   `tfsdk:"id"`
	Name           types.String   `tfsdk:"name"`
	Description    types.String   `tfsdk:"description"`
	CPU            quantityValue  `tfsdk:"cpu"`
	Memory         quantityValue  `tfsdk:"memory"`
	Storage        quantityValue  `tfsdk:"storage"`
	Packages       types.Set      `tfsdk:"devkit_packages"`
	Network        types.Object   `tfsdk:"network"`
	StartupScript  types.String   `tfsdk:"startup_script"`
	Files          types.Map      `tfsdk:"files"`
	KeepDeletedFor types.String   `tfsdk:"keep_deleted_for"`
	Image          types.String   `tfsdk:"image"`
	ImageUser      types.Object   `tfsdk:"image_user"`
	ImageStatus    types.String   `tfsdk:"image_status"`
	Timeouts       timeouts.Value `tfsdk:"timeouts"`
}

type networkModel struct {
	Default types.String `tfsdk:"default"`
	Allowed types.Set    `tfsdk:"allowed"`
	Denied  types.Set    `tfsdk:"denied"`
}

var networkAttrTypes = map[string]attr.Type{
	"default": types.StringType,
	"allowed": types.SetType{ElemType: types.StringType},
	"denied":  types.SetType{ElemType: types.StringType},
}

func apiTemplateFromModel(ctx context.Context, model *workspaceTemplateModel) (kimchiapi.WorkspaceTemplate, diag.Diagnostics) {
	var diags diag.Diagnostics
	spec := &kimchiapi.TemplateSpec{}
	template := kimchiapi.WorkspaceTemplate{Spec: spec}

	if value, ok := knownString(model.Name); ok {
		template.Name = &value
	}
	if value, ok := knownString(model.Description); ok {
		template.Description = &value
	}

	if value, ok := knownString(model.CPU); ok && value != "" {
		resources := ensureResources(spec)
		resources.Cpu = &value
	}
	if value, ok := knownString(model.Memory); ok && value != "" {
		resources := ensureResources(spec)
		resources.Memory = &value
	}
	if value, ok := knownString(model.Storage); ok && value != "" {
		resources := ensureResources(spec)
		resources.PvcSize = &value
	}

	if value, ok := knownString(model.Image); ok {
		spec.ImageReference = &value
	}
	if !model.ImageUser.IsNull() && !model.ImageUser.IsUnknown() {
		user, d := templateImageUserToAPI(ctx, model.ImageUser)
		diags.Append(d...)
		spec.ImageUser = user
	}

	if !model.Packages.IsNull() && !model.Packages.IsUnknown() {
		packages := []string{}
		diags.Append(model.Packages.ElementsAs(ctx, &packages, false)...)
		slices.Sort(packages)
		spec.Dependencies = &packages
	}

	if !model.Network.IsNull() && !model.Network.IsUnknown() {
		egress, d := networkToAPI(ctx, model.Network)
		diags.Append(d...)
		if egress != nil {
			spec.EgressPolicy = egress
		}
	}

	if value, ok := knownString(model.StartupScript); ok {
		spec.InitScript = &value
	}

	if !model.Files.IsNull() && !model.Files.IsUnknown() {
		files := map[string]string{}
		diags.Append(model.Files.ElementsAs(ctx, &files, false)...)
		spec.Files = &files
	}

	if value, ok := knownString(model.KeepDeletedFor); ok {
		seconds, err := durationToAPI(value)
		if err != nil {
			diags.AddError("Invalid keep_deleted_for", err.Error())
		} else {
			spec.ArchiveRetention = &seconds
		}
	}

	return template, diags
}

func ensureResources(spec *kimchiapi.TemplateSpec) *kimchiapi.WorkspaceResources {
	if spec.Resources == nil {
		spec.Resources = &kimchiapi.WorkspaceResources{}
	}
	return spec.Resources
}

func networkToAPI(ctx context.Context, object types.Object) (*kimchiapi.EgressPolicy, diag.Diagnostics) {
	var diags diag.Diagnostics

	var network networkModel
	diags.Append(object.As(ctx, &network, basetypes.ObjectAsOptions{})...)
	if diags.HasError() {
		return nil, diags
	}

	denyByDefault := true
	if !network.Default.IsNull() && !network.Default.IsUnknown() {
		denyByDefault = network.Default.ValueString() != "allow"
	}
	egress := &kimchiapi.EgressPolicy{DenyByDefault: &denyByDefault}

	if !network.Allowed.IsNull() && !network.Allowed.IsUnknown() {
		allowed := []string{}
		diags.Append(network.Allowed.ElementsAs(ctx, &allowed, false)...)
		slices.Sort(allowed)
		egress.Allowed = &allowed
	}
	if !network.Denied.IsNull() && !network.Denied.IsUnknown() {
		denied := []string{}
		diags.Append(network.Denied.ElementsAs(ctx, &denied, false)...)
		slices.Sort(denied)
		egress.Denied = &denied
	}

	return egress, diags
}

func modelFromAPI(ctx context.Context, template *kimchiapi.WorkspaceTemplate, prior workspaceTemplateModel, canonicalEmpty bool) (workspaceTemplateModel, diag.Diagnostics) {
	var diags diag.Diagnostics

	model := prior

	if template.Id != nil && *template.Id != "" {
		model.ID = types.StringValue(*template.Id)
	}
	if template.Name != nil {
		model.Name = types.StringValue(*template.Name)
	}
	model.Description = stringFromAPI(template.Description, prior.Description, canonicalEmpty)

	var cpu, memory, storage *string
	var dependencies *[]string
	var egress *kimchiapi.EgressPolicy
	var initScript *string
	var files *map[string]string
	var archiveRetention *string
	var imageUser *kimchiapi.ImageUser

	model.Image = templateImageFromAPI(template)
	model.ImageStatus = templateImageStatusFromAPI(template)
	if template.Spec != nil {
		dependencies = template.Spec.Dependencies
		egress = template.Spec.EgressPolicy
		initScript = template.Spec.InitScript
		files = template.Spec.Files
		archiveRetention = template.Spec.ArchiveRetention
		imageUser = template.Spec.ImageUser
		if template.Spec.Resources != nil {
			cpu = template.Spec.Resources.Cpu
			memory = template.Spec.Resources.Memory
			storage = template.Spec.Resources.PvcSize
		}
	}
	model.ImageUser = templateImageUserFromAPI(imageUser)

	// Quantities have no meaningful empty representation: an empty value is
	// always treated as unset, unlike free-form strings and collections.
	model.CPU = quantityFromAPI(cpu, prior.CPU)
	model.Memory = quantityFromAPI(memory, prior.Memory)
	model.Storage = quantityFromAPI(storage, prior.Storage)
	model.Packages = setFromAPI(dependencies, prior.Packages, canonicalEmpty)
	model.StartupScript = stringFromAPI(initScript, prior.StartupScript, canonicalEmpty)
	model.Files = mapFromAPI(files, prior.Files, canonicalEmpty)
	model.KeepDeletedFor = keepDeletedForFromAPI(archiveRetention, prior.KeepDeletedFor)

	network, d := networkFromAPI(ctx, egress, prior.Network, canonicalEmpty)
	diags.Append(d...)
	model.Network = network

	return model, diags
}

func knownString(value basetypes.StringValuable) (string, bool) {
	stringValue, diags := value.ToStringValue(context.Background())
	if diags.HasError() || stringValue.IsNull() || stringValue.IsUnknown() {
		return "", false
	}
	return stringValue.ValueString(), true
}

func quantityFromAPI(api *string, prior quantityValue) quantityValue {
	if api == nil || *api == "" {
		if !prior.IsNull() && !prior.IsUnknown() && prior.ValueString() == "" {
			return prior
		}
		return quantityStringNull()
	}

	if !prior.IsNull() && !prior.IsUnknown() {
		equal, diags := prior.StringSemanticEquals(context.Background(), quantityStringValue(*api))
		if !diags.HasError() && equal {
			return prior
		}
	}
	return quantityStringValue(*api)
}

func stringFromAPI(api *string, prior types.String, canonicalEmpty bool) types.String {
	if api != nil && *api != "" {
		return types.StringValue(*api)
	}
	if canonicalEmpty {
		return types.StringValue("")
	}
	if !prior.IsNull() && !prior.IsUnknown() && prior.ValueString() == "" {
		return types.StringValue("")
	}
	return types.StringNull()
}

func setFromAPI(api *[]string, prior types.Set, canonicalEmpty bool) types.Set {
	if api != nil && len(*api) > 0 {
		values := make([]attr.Value, 0, len(*api))
		for _, item := range *api {
			values = append(values, types.StringValue(item))
		}
		return types.SetValueMust(types.StringType, values)
	}
	if canonicalEmpty {
		return types.SetValueMust(types.StringType, []attr.Value{})
	}
	if !prior.IsNull() && !prior.IsUnknown() && len(prior.Elements()) == 0 {
		return types.SetValueMust(types.StringType, []attr.Value{})
	}
	return types.SetNull(types.StringType)
}

func mapFromAPI(api *map[string]string, prior types.Map, canonicalEmpty bool) types.Map {
	if api != nil && len(*api) > 0 {
		values := make(map[string]attr.Value, len(*api))
		for key, value := range *api {
			values[key] = types.StringValue(value)
		}
		return types.MapValueMust(types.StringType, values)
	}
	if canonicalEmpty {
		return types.MapValueMust(types.StringType, map[string]attr.Value{})
	}
	if !prior.IsNull() && !prior.IsUnknown() && len(prior.Elements()) == 0 {
		return types.MapValueMust(types.StringType, map[string]attr.Value{})
	}
	return types.MapNull(types.StringType)
}

func networkFromAPI(ctx context.Context, api *kimchiapi.EgressPolicy, prior types.Object, canonicalEmpty bool) (types.Object, diag.Diagnostics) {
	var diags diag.Diagnostics

	var priorNetwork networkModel
	priorIsSet := !prior.IsNull() && !prior.IsUnknown()
	if priorIsSet {
		diags.Append(prior.As(ctx, &priorNetwork, basetypes.ObjectAsOptions{})...)
	}

	if emptyNetworkPolicy(api) {
		if !priorIsSet {
			return types.ObjectNull(networkAttrTypes), diags
		}
		defaultValue := "deny"
		if !priorNetwork.Default.IsNull() && !priorNetwork.Default.IsUnknown() {
			defaultValue = priorNetwork.Default.ValueString()
		}
		object, d := types.ObjectValue(networkAttrTypes, map[string]attr.Value{
			"default": types.StringValue(defaultValue),
			"allowed": setFromAPI(nil, priorNetwork.Allowed, canonicalEmpty),
			"denied":  setFromAPI(nil, priorNetwork.Denied, canonicalEmpty),
		})
		diags.Append(d...)
		return object, diags
	}

	defaultValue := "deny"
	if api.DenyByDefault != nil && !*api.DenyByDefault {
		defaultValue = "allow"
	}

	object, d := types.ObjectValue(networkAttrTypes, map[string]attr.Value{
		"default": types.StringValue(defaultValue),
		"allowed": setFromAPI(api.Allowed, priorNetwork.Allowed, canonicalEmpty),
		"denied":  setFromAPI(api.Denied, priorNetwork.Denied, canonicalEmpty),
	})
	diags.Append(d...)

	return object, diags
}

// clearExternallyRemovedAllowNetwork clears network when an allow policy has
// disappeared. The API always returns denyByDefault for an "allow" policy, so
// an answer without a policy means it was removed outside Terraform and the
// next plan must show that removal.
func clearExternallyRemovedAllowNetwork(model *workspaceTemplateModel, template *kimchiapi.WorkspaceTemplate, state workspaceTemplateModel) {
	var egress *kimchiapi.EgressPolicy
	if template.Spec != nil {
		egress = template.Spec.EgressPolicy
	}
	if emptyNetworkPolicy(egress) && !state.Network.IsNull() && !state.Network.IsUnknown() {
		defaultValue, ok := state.Network.Attributes()["default"].(types.String)
		if ok && !defaultValue.IsNull() && !defaultValue.IsUnknown() && defaultValue.ValueString() == "allow" {
			model.Network = types.ObjectNull(networkAttrTypes)
		}
	}
}

func emptyNetworkPolicy(api *kimchiapi.EgressPolicy) bool {
	return api == nil || (api.DenyByDefault == nil && isEmptySlice(api.Allowed) && isEmptySlice(api.Denied))
}

func isEmptySlice(value *[]string) bool {
	return value == nil || len(*value) == 0
}

func keepDeletedForFromAPI(api *string, prior types.String) types.String {
	if api == nil || *api == "" {
		return types.StringNull()
	}

	apiDuration, err := time.ParseDuration(*api)
	if err != nil {
		if !prior.IsNull() && !prior.IsUnknown() {
			return prior
		}
		return types.StringNull()
	}

	if !prior.IsNull() && !prior.IsUnknown() {
		if priorDuration, err := time.ParseDuration(prior.ValueString()); err == nil && priorDuration == apiDuration {
			return prior
		}
	}

	return types.StringValue(canonicalDuration(apiDuration))
}

func canonicalDuration(d time.Duration) string {
	if d == 0 {
		return "0s"
	}
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", d/time.Hour)
	}
	return d.String()
}

func durationToAPI(value string) (string, error) {
	d, err := time.ParseDuration(value)
	if err != nil {
		return "", fmt.Errorf("must be a Go duration such as \"168h\" or \"0s\"")
	}
	if d == 0 {
		if value != "0s" {
			return "", fmt.Errorf("a zero retention must be written as \"0s\"")
		}
		return "0s", nil
	}
	if d < time.Hour || d > 2160*time.Hour || d%time.Hour != 0 {
		return "", fmt.Errorf("must be \"0s\" or a whole number of hours between 1h and 2160h")
	}
	return fmt.Sprintf("%ds", int64(d/time.Second)), nil
}
