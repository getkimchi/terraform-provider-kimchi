package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func (r *memberResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan memberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	state, warnings, ok := r.applyMember(ctx, &resp.Diagnostics, plan.Email.ValueString(), plan.Role.ValueString(), "", false, false)
	resp.Diagnostics.Append(warnings...)
	if !ok {
		return
	}
	state.Email = plan.Email
	state.ID = types.StringValue(strings.ToLower(plan.Email.ValueString()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *memberResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, prior memberModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &prior)...)
	if resp.Diagnostics.HasError() {
		return
	}
	userID := ""
	if !prior.UserID.IsNull() && !prior.UserID.IsUnknown() {
		userID = prior.UserID.ValueString()
	}
	wasActive := !prior.Status.IsNull() && !prior.Status.IsUnknown() && prior.Status.ValueString() == "active"
	state, warnings, ok := r.applyMember(ctx, &resp.Diagnostics, plan.Email.ValueString(), plan.Role.ValueString(), userID, false, wasActive)
	resp.Diagnostics.Append(warnings...)
	if !ok {
		return
	}
	state.Email = plan.Email
	state.ID = types.StringValue(strings.ToLower(plan.Email.ValueString()))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *memberResource) applyMember(ctx context.Context, diags *diag.Diagnostics, email, wanted, stateUserID string, destroying, wasActive bool) (memberModel, diag.Diagnostics, bool) {
	directory, err := r.directory.lockWrite(ctx)
	if err != nil {
		addMemberAPIError(diags, "read", err)
		return memberModel{}, nil, false
	}
	defer r.directory.unlockWrite()
	var warnings diag.Diagnostics
	current := memberModel{}
	email = strings.ToLower(email)
	catalog, err := resolveMemberRoles(directory.Roles)
	if err != nil {
		diags.AddError("Cannot resolve organization roles", err.Error())
		return current, warnings, false
	}
	view, err := inspectMember(directory, r.organizationID, stateUserID, email, catalog)
	if err != nil {
		diags.AddError("Cannot identify member", err.Error())
		return current, warnings, false
	}
	if destroying {
		return current, warnings, r.applyDestroy(ctx, diags, &warnings, directory, catalog, view, stateUserID, email)
	}
	if wasActive && view.status != "active" {
		diags.AddError("Member left the organization", "The person left the organization after the plan was made; run Terraform again.")
		return current, warnings, false
	}
	switch view.status {
	case "active":
		directory, err = r.applyActiveRole(ctx, diags, directory, catalog, *view.user, wanted)
	case "invited", "":
		directory, err = r.applyInvitations(ctx, diags, &warnings, directory, catalog, view, email, wanted)
	}
	if err != nil || diags.HasError() {
		return current, warnings, false
	}
	view, err = inspectMember(directory, r.organizationID, stateUserID, email, catalog)
	if err != nil {
		diags.AddError("Cannot identify member after the change", err.Error())
		return current, warnings, false
	}
	if view.role != wanted || view.status == "" {
		diags.AddError("Member role is not the configured role", fmt.Sprintf("After the change, the role that counts is %q and status is %q; Terraform cannot confirm the requested %q role.", view.role, view.status, wanted))
		return current, warnings, false
	}
	current = memberStateFromView(view)
	return current, warnings, true
}

func memberStateFromView(view memberView) memberModel {
	state := memberModel{Status: types.StringValue(view.status), Role: nullableMemberString(view.role), UserID: types.StringNull()}
	if view.user != nil {
		state.UserID = types.StringValue(view.user.ID)
	}
	return state
}

func (r *memberResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state memberModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	userID := ""
	if !state.UserID.IsNull() && !state.UserID.IsUnknown() {
		userID = state.UserID.ValueString()
	}
	_, warnings, _ := r.applyMember(ctx, &resp.Diagnostics, state.Email.ValueString(), "", userID, true, false)
	resp.Diagnostics.Append(warnings...)
}

func (r *memberResource) applyDestroy(ctx context.Context, diags *diag.Diagnostics, warnings *diag.Diagnostics, directory *kimchiapi.MemberDirectory, catalog memberRoleCatalog, view memberView, stateUserID, email string) bool {
	if view.status == "" {
		return true
	}
	for _, invitation := range view.invitations {
		if err := r.deleteInvitation(ctx, diags, invitation.ID); err != nil {
			return false
		}
		fresh, err := r.directory.refreshAfterWrite(ctx)
		if err != nil {
			addMemberAPIError(diags, "read", err)
			return false
		}
		directory = fresh
	}
	freshView, err := inspectMember(directory, r.organizationID, stateUserID, email, catalog)
	if err != nil {
		diags.AddError("Cannot identify member after cancelling invitations", err.Error())
		return false
	}
	if len(freshView.invitations) != 0 {
		diags.AddError("Member removal was not confirmed", "Fresh data still shows an open invitation for this person after cancellation. Run Terraform again to check and finish the removal.")
		return false
	}
	if freshView.status == "active" && (freshView.user.ID == directory.MeID || isLastOwner(directory, r.organizationID, freshView.user.ID, catalog)) {
		reason := "The API key belongs to this person, and a person cannot remove themselves here."
		if freshView.user.ID != directory.MeID {
			reason = "This is the last owner."
		}
		warnings.AddWarning("This member is protected from removal", reason+" "+memberProtectedDetail)
		return true
	}
	if freshView.status != "active" {
		return true
	}

	userID := freshView.user.ID
	removalEmail := freshView.user.Email
	removeErr := r.client().RemoveOrganizationUser(ctx, r.organizationID, userID)
	if removeErr != nil && !unclearAPIWrite(removeErr) {
		addMemberAPIError(diags, "remove", removeErr)
		return false
	}
	fresh, readErr := r.directory.refreshAfterWrite(ctx)
	if readErr != nil {
		if removeErr != nil {
			addMemberUnclearWrite(diags, removeErr)
		} else {
			addMemberAPIError(diags, "read", readErr)
		}
		return false
	}
	finalView, inspectErr := inspectMember(fresh, r.organizationID, "", removalEmail, catalog)
	if inspectErr != nil {
		diags.AddError("Cannot identify member after removal", inspectErr.Error())
		return false
	}
	if finalView.status != "" {
		if removeErr != nil {
			addMemberUnclearWrite(diags, removeErr)
		} else {
			diags.AddError("Member removal was not confirmed", "Fresh data still shows this person or an open invitation for them. Run Terraform again to check and finish the removal.")
		}
		return false
	}
	return true
}

func (r *memberResource) client() *kimchiapi.Client {
	return r.directory.client
}

func invitationBadRequest(diags *diag.Diagnostics, directory *kimchiapi.MemberDirectory, err error) {
	if apiErrorStatus(err) == http.StatusBadRequest {
		callerInOrganization := false
		for _, user := range directory.Users {
			callerInOrganization = callerInOrganization || user.ID == directory.MeID
		}
		if !callerInOrganization {
			diags.AddError("A service account cannot invite people", "The API key does not belong to a person in this organization. A service account cannot invite people. Use the API key of a person who is an organization owner.")
			return
		}
	}
	addMemberAPIError(diags, "invite", err)
}

var errMemberWriteNotConfirmed = errors.New("member write was not confirmed")
