package provider

import (
	"context"
	"errors"
	"sort"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func (r *memberResource) applyActiveRole(ctx context.Context, diags *diag.Diagnostics, directory *kimchiapi.MemberDirectory, catalog memberRoleCatalog, user kimchiapi.MemberUser, wanted string) (*kimchiapi.MemberDirectory, error) {
	if effectiveMemberRole(directory.Bindings, r.organizationID, user.ID, catalog) == wanted {
		return directory, nil
	}
	if err := memberRoleGuard(directory, r.organizationID, user.ID, wanted, catalog); err != nil {
		diags.AddError("This member's role cannot be changed", err.Error())
		return directory, err
	}
	if !hasDirectRole(directory.Bindings, r.organizationID, user.ID, wanted, catalog) {
		if binding := chooseBindingForRole(directory.Bindings, r.organizationID, user.ID, wanted, catalog); binding != nil {
			update := kimchiapi.RoleBindingUpdate{Name: binding.Name, Description: binding.Description, Definition: binding.Definition}
			update.Definition.RoleID = catalog.byRole[wanted]
			if err := r.patchRoleBinding(ctx, diags, binding.ID, update); err != nil {
				return directory, err
			}
		} else {
			binding := roleBindingForCreate(user, catalog.byRole[wanted], r.organizationID)
			if err := r.postRoleBinding(ctx, diags, catalog, binding); err != nil {
				return directory, err
			}
		}
		var err error
		directory, err = r.directory.refreshAfterWrite(ctx)
		if err != nil {
			addMemberAPIError(diags, "read", err)
			return directory, err
		}
		if !hasDirectRole(directory.Bindings, r.organizationID, user.ID, wanted, catalog) {
			err := errors.New("wanted direct role was not present after the role grant")
			diags.AddError("Member role grant did not take effect", "After assigning the configured role and reading the bindings again, the person still has no direct binding with that role. Higher-role bindings were not changed.")
			return directory, err
		}
	}

	for _, higher := range higherRoleBindings(directory.Bindings, r.organizationID, user.ID, wanted, catalog) {
		binding := roleBindingByID(directory.Bindings, higher.ID)
		if binding == nil {
			continue
		}
		if memberRoleRank[catalog.ids[binding.Definition.RoleID]] <= memberRoleRank[wanted] {
			continue
		}
		// The grant and every preceding removal refresh the directory while the
		// write lock is held. Recheck caller and last-owner safety immediately
		// before this request so the wanted role can remain without lowering owner.
		if err := memberRoleGuard(directory, r.organizationID, user.ID, wanted, catalog); err != nil {
			diags.AddError("This member's role cannot be changed", err.Error())
			return directory, err
		}
		var err error
		if bindingOnlyHasUser(*binding, user.ID) {
			err = r.removeRoleBinding(ctx, diags, binding.ID)
		} else {
			update := removeUserFromBinding(*binding, user.ID)
			err = r.patchRoleBinding(ctx, diags, binding.ID, update)
		}
		if err != nil {
			return directory, err
		}
		directory, err = r.directory.refreshAfterWrite(ctx)
		if err != nil {
			addMemberAPIError(diags, "read", err)
			return directory, err
		}
	}
	actual := effectiveMemberRole(directory.Bindings, r.organizationID, user.ID, catalog)
	if actual != wanted {
		diags.AddError("Member role change did not take effect", "After changing the direct bindings, the role that counts is "+displayMemberRole(actual)+".")
		return directory, errors.New("effective role did not match")
	}
	return directory, nil
}

func roleBindingByID(bindings []kimchiapi.RoleBinding, id string) *kimchiapi.RoleBinding {
	for i := range bindings {
		if bindings[i].ID == id {
			return &bindings[i]
		}
	}
	return nil
}

func displayMemberRole(role string) string {
	if role == "" {
		return "no managed direct role"
	}
	return role
}

func (r *memberResource) postRoleBinding(ctx context.Context, diags *diag.Diagnostics, catalog memberRoleCatalog, binding kimchiapi.NewRoleBinding) error {
	err := r.client().CreateRoleBinding(ctx, r.organizationID, binding)
	if err == nil {
		r.directory.wrote()
		return nil
	}
	if !unclearAPIWrite(err) {
		addMemberAPIError(diags, "give a role to", err)
		return err
	}
	fresh, readErr := r.directory.refreshAfterWrite(ctx)
	if readErr != nil {
		addMemberUnclearWrite(diags, err)
		return readErr
	}
	userID := ""
	for _, subject := range binding.Definition.Subjects {
		if subject.User != nil {
			userID = subject.User.ID
		}
	}
	if userID != "" && hasDirectRole(fresh.Bindings, r.organizationID, userID, catalog.ids[binding.Definition.RoleID], catalog) {
		return nil
	}
	addMemberUnclearWrite(diags, err)
	return err
}

func (r *memberResource) patchRoleBinding(ctx context.Context, diags *diag.Diagnostics, bindingID string, update kimchiapi.RoleBindingUpdate) error {
	err := r.client().UpdateRoleBinding(ctx, r.organizationID, bindingID, update)
	if err == nil {
		r.directory.wrote()
		return nil
	}
	if !unclearAPIWrite(err) {
		addMemberAPIError(diags, "change a role binding for", err)
		return err
	}
	fresh, readErr := r.directory.refreshAfterWrite(ctx)
	if readErr != nil {
		addMemberUnclearWrite(diags, err)
		return readErr
	}
	binding := roleBindingByID(fresh.Bindings, bindingID)
	if binding != nil && roleBindingDefinitionIDsEqual(binding.Definition, update.Definition) {
		return nil
	}
	addMemberUnclearWrite(diags, err)
	return err
}

func roleBindingDefinitionIDsEqual(left, right kimchiapi.RoleBindingDefinition) bool {
	return left.ChildOrganizationID == right.ChildOrganizationID &&
		left.RoleID == right.RoleID &&
		equalMemberIDs(roleBindingSubjectIDs(left.Subjects), roleBindingSubjectIDs(right.Subjects)) &&
		equalMemberIDs(roleBindingScopeIDs(left.Scopes), roleBindingScopeIDs(right.Scopes))
}

func roleBindingSubjectIDs(subjects []kimchiapi.RoleSubject) []string {
	ids := make([]string, 0, len(subjects))
	for _, subject := range subjects {
		if subject.User != nil {
			ids = append(ids, "user\x00"+subject.User.ID)
		}
		if subject.ServiceAccount != nil {
			ids = append(ids, "serviceAccount\x00"+subject.ServiceAccount.ID)
		}
		if subject.Group != nil {
			ids = append(ids, "group\x00"+subject.Group.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

func roleBindingScopeIDs(scopes []kimchiapi.RoleScope) []string {
	ids := make([]string, 0, len(scopes))
	for _, scope := range scopes {
		if scope.Organization != nil {
			ids = append(ids, "organization\x00"+scope.Organization.ID)
		}
		if scope.Cluster != nil {
			ids = append(ids, "cluster\x00"+scope.Cluster.ID)
		}
		if scope.Resource != nil {
			ids = append(ids, "resource\x00"+scope.Resource.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

func equalMemberIDs(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func (r *memberResource) removeRoleBinding(ctx context.Context, diags *diag.Diagnostics, bindingID string) error {
	err := r.client().DeleteRoleBinding(ctx, r.organizationID, bindingID)
	if err == nil {
		r.directory.wrote()
		return nil
	}
	if !unclearAPIWrite(err) {
		addMemberAPIError(diags, "remove a role binding for", err)
		return err
	}
	fresh, readErr := r.directory.refreshAfterWrite(ctx)
	if readErr != nil {
		addMemberUnclearWrite(diags, err)
		return readErr
	}
	if roleBindingByID(fresh.Bindings, bindingID) == nil {
		return nil
	}
	addMemberUnclearWrite(diags, err)
	return err
}
