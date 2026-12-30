package provider

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

type memberModel struct {
	ID     types.String `tfsdk:"id"`
	Email  types.String `tfsdk:"email"`
	Role   types.String `tfsdk:"role"`
	Status types.String `tfsdk:"status"`
	UserID types.String `tfsdk:"user_id"`
}

type memberResource struct {
	organizationID string
	directory      *memberDirectoryStore
}

func NewMemberResource() resource.Resource {
	return &memberResource{}
}

func (r *memberResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_member"
}

func (r *memberResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "One person's access to an organization, by invitation or direct organization role.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description:   "The email address in lower case.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"email": schema.StringAttribute{
				Description:   "Email address of exactly one person. Changing to another person replaces the resource.",
				Required:      true,
				Validators:    []validator.String{stringValidator{summary: "Invalid email", validate: validateMemberEmail}},
				PlanModifiers: []planmodifier.String{memberEmailPlanModifier{}},
			},
			"role": schema.StringAttribute{
				Description: "Highest direct organization role: owner, member or viewer.",
				Required:    true,
				Validators:  []validator.String{stringvalidator.OneOf(memberRoleOwner, memberRoleMember, memberRoleViewer)},
			},
			"status": schema.StringAttribute{
				Description:   "`invited` until the person joins, then `active`.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"user_id": schema.StringAttribute{
				Description:   "The person's user ID; null until they join.",
				Computed:      true,
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
		},
	}
}

func validateMemberEmail(value string) error {
	if value == "" {
		return fmt.Errorf("must not be empty")
	}
	for _, char := range value {
		if unicode.IsSpace(char) {
			return fmt.Errorf("must contain one plain email address without spaces or a display name")
		}
	}
	if strings.ContainsAny(value, "<>") || strings.Count(value, "@") != 1 {
		return fmt.Errorf("must contain one plain email address with exactly one @ and no display name")
	}
	parts := strings.SplitN(value, "@", 2)
	if parts[0] == "" || parts[1] == "" {
		return fmt.Errorf("must have text on both sides of @")
	}
	return nil
}

func (r *memberResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *providerData, got %T. This is a bug in the provider.", req.ProviderData))
		return
	}
	r.organizationID = requireOrganization(data, resp)
	r.directory = data.members
}

func (r *memberResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state memberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	directory, err := r.directory.load(ctx)
	if err != nil {
		addMemberAPIError(&resp.Diagnostics, "read", err)
		return
	}
	catalog, err := resolveMemberRoles(directory.Roles)
	if err != nil {
		resp.Diagnostics.AddError("Cannot resolve organization roles", err.Error())
		return
	}
	stateUserID := ""
	if !state.UserID.IsNull() && !state.UserID.IsUnknown() {
		stateUserID = state.UserID.ValueString()
	}
	view, err := inspectMember(directory, r.organizationID, stateUserID, state.Email.ValueString(), catalog)
	if err != nil {
		resp.Diagnostics.AddError("Cannot identify member", err.Error())
		return
	}
	if view.status == "" {
		if state.Status.IsNull() {
			resp.Diagnostics.AddError("Member not found", "No person or open invitation with this email address was found in the configured organization.")
			return
		}
		previousStatus := state.Status.ValueString()
		resp.State.RemoveResource(ctx)
		if previousStatus == "active" {
			resp.Diagnostics.AddWarning("Member is no longer in the organization", "The person is no longer in the organization. Applying invites them again. Remove this block if they left on purpose.")
		} else {
			resp.Diagnostics.AddWarning("Invitation is no longer open", "The invitation expired after 5 days or was cancelled. Applying sends a new one.")
		}
		return
	}
	state.ID = types.StringValue(strings.ToLower(state.Email.ValueString()))
	state.Status = types.StringValue(view.status)
	state.Role = nullableMemberString(view.role)
	if view.status == "active" {
		state.UserID = types.StringValue(view.user.ID)
	} else {
		state.UserID = types.StringNull()
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func nullableMemberString(value string) types.String {
	if value == "" {
		return types.StringNull()
	}
	return types.StringValue(value)
}

func (r *memberResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if err := validateMemberEmail(req.ID); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), types.StringValue(strings.ToLower(req.ID)))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("email"), types.StringValue(req.ID))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("user_id"), types.StringNull())...)
}
