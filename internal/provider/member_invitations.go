package provider

import (
	"context"
	"fmt"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func (r *memberResource) applyInvitations(ctx context.Context, diags *diag.Diagnostics, warnings *diag.Diagnostics, directory *kimchiapi.MemberDirectory, catalog memberRoleCatalog, view memberView, email, wanted string) (*kimchiapi.MemberDirectory, error) {
	keepID := matchingInvitationID(view.invitations, r.organizationID, wanted, catalog)
	unclearCreate := false
	if keepID == "" {
		createdID, err := r.client().CreateInvitation(ctx, r.organizationID, email, catalog.byRole[wanted])
		if err != nil {
			if unclearAPIWrite(err) {
				unclearCreate = true
			} else if httpStatus := apiErrorStatus(err); httpStatus != 400 {
				invitationBadRequest(diags, directory, err)
				return directory, err
			} else {
				// A concurrent acceptance makes the invitation POST fail with 400.
				// Only fresh membership data distinguishes that case from other 400s.
				fresh, readErr := r.directory.refreshAfterWrite(ctx)
				if readErr != nil {
					addMemberAPIError(diags, "read", readErr)
					return directory, readErr
				}
				freshView, inspectErr := inspectMember(fresh, r.organizationID, "", email, catalog)
				if inspectErr != nil {
					diags.AddError("Cannot identify member after inviting", inspectErr.Error())
					return fresh, inspectErr
				}
				if freshView.status == "active" {
					return r.applyJoinedMember(ctx, diags, fresh, catalog, freshView, wanted)
				}
				invitationBadRequest(diags, fresh, err)
				return fresh, err
			}
		} else {
			keepID = createdID
		}
		fresh, readErr := r.directory.refreshAfterWrite(ctx)
		if readErr != nil {
			if unclearCreate {
				addMemberUnclearWrite(diags, err)
			} else {
				addMemberAPIError(diags, "read", readErr)
			}
			return directory, readErr
		}
		directory = fresh
		freshView, inspectErr := inspectMember(directory, r.organizationID, "", email, catalog)
		if inspectErr != nil {
			diags.AddError("Cannot identify member after inviting", inspectErr.Error())
			return directory, inspectErr
		}
		if freshView.status == "active" {
			return r.applyJoinedMember(ctx, diags, directory, catalog, freshView, wanted)
		}
		if keepID == "" {
			keepID = matchingInvitationID(freshView.invitations, r.organizationID, wanted, catalog)
		}
		if keepID == "" || !invitationExists(freshView.invitations, keepID) {
			if unclearCreate {
				addMemberUnclearWrite(diags, err)
			} else {
				diags.AddError("Invitation did not arrive in this organization", "After creating it, Terraform could not find an open invitation with the configured role in this organization.")
			}
			return directory, errMemberWriteNotConfirmed
		}
		if unclearCreate {
			warnings.AddWarning("Invitation arrived, but its email may not have been sent", "The invitation is present with the wanted role, but the create request did not receive a clear answer. Use terraform apply -replace=... to send it again.")
		}
		view = freshView
	}

	for _, invitation := range view.invitations {
		if invitation.ID == keepID {
			continue
		}
		if err := r.deleteInvitation(ctx, diags, invitation.ID); err != nil {
			return directory, err
		}
		fresh, readErr := r.directory.refreshAfterWrite(ctx)
		if readErr != nil {
			addMemberAPIError(diags, "read", readErr)
			return directory, readErr
		}
		directory = fresh
	}
	freshView, err := inspectMember(directory, r.organizationID, "", email, catalog)
	if err != nil {
		diags.AddError("Cannot identify member", err.Error())
		return directory, err
	}
	if freshView.status == "active" {
		return r.applyJoinedMember(ctx, diags, directory, catalog, freshView, wanted)
	}
	if freshView.status == "invited" && (len(freshView.invitations) != 1 || freshView.role != wanted) {
		diags.AddError("Invitation cleanup was not confirmed", fmt.Sprintf("Terraform found %d open invitations with a role of %q; exactly one invitation with role %q is required.", len(freshView.invitations), freshView.role, wanted))
		return directory, errMemberWriteNotConfirmed
	}
	return directory, nil
}

func (r *memberResource) applyJoinedMember(ctx context.Context, diags *diag.Diagnostics, directory *kimchiapi.MemberDirectory, catalog memberRoleCatalog, view memberView, wanted string) (*kimchiapi.MemberDirectory, error) {
	for _, invitation := range view.invitations {
		if err := r.deleteInvitation(ctx, diags, invitation.ID); err != nil {
			return directory, err
		}
		fresh, err := r.directory.refreshAfterWrite(ctx)
		if err != nil {
			addMemberAPIError(diags, "read", err)
			return directory, err
		}
		directory = fresh
	}
	freshView, err := inspectMember(directory, r.organizationID, view.user.ID, view.user.Email, catalog)
	if err != nil {
		diags.AddError("Cannot identify member after they joined", err.Error())
		return directory, err
	}
	if freshView.status != "active" || len(freshView.invitations) != 0 {
		diags.AddError("Member invitation cleanup was not confirmed", "The person joined while their invitation was changing, but fresh data still shows an open invitation or no active membership. Run Terraform again to check the person before changing anything else.")
		return directory, errMemberWriteNotConfirmed
	}
	return r.applyActiveRole(ctx, diags, directory, catalog, *freshView.user, wanted)
}

func matchingInvitationID(invitations []kimchiapi.MemberInvitation, organizationID, wanted string, catalog memberRoleCatalog) string {
	var matches []string
	for _, invitation := range invitations {
		if effectiveInvitationRole([]kimchiapi.MemberInvitation{invitation}, organizationID, catalog) == wanted {
			matches = append(matches, invitation.ID)
		}
	}
	sort.Strings(matches)
	if len(matches) == 0 {
		return ""
	}
	return matches[0]
}

func invitationExists(invitations []kimchiapi.MemberInvitation, id string) bool {
	for _, invitation := range invitations {
		if invitation.ID == id {
			return true
		}
	}
	return false
}

func (r *memberResource) deleteInvitation(ctx context.Context, diags *diag.Diagnostics, invitationID string) error {
	err := r.client().DeleteInvitation(ctx, r.organizationID, invitationID)
	if err == nil {
		r.directory.wrote()
		return nil
	}
	if !unclearAPIWrite(err) {
		addMemberAPIError(diags, "cancel invitation for", err)
		return err
	}
	fresh, readErr := r.directory.refreshAfterWrite(ctx)
	if readErr != nil {
		addMemberUnclearWrite(diags, err)
		return readErr
	}
	if invitationExists(fresh.Invitations, invitationID) {
		addMemberUnclearWrite(diags, err)
		return err
	}
	return nil
}
