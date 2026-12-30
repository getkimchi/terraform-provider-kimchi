package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const (
	memberDestroyWarning  = "Removing this member removes their access"
	memberProtectedDetail = "The person stays in the organization; Terraform only stops managing them."
	memberMoveSummary     = "The same person is removed by one block and kept by another"
	memberMoveDetail      = "Applying would remove the person from the organization. If you renamed or moved the block, add a `moved` block, for example:\n\n\tmoved {\n\t\tfrom = kimchi_member.ana\n\t\tto   = kimchi_member.people[\"ana@example.com\"]\n\t}\n\nAlternatively, run `terraform state mv` with the old and new resource addresses. If two blocks managed the same person, forget the extra one with `terraform state rm ADDRESS`. Then plan again."
)

func (r *memberResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if r.directory == nil {
		return
	}
	destroying := req.Plan.Raw.IsNull()
	var config, state memberModel
	if !destroying {
		resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	}
	if !req.State.Raw.IsNull() {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	email := config.Email
	if destroying {
		email = state.Email
	}
	if email.IsNull() || email.IsUnknown() {
		return
	}
	replacing := !destroying && !req.State.Raw.IsNull() && !strings.EqualFold(config.Email.ValueString(), state.Email.ValueString())
	note := func(email string, removing bool) bool {
		if !r.directory.notePlannedMember(email, removing) {
			return true
		}
		resp.Diagnostics.AddError(memberMoveSummary, memberMoveDetail)
		return false
	}
	if destroying {
		if !note(email.ValueString(), true) {
			return
		}
	} else {
		if replacing && !note(state.Email.ValueString(), true) {
			return
		}
		// Every retained block opposes removal of its person, even when the
		// block itself has no configuration change in this plan.
		if !note(email.ValueString(), false) {
			return
		}
	}
	directory, err := r.directory.load(ctx)
	if err != nil {
		addMemberAPIError(&resp.Diagnostics, "read members", err)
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
	if replacing {
		previous, inspectErr := inspectMember(directory, r.organizationID, stateUserID, state.Email.ValueString(), catalog)
		if inspectErr != nil {
			resp.Diagnostics.AddError("Cannot identify member", inspectErr.Error())
			return
		}
		r.planDestroy(previous, directory, catalog, resp)
	}
	viewStateUserID := stateUserID
	if replacing {
		viewStateUserID = ""
	}
	view, err := inspectMember(directory, r.organizationID, viewStateUserID, email.ValueString(), catalog)
	if err != nil {
		resp.Diagnostics.AddError("Cannot identify member", err.Error())
		return
	}
	if destroying {
		r.planDestroy(view, directory, catalog, resp)
		return
	}
	if config.Role.IsNull() || config.Role.IsUnknown() {
		return
	}
	wanted := config.Role.ValueString()
	changingRole := view.status != "" && view.role != wanted
	if changingRole && view.status == "active" {
		if err := memberRoleGuard(directory, r.organizationID, view.user.ID, wanted, catalog); err != nil {
			resp.Diagnostics.AddError("This member's role cannot be changed", err.Error())
			return
		}
	}
	if req.State.Raw.IsNull() {
		r.planTakeover(view, wanted, resp)
	}
	if view.status == "invited" && changingRole {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("status"), types.StringUnknown())...)
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("user_id"), types.StringUnknown())...)
	}
}

func (r *memberResource) planTakeover(view memberView, wanted string, resp *resource.ModifyPlanResponse) {
	switch view.status {
	case "active":
		present := view.role
		if present == "" {
			present = "no managed direct role"
		}
		change := "The configured role will be kept."
		if view.role != wanted {
			change = "The role will change to " + wanted + "."
		}
		resp.Diagnostics.AddWarning("Member is already in the organization", fmt.Sprintf("The person is already in the organization. Their present role is %s. %s Removing this block later removes the person from the organization.", present, change))
	case "invited":
		if view.role != wanted {
			resp.Diagnostics.AddWarning("An open invitation will be replaced", "An open invitation has a different role. Applying sends a new invitation with the configured role and cancels the older invitation.")
		}
	}
}

func (r *memberResource) planDestroy(view memberView, directory *kimchiapi.MemberDirectory, catalog memberRoleCatalog, resp *resource.ModifyPlanResponse) {
	if view.status == "" {
		return
	}
	if view.status == "active" && (view.user.ID == directory.MeID || isLastOwner(directory, r.organizationID, view.user.ID, catalog)) {
		reason := "The API key belongs to this person, and a person cannot remove themselves here."
		if view.user.ID != directory.MeID {
			reason = "This is the last owner."
		}
		resp.Diagnostics.AddWarning("This member is protected from removal", reason+" "+memberProtectedDetail)
		return
	}
	detail := "The person's open invitations will be cancelled."
	if view.status == "active" {
		detail = "The person loses access and their API keys stop working. Their workspaces keep running and cost money until an owner deletes them."
	}
	resp.Diagnostics.AddWarning(memberDestroyWarning, detail)
}

func memberRoleGuard(directory *kimchiapi.MemberDirectory, organizationID, userID, wanted string, catalog memberRoleCatalog) error {
	if userID == directory.MeID {
		return fmt.Errorf("nobody can change their own role; ask another owner")
	}
	if err := parentOrganizationRoleGuard(directory.Bindings, organizationID, userID, wanted, catalog); err != nil {
		return err
	}
	if isLastOwner(directory, organizationID, userID, catalog) && memberRoleRank[wanted] < memberRoleRank[memberRoleOwner] {
		return fmt.Errorf("cannot lower the last owner; give the owner role to another person first")
	}
	return higherGuard(directory.Bindings, organizationID, userID, wanted, catalog)
}
