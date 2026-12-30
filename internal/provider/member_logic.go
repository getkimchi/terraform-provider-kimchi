package provider

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const (
	memberRoleOwner  = "owner"
	memberRoleMember = "member"
	memberRoleViewer = "viewer"
)

var memberRoleRank = map[string]int{
	memberRoleOwner:  3,
	memberRoleMember: 2,
	memberRoleViewer: 1,
}

type memberRoleCatalog struct {
	ids                map[string]string
	byRole             map[string]string
	names              map[string]string
	kimchiDefaultRoles map[string]bool
}

func resolveMemberRoles(roles []kimchiapi.OrganizationRole) (memberRoleCatalog, error) {
	catalog := memberRoleCatalog{ids: map[string]string{}, byRole: map[string]string{}, names: map[string]string{}, kimchiDefaultRoles: map[string]bool{}}
	for _, role := range roles {
		canonical := canonicalMemberRoleName(role.Name)
		if canonical == "" || !role.Default {
			continue
		}
		catalog.ids[role.ID] = canonical
		catalog.names[role.ID] = role.Name
		if strings.HasPrefix(role.Name, "Kimchi ") {
			catalog.kimchiDefaultRoles[canonical] = true
		}
		if strings.HasPrefix(role.Name, "Kimchi ") || catalog.byRole[canonical] == "" {
			catalog.byRole[canonical] = role.ID
		}
	}
	for _, role := range []struct {
		canonical string
		label     string
	}{{memberRoleOwner, "Owner"}, {memberRoleMember, "Member"}, {memberRoleViewer, "Viewer"}} {
		if catalog.byRole[role.canonical] == "" {
			return memberRoleCatalog{}, fmt.Errorf("the organization has no default role named Kimchi %s or %s", role.label, role.label)
		}
	}
	return catalog, nil
}

func canonicalMemberRoleName(name string) string {
	switch name {
	case "Owner", "Kimchi Owner":
		return memberRoleOwner
	case "Member", "Kimchi Member":
		return memberRoleMember
	case "Viewer", "Kimchi Viewer":
		return memberRoleViewer
	default:
		return ""
	}
}

type memberView struct {
	status      string
	user        *kimchiapi.MemberUser
	invitations []kimchiapi.MemberInvitation
	role        string
}

func inspectMember(directory *kimchiapi.MemberDirectory, organizationID, stateUserID, email string, catalog memberRoleCatalog) (memberView, error) {
	var view memberView
	if stateUserID != "" {
		for i := range directory.Users {
			if directory.Users[i].ID == stateUserID {
				view.user = &directory.Users[i]
				break
			}
		}
	}
	if view.user == nil {
		for i := range directory.Users {
			if strings.EqualFold(directory.Users[i].Email, email) {
				if view.user != nil {
					return memberView{}, errors.New("more than one account in this organization has this email address; remove one of them in the console before managing this member")
				}
				view.user = &directory.Users[i]
			}
		}
	}
	invitationEmail := email
	if view.user != nil {
		invitationEmail = view.user.Email
	}
	for _, invitation := range directory.Invitations {
		if strings.EqualFold(invitation.Email, invitationEmail) && !invitationBelongsToAnotherProduct(invitation, catalog) {
			view.invitations = append(view.invitations, invitation)
		}
	}
	if view.user != nil {
		view.status = "active"
		view.role = effectiveMemberRole(directory.Bindings, organizationID, view.user.ID, catalog)
		return view, nil
	}
	view.role = effectiveInvitationRole(view.invitations, organizationID, catalog)
	if len(view.invitations) > 0 {
		view.status = "invited"
	}
	return view, nil
}

func effectiveMemberRole(bindings []kimchiapi.RoleBinding, organizationID, userID string, catalog memberRoleCatalog) string {
	result := ""
	for _, binding := range bindings {
		if !bindingIncludesOrganization(binding, organizationID) || !bindingHasUser(binding, userID) {
			continue
		}
		role := catalog.ids[binding.Definition.RoleID]
		if memberRoleRank[role] > memberRoleRank[result] {
			result = role
		}
	}
	return result
}

func effectiveInvitationRole(invitations []kimchiapi.MemberInvitation, organizationID string, catalog memberRoleCatalog) string {
	result := ""
	for _, invitation := range invitations {
		for _, binding := range invitation.Bindings {
			if len(binding.Scopes) != 1 || binding.Scopes[0].Type != "ORGANIZATION" || binding.Scopes[0].ID != organizationID {
				continue
			}
			role := catalog.ids[binding.RoleID]
			if memberRoleRank[role] > memberRoleRank[result] {
				result = role
			}
		}
	}
	return result
}

func invitationBelongsToAnotherProduct(invitation kimchiapi.MemberInvitation, catalog memberRoleCatalog) bool {
	if invitation.Product != "PRODUCT_TYPE_CASTAI" || len(catalog.kimchiDefaultRoles) != 3 {
		return false
	}
	for _, binding := range invitation.Bindings {
		name := catalog.names[binding.RoleID]
		if name != "" && !strings.HasPrefix(name, "Kimchi ") {
			return true
		}
	}
	return false
}

func bindingHasOnlyOrganization(binding kimchiapi.RoleBinding, organizationID string) bool {
	return len(binding.Definition.Scopes) == 1 && binding.Definition.Scopes[0].Organization != nil && binding.Definition.Scopes[0].Organization.ID == organizationID
}

func bindingIncludesOrganization(binding kimchiapi.RoleBinding, organizationID string) bool {
	for _, scope := range binding.Definition.Scopes {
		if scope.Organization != nil && scope.Organization.ID == organizationID {
			return true
		}
	}
	return false
}

func bindingHasUser(binding kimchiapi.RoleBinding, userID string) bool {
	for _, subject := range binding.Definition.Subjects {
		if subject.User != nil && subject.User.ID == userID {
			return true
		}
	}
	return false
}

func bindingOnlyHasUser(binding kimchiapi.RoleBinding, userID string) bool {
	subjects := binding.Definition.Subjects
	return len(subjects) == 1 && subjects[0].User != nil && subjects[0].User.ID == userID && subjects[0].ServiceAccount == nil && subjects[0].Group == nil
}

func higherRoleBindings(bindings []kimchiapi.RoleBinding, organizationID, userID, wanted string, catalog memberRoleCatalog) []kimchiapi.RoleBinding {
	var result []kimchiapi.RoleBinding
	for _, binding := range bindings {
		if !bindingHasUser(binding, userID) || !bindingIncludesOrganization(binding, organizationID) {
			continue
		}
		if memberRoleRank[catalog.ids[binding.Definition.RoleID]] > memberRoleRank[wanted] {
			result = append(result, binding)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

func parentOrganizationRoleGuard(bindings []kimchiapi.RoleBinding, organizationID, userID, wanted string, catalog memberRoleCatalog) error {
	for _, binding := range bindings {
		role := catalog.ids[binding.Definition.RoleID]
		if binding.Definition.ChildOrganizationID != "" && memberRoleRank[role] > memberRoleRank[wanted] && bindingHasUser(binding, userID) && bindingIncludesOrganization(binding, organizationID) {
			return errors.New("the higher role comes from the parent organization; Terraform cannot lower it")
		}
	}
	return nil
}

func higherGuard(bindings []kimchiapi.RoleBinding, organizationID, userID, wanted string, catalog memberRoleCatalog) error {
	if err := parentOrganizationRoleGuard(bindings, organizationID, userID, wanted, catalog); err != nil {
		return err
	}
	for _, binding := range bindings {
		role := catalog.ids[binding.Definition.RoleID]
		if memberRoleRank[role] <= memberRoleRank[wanted] || !bindingHasUser(binding, userID) || !bindingIncludesOrganization(binding, organizationID) {
			continue
		}
		switch binding.ManagedBy {
		case "system", "idp-sync", "sso-default":
			return errors.New("the higher role comes from single sign-on or the system; Terraform cannot lower it")
		}
		if !bindingHasOnlyOrganization(binding, organizationID) {
			return errors.New("a higher-role binding also contains another scope; Terraform cannot change that binding")
		}
	}
	return nil
}

func chooseBindingForRole(bindings []kimchiapi.RoleBinding, organizationID, userID, wanted string, catalog memberRoleCatalog) *kimchiapi.RoleBinding {
	candidates := make([]kimchiapi.RoleBinding, 0)
	for _, binding := range bindings {
		if binding.Definition.ChildOrganizationID != "" || !bindingHasOnlyOrganization(binding, organizationID) || !bindingOnlyHasUser(binding, userID) || catalog.ids[binding.Definition.RoleID] == "" {
			continue
		}
		switch binding.ManagedBy {
		case "system", "idp-sync", "sso-default":
			continue
		}
		if catalog.ids[binding.Definition.RoleID] == wanted {
			return nil
		}
		candidates = append(candidates, binding)
	}
	for _, binding := range bindings {
		if catalog.ids[binding.Definition.RoleID] == wanted && bindingHasOnlyOrganization(binding, organizationID) && bindingHasUser(binding, userID) {
			return nil
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ID < candidates[j].ID })
	if len(candidates) == 0 {
		return nil
	}
	return &candidates[0]
}

func hasDirectRole(bindings []kimchiapi.RoleBinding, organizationID, userID, wanted string, catalog memberRoleCatalog) bool {
	for _, binding := range bindings {
		if bindingIncludesOrganization(binding, organizationID) && bindingHasUser(binding, userID) && catalog.ids[binding.Definition.RoleID] == wanted {
			return true
		}
	}
	return false
}

func isLastOwner(directory *kimchiapi.MemberDirectory, organizationID, userID string, catalog memberRoleCatalog) bool {
	owners := map[string]bool{}
	for _, user := range directory.Users {
		if hasDirectRole(directory.Bindings, organizationID, user.ID, memberRoleOwner, catalog) {
			owners[user.ID] = true
		}
	}
	return owners[userID] && len(owners) == 1
}

func roleBindingForCreate(user kimchiapi.MemberUser, roleID, organizationID string) kimchiapi.NewRoleBinding {
	return kimchiapi.NewRoleBinding{
		Name:        memberRoleBindingName(user.Email),
		Description: "Organization access managed by Terraform.",
		Definition: kimchiapi.RoleBindingDefinition{
			RoleID:   roleID,
			Subjects: []kimchiapi.RoleSubject{{User: &kimchiapi.UserSubject{ID: user.ID, Name: user.Name, Email: user.Email}}},
			Scopes:   []kimchiapi.RoleScope{{Organization: &kimchiapi.RoleScopeID{ID: organizationID}}},
		},
	}
}

func memberRoleBindingName(email string) string {
	name := "Terraform: " + email
	if len(name) <= 249 {
		return name
	}
	name = name[:249]
	for !utf8.ValidString(name) {
		name = name[:len(name)-1]
	}
	return name
}

func removeUserFromBinding(binding kimchiapi.RoleBinding, userID string) kimchiapi.RoleBindingUpdate {
	subjects := make([]kimchiapi.RoleSubject, 0, len(binding.Definition.Subjects))
	for _, subject := range binding.Definition.Subjects {
		if subject.User != nil && subject.User.ID == userID {
			continue
		}
		subjects = append(subjects, subject)
	}
	binding.Definition.Subjects = subjects
	return kimchiapi.RoleBindingUpdate{Name: binding.Name, Description: binding.Description, Definition: binding.Definition}
}
