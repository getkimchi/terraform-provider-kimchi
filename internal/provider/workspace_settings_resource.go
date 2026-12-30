package provider

import (
	"context"
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const workspaceSettingsReplacementWarning = "Workspace settings will replace values saved outside Terraform"

type workspaceSettingsResource struct {
	client         *kimchiapi.Client
	organizationID string
}

func NewWorkspaceSettingsResource() resource.Resource {
	return &workspaceSettingsResource{}
}

func (r *workspaceSettingsResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace_settings"
}

func (r *workspaceSettingsResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Organization-wide deletion settings copied to workspaces when they are created.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "Organization ID. One organization has one set of workspace settings.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"keep_deleted_for": schema.StringAttribute{
				Description: "How long a deleted workspace can be restored. A Go duration in whole hours from 1h to 2160h (90 days), such as 168h.",
				Required:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid keep_deleted_for", validate: validateWorkspaceSettingsKeepDeletedFor},
				},
				PlanModifiers: []planmodifier.String{sameDurationAsState{}},
			},
			"allow_template_keep_deleted_for": schema.BoolAttribute{
				Description: "Whether a workspace template's keep_deleted_for value is used for new workspaces. Defaults to true. When false, the organization-wide value is used instead.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(true),
			},
		},
	}
}

func (r *workspaceSettingsResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *providerData, got %T. This is a bug in the provider.", req.ProviderData))
		return
	}
	r.client = data.client
	r.organizationID = requireOrganization(data, resp)
}

func (r *workspaceSettingsResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.client == nil || req.Plan.Raw.IsNull() {
		return
	}
	var plan workspaceSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() || plan.KeepDeletedFor.IsNull() || plan.KeepDeletedFor.IsUnknown() ||
		plan.AllowTemplateKeepDeletedFor.IsNull() || plan.AllowTemplateKeepDeletedFor.IsUnknown() {
		return
	}
	if !req.State.Raw.IsNull() {
		return
	}

	current, err := r.client.GetWorkspaceSettings(ctx, r.organizationID)
	if err != nil || current.UpdateTime == nil {
		return
	}
	desired, err := workspaceSettingsToAPI(plan)
	if err != nil || workspaceSettingsEqual(current, &desired) || workspaceSettingsMatchPlatformDefaults(current) {
		return
	}

	currentDuration, err := time.ParseDuration(current.Deletion.ArchiveRetention)
	if err != nil {
		return
	}
	resp.Diagnostics.AddWarning(
		workspaceSettingsReplacementWarning,
		fmt.Sprintf("The current organization settings are keep_deleted_for = %q and allow_template_keep_deleted_for = %t. Applying replaces them with keep_deleted_for = %q and allow_template_keep_deleted_for = %t. To keep the current values instead, use these values in the configuration.",
			canonicalDuration(currentDuration), current.Deletion.TemplateArchiveRetentionEnabled,
			plan.KeepDeletedFor.ValueString(), plan.AllowTemplateKeepDeletedFor.ValueBool()),
	)
}

func (r *workspaceSettingsResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan workspaceSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	settings, err := workspaceSettingsToAPI(plan)
	if err != nil {
		resp.Diagnostics.AddError("Invalid workspace settings", err.Error())
		return
	}
	updated, ok := r.putWorkspaceSettings(ctx, &resp.Diagnostics, settings)
	if !ok {
		return
	}
	plan.ID = types.StringValue(r.organizationID)
	resp.Diagnostics.Append(resp.State.Set(ctx, workspaceSettingsState(plan, updated))...)
}

func (r *workspaceSettingsResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workspaceSettingsModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	settings, err := r.client.GetWorkspaceSettings(ctx, r.organizationID)
	if err != nil {
		addWorkspaceSettingsAPIError(&resp.Diagnostics, "read", err)
		return
	}
	state.ID = types.StringValue(r.organizationID)
	resp.Diagnostics.Append(resp.State.Set(ctx, workspaceSettingsState(state, settings))...)
}

func (r *workspaceSettingsResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan workspaceSettingsModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	settings, err := workspaceSettingsToAPI(plan)
	if err != nil {
		resp.Diagnostics.AddError("Invalid workspace settings", err.Error())
		return
	}
	updated, ok := r.putWorkspaceSettings(ctx, &resp.Diagnostics, settings)
	if !ok {
		return
	}
	plan.ID = types.StringValue(r.organizationID)
	resp.Diagnostics.Append(resp.State.Set(ctx, workspaceSettingsState(plan, updated))...)
}

func (r *workspaceSettingsResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	current, err := r.client.GetWorkspaceSettings(ctx, r.organizationID)
	if err != nil {
		addWorkspaceSettingsAPIError(&resp.Diagnostics, "read", err)
		return
	}
	if current.Deletion.DefaultArchiveRetention == nil || *current.Deletion.DefaultArchiveRetention == "" {
		resp.Diagnostics.AddError("Workspace settings default is missing", "The Kimchi API did not return defaultArchiveRetention. Terraform cannot restore the platform default without guessing. No settings were changed.")
		return
	}
	if _, err := time.ParseDuration(*current.Deletion.DefaultArchiveRetention); err != nil {
		resp.Diagnostics.AddError("Workspace settings default is invalid", fmt.Sprintf("The Kimchi API returned an invalid defaultArchiveRetention value %q. No settings were changed.", *current.Deletion.DefaultArchiveRetention))
		return
	}
	defaults := kimchiapi.WorkspaceSettings{Deletion: kimchiapi.WorkspaceDeletionSettings{
		ArchiveRetention:                *current.Deletion.DefaultArchiveRetention,
		TemplateArchiveRetentionEnabled: true,
	}}
	r.putWorkspaceSettings(ctx, &resp.Diagnostics, defaults)
}

func (r *workspaceSettingsResource) putWorkspaceSettings(ctx context.Context, diags *diag.Diagnostics, settings kimchiapi.WorkspaceSettings) (*kimchiapi.WorkspaceSettings, bool) {
	updated, err := r.client.UpdateWorkspaceSettings(ctx, r.organizationID, settings)
	if err == nil {
		return updated, true
	}
	if !unclearAPIWrite(err) {
		addWorkspaceSettingsAPIError(diags, "change", err)
		return nil, false
	}

	current, readErr := r.client.GetWorkspaceSettings(ctx, r.organizationID)
	if readErr == nil && workspaceSettingsEqual(current, &settings) {
		return current, true
	}
	addWorkspaceSettingsUnclearWriteError(diags, err)
	return nil, false
}

func workspaceSettingsState(prior workspaceSettingsModel, settings *kimchiapi.WorkspaceSettings) *workspaceSettingsModel {
	model := workspaceSettingsModelFromAPI(settings, prior)
	return &model
}

func (r *workspaceSettingsResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if err := kimchiapi.ValidateID("organization id", req.ID); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	if req.ID != r.organizationID {
		resp.Diagnostics.AddError("Cannot import workspace settings from another organization", fmt.Sprintf("The import ID %q is not the configured provider organization %q. Import the settings with ID %q, or configure the provider for organization %q.", req.ID, r.organizationID, r.organizationID, req.ID))
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
