package provider

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func testMemberCatalog(t *testing.T) memberRoleCatalog {
	t.Helper()
	catalog, err := resolveMemberRoles([]kimchiapi.OrganizationRole{
		{ID: "owner", Name: "Owner", Default: true},
		{ID: "member", Name: "Member", Default: true},
		{ID: "viewer", Name: "Viewer", Default: true},
		{ID: "k-owner", Name: "Kimchi Owner", Default: true},
		{ID: "k-member", Name: "Kimchi Member", Default: true},
		{ID: "k-viewer", Name: "Kimchi Viewer", Default: true},
		{ID: "custom", Name: "Member", Default: false},
		{ID: "analyst", Name: "Analyst", Default: false},
	})
	if err != nil {
		t.Fatal(err)
	}
	return catalog
}

func TestResolveMemberRoles(t *testing.T) {
	catalog := testMemberCatalog(t)
	for role, id := range map[string]string{memberRoleOwner: "k-owner", memberRoleMember: "k-member", memberRoleViewer: "k-viewer"} {
		if catalog.byRole[role] != id {
			t.Errorf("selected ID for %s = %q, want %q", role, catalog.byRole[role], id)
		}
	}
	if catalog.ids["owner"] != memberRoleOwner || catalog.ids["k-owner"] != memberRoleOwner {
		t.Error("ordinary and Kimchi role names do not resolve to the same role")
	}
	if catalog.ids["custom"] != "" || catalog.ids["analyst"] != "" {
		t.Error("custom and unrelated roles were included")
	}
	_, err := resolveMemberRoles([]kimchiapi.OrganizationRole{{ID: "owner", Name: "Owner", Default: true}})
	if err == nil || !strings.Contains(err.Error(), "Kimchi Member or Member") {
		t.Fatalf("missing roles error = %v", err)
	}
}

func TestValidateMemberEmailTable(t *testing.T) {
	for _, email := range []string{"ana@example.com", "Ana.Example+tag@example-domain.com"} {
		if err := validateMemberEmail(email); err != nil {
			t.Errorf("valid email %q: %v", email, err)
		}
	}
	for _, email := range []string{"", " ana@example.com", "ana @example.com", "anaexample.com", "a@@example.com", "@example.com", "ana@", "Name <ana@example.com>"} {
		if err := validateMemberEmail(email); err == nil {
			t.Errorf("invalid email %q was accepted", email)
		}
	}
}

func TestEffectiveMemberRoleTable(t *testing.T) {
	catalog := testMemberCatalog(t)
	base := fakeMemberBinding("base", "user-a", "viewer")
	base.ID = "viewer"
	member := fakeMemberBinding("member", "user-a", "member")
	ownerShared := fakeMemberBinding("owner", "user-a", "k-owner")
	ownerShared.Definition.Subjects = append(ownerShared.Definition.Subjects, kimchiapi.RoleSubject{User: &kimchiapi.UserSubject{ID: "user-b"}})
	cluster := fakeMemberBinding("cluster", "user-a", "k-owner")
	cluster.Definition.Scopes = []kimchiapi.RoleScope{{Cluster: &kimchiapi.RoleScopeID{ID: "cluster-1"}}}
	mixedScope := fakeMemberBinding("mixed", "user-a", "k-owner")
	mixedScope.Definition.Scopes = append(mixedScope.Definition.Scopes, kimchiapi.RoleScope{Cluster: &kimchiapi.RoleScopeID{ID: "cluster-1"}})
	group := fakeMemberBinding("group", "user-a", "k-owner")
	group.Definition.Subjects = []kimchiapi.RoleSubject{{Group: &kimchiapi.NamedRoleSubject{ID: "group-1"}}}
	custom := fakeMemberBinding("custom", "user-a", "analyst")
	for _, test := range []struct {
		name     string
		bindings []kimchiapi.RoleBinding
		want     string
	}{
		{name: "none"},
		{name: "viewer", bindings: []kimchiapi.RoleBinding{base}, want: "viewer"},
		{name: "highest wins with either spelling", bindings: []kimchiapi.RoleBinding{base, member, ownerShared}, want: "owner"},
		{name: "mixed scope counts while cluster group and custom are ignored", bindings: []kimchiapi.RoleBinding{base, cluster, mixedScope, group, custom}, want: "owner"},
		{name: "other person ignored", bindings: []kimchiapi.RoleBinding{fakeMemberBinding("other", "user-b", "k-owner"), member}, want: "member"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := effectiveMemberRole(test.bindings, fakeMemberOrgID, "user-a", catalog); got != test.want {
				t.Fatalf("effective role = %q, want %q", got, test.want)
			}
		})
	}
}

func TestParentOrganizationMemberBinding(t *testing.T) {
	catalog := testMemberCatalog(t)
	parent := fakeMemberBinding("a-parent", "user-a", "k-owner")
	parent.Definition.ChildOrganizationID = "child-org"
	if got := effectiveMemberRole([]kimchiapi.RoleBinding{parent}, fakeMemberOrgID, "user-a", catalog); got != memberRoleOwner {
		t.Fatalf("parent-managed effective role = %q, want owner", got)
	}
	const guardMessage = "the higher role comes from the parent organization; Terraform cannot lower it"
	if err := higherGuard([]kimchiapi.RoleBinding{parent}, fakeMemberOrgID, "user-a", memberRoleMember, catalog); err == nil || err.Error() != guardMessage {
		t.Fatalf("parent-managed role guard = %v, want %q", err, guardMessage)
	}
	directory := &kimchiapi.MemberDirectory{
		MeID: "caller", Users: []kimchiapi.MemberUser{{ID: "user-a"}}, Bindings: []kimchiapi.RoleBinding{parent},
	}
	if err := memberRoleGuard(directory, fakeMemberOrgID, "user-a", memberRoleMember, catalog); err == nil || err.Error() != guardMessage {
		t.Fatalf("parent-managed last-owner guard = %v, want %q", err, guardMessage)
	}
	regular := fakeMemberBinding("z-regular", "user-a", "viewer")
	if got := chooseBindingForRole([]kimchiapi.RoleBinding{parent, regular}, fakeMemberOrgID, "user-a", memberRoleMember, catalog); got == nil || got.ID != regular.ID {
		t.Fatalf("selected binding = %#v, want only the regular binding", got)
	}
	lowerParent := fakeMemberBinding("lower-parent", "user-a", "viewer")
	lowerParent.Definition.ChildOrganizationID = "child-org"
	if got := chooseBindingForRole([]kimchiapi.RoleBinding{lowerParent}, fakeMemberOrgID, "user-a", memberRoleMember, catalog); got != nil {
		t.Fatalf("lower parent-managed binding was selected: %#v", got)
	}
	if got := higherRoleBindings([]kimchiapi.RoleBinding{lowerParent}, fakeMemberOrgID, "user-a", memberRoleMember, catalog); len(got) != 0 {
		t.Fatalf("lower parent-managed binding was selected for removal: %#v", got)
	}
}

func TestMemberBindingSelectionAndSubjectRemoval(t *testing.T) {
	catalog := testMemberCatalog(t)
	shared := fakeMemberBinding("shared", "user-a", "viewer")
	other := kimchiapi.RoleSubject{User: &kimchiapi.UserSubject{ID: "user-b", Email: "other@example.com"}}
	group := kimchiapi.RoleSubject{Group: &kimchiapi.NamedRoleSubject{ID: "group-a"}}
	shared.Definition.Subjects = append(shared.Definition.Subjects, other, group)
	if got := chooseBindingForRole([]kimchiapi.RoleBinding{shared}, fakeMemberOrgID, "user-a", "member", catalog); got != nil {
		t.Fatalf("shared binding was selected: %#v", got)
	}
	single := fakeMemberBinding("single", "user-a", "viewer")
	external := fakeMemberBinding("external", "user-a", "viewer")
	external.ManagedBy = "idp-sync"
	if got := chooseBindingForRole([]kimchiapi.RoleBinding{external, single}, fakeMemberOrgID, "user-a", "member", catalog); got == nil || got.ID != "single" {
		t.Fatalf("selected binding = %#v, want single non-SSO binding", got)
	}
	update := removeUserFromBinding(shared, "user-a")
	if len(update.Definition.Subjects) != 2 || update.Definition.Subjects[0].User.ID != "user-b" || update.Definition.Subjects[1].Group.ID != "group-a" {
		t.Fatalf("subjects after removal = %#v", update.Definition.Subjects)
	}
	if update.Name != shared.Name || update.Description != shared.Description || update.Definition.RoleID != shared.Definition.RoleID {
		t.Fatal("removing a subject changed other binding fields")
	}
}

func TestMemberGuards(t *testing.T) {
	catalog := testMemberCatalog(t)
	directory := &kimchiapi.MemberDirectory{
		MeID:     "caller",
		Users:    []kimchiapi.MemberUser{{ID: "caller"}, {ID: "other"}, {ID: "target"}},
		Bindings: []kimchiapi.RoleBinding{fakeMemberBinding("owner", "target", "k-owner")},
	}
	if err := memberRoleGuard(directory, fakeMemberOrgID, "caller", "member", catalog); err == nil || !strings.Contains(err.Error(), "ask another owner") {
		t.Fatalf("self guard = %v", err)
	}
	if err := memberRoleGuard(directory, fakeMemberOrgID, "target", "member", catalog); err == nil || !strings.Contains(err.Error(), "last owner") {
		t.Fatalf("last-owner guard = %v", err)
	}
	directory.Bindings = append(directory.Bindings, fakeMemberBinding("owner-other", "other", "owner"))
	if err := memberRoleGuard(directory, fakeMemberOrgID, "target", "member", catalog); err != nil {
		t.Fatalf("one of two owners was refused: %v", err)
	}
	for _, managed := range []string{"system", "idp-sync", "sso-default"} {
		binding := fakeMemberBinding("managed", "target", "k-owner")
		binding.ManagedBy = managed
		if err := higherGuard([]kimchiapi.RoleBinding{binding}, fakeMemberOrgID, "target", "member", catalog); err == nil || !strings.Contains(err.Error(), "single sign-on or the system") {
			t.Errorf("%s guard = %v", managed, err)
		}
	}
	multi := fakeMemberBinding("multi", "target", "k-owner")
	multi.Definition.Scopes = append(multi.Definition.Scopes, kimchiapi.RoleScope{Cluster: &kimchiapi.RoleScopeID{ID: "cluster"}})
	if err := higherGuard([]kimchiapi.RoleBinding{multi}, fakeMemberOrgID, "target", "member", catalog); err == nil || !strings.Contains(err.Error(), "another scope") {
		t.Errorf("multi-scope guard = %v", err)
	}
}

func TestInspectMemberMatchesUserIDAndInvitations(t *testing.T) {
	catalog := testMemberCatalog(t)
	directory := &kimchiapi.MemberDirectory{
		Users:    []kimchiapi.MemberUser{{ID: "one", Email: "Ana@example.com"}, {ID: "two", Email: "ana@example.com"}},
		Bindings: []kimchiapi.RoleBinding{fakeMemberBinding("member", "one", "k-member")},
	}
	view, err := inspectMember(directory, fakeMemberOrgID, "one", "ana@example.com", catalog)
	if err != nil || view.user.ID != "one" || view.role != "member" {
		t.Fatalf("ID match = %#v, %v", view, err)
	}
	invitations := []kimchiapi.MemberInvitation{
		{ID: "viewer", Email: "ana@example.com", Bindings: []kimchiapi.InvitationRoleBinding{{RoleID: "k-viewer", Scopes: []kimchiapi.InvitationRoleScope{{ID: fakeMemberOrgID, Type: "ORGANIZATION"}}}}},
		{ID: "cluster", Email: "Ana@example.com", Bindings: []kimchiapi.InvitationRoleBinding{{RoleID: "k-owner", Scopes: []kimchiapi.InvitationRoleScope{{ID: "cluster", Type: "CLUSTER"}}}}},
	}
	if got := effectiveInvitationRole(invitations, fakeMemberOrgID, catalog); got != "viewer" {
		t.Fatalf("invitation role = %q, want viewer", got)
	}
}

func TestMemberMixedScopeCountsButCannotBeChanged(t *testing.T) {
	catalog := testMemberCatalog(t)
	binding := fakeMemberBinding("mixed", "target", "k-owner")
	binding.Definition.Scopes = append(binding.Definition.Scopes, kimchiapi.RoleScope{Cluster: &kimchiapi.RoleScopeID{ID: "cluster-a"}})
	directory := &kimchiapi.MemberDirectory{Users: []kimchiapi.MemberUser{{ID: "target"}}, Bindings: []kimchiapi.RoleBinding{binding}}
	if got := effectiveMemberRole(directory.Bindings, fakeMemberOrgID, "target", catalog); got != memberRoleOwner {
		t.Fatalf("effective role = %q, want owner", got)
	}
	if !hasDirectRole(directory.Bindings, fakeMemberOrgID, "target", memberRoleOwner, catalog) {
		t.Fatal("mixed-scope binding was not counted as a direct role")
	}
	if !isLastOwner(directory, fakeMemberOrgID, "target", catalog) {
		t.Fatal("mixed-scope owner was not counted for last-owner protection")
	}
	if err := higherGuard(directory.Bindings, fakeMemberOrgID, "target", memberRoleMember, catalog); err == nil || !strings.Contains(err.Error(), "another scope") {
		t.Fatalf("mixed-scope change guard = %v", err)
	}
}

func TestMemberInspectFallsBackToEmailAndKeepsInvitations(t *testing.T) {
	catalog := testMemberCatalog(t)
	directory := &kimchiapi.MemberDirectory{
		Users:    []kimchiapi.MemberUser{{ID: "new-account", Email: "Ana@example.com"}},
		Bindings: []kimchiapi.RoleBinding{fakeMemberBinding("new-binding", "new-account", "k-member")},
		Invitations: []kimchiapi.MemberInvitation{{ID: "open", Email: "ana@example.com", Bindings: []kimchiapi.InvitationRoleBinding{{
			RoleID: "k-viewer", Scopes: []kimchiapi.InvitationRoleScope{{ID: fakeMemberOrgID, Type: "ORGANIZATION"}},
		}}}},
	}
	view, err := inspectMember(directory, fakeMemberOrgID, "old-account", "ana@example.com", catalog)
	if err != nil {
		t.Fatal(err)
	}
	if view.status != "active" || view.user.ID != "new-account" || view.role != memberRoleMember {
		t.Fatalf("rejoined account view = %#v", view)
	}
	if len(view.invitations) != 1 || view.invitations[0].ID != "open" {
		t.Fatalf("active member invitations = %#v", view.invitations)
	}
}

func TestInvitationProductFilteringFourCombinations(t *testing.T) {
	dualCatalog := testMemberCatalog(t)
	plainCatalog, err := resolveMemberRoles([]kimchiapi.OrganizationRole{
		{ID: "owner", Name: "Owner", Default: true},
		{ID: "member", Name: "Member", Default: true},
		{ID: "viewer", Name: "Viewer", Default: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name    string
		catalog memberRoleCatalog
		product string
		roleID  string
		ignored bool
	}{
		{name: "CASTAI with plain role in dual-labelled organization", catalog: dualCatalog, product: "PRODUCT_TYPE_CASTAI", roleID: "member", ignored: true},
		{name: "CASTAI with Kimchi role in dual-labelled organization", catalog: dualCatalog, product: "PRODUCT_TYPE_CASTAI", roleID: "k-member"},
		{name: "Kimchi with plain role in dual-labelled organization", catalog: dualCatalog, product: "PRODUCT_TYPE_KIMCHI", roleID: "member"},
		{name: "CASTAI with plain role in plain-only organization", catalog: plainCatalog, product: "PRODUCT_TYPE_CASTAI", roleID: "member"},
	} {
		t.Run(test.name, func(t *testing.T) {
			invitation := kimchiapi.MemberInvitation{
				ID: "invitation-1", Email: "ana@example.com", Product: test.product,
				Bindings: []kimchiapi.InvitationRoleBinding{{RoleID: test.roleID, Scopes: []kimchiapi.InvitationRoleScope{{ID: fakeMemberOrgID, Type: "ORGANIZATION"}}}},
			}
			if got := invitationBelongsToAnotherProduct(invitation, test.catalog); got != test.ignored {
				t.Fatalf("foreign invitation = %t, want %t", got, test.ignored)
			}
			directory := &kimchiapi.MemberDirectory{Invitations: []kimchiapi.MemberInvitation{invitation}}
			view, err := inspectMember(directory, fakeMemberOrgID, "", invitation.Email, test.catalog)
			if err != nil {
				t.Fatal(err)
			}
			if got := len(view.invitations) == 0; got != test.ignored {
				t.Fatalf("invitations filtered from view = %t, want %t; view %#v", got, test.ignored, view)
			}
			if !test.ignored && (view.status != "invited" || view.role != memberRoleMember) {
				t.Fatalf("counted invitation view = %#v", view)
			}
		})
	}
}

func TestMemberNewBindingIdentityAndUTF8Name(t *testing.T) {
	user := kimchiapi.MemberUser{ID: "user-ana", Name: "Ana Example", Email: "Ana@example.com"}
	binding := roleBindingForCreate(user, "role-member", fakeMemberOrgID)
	subject := binding.Definition.Subjects[0].User
	if subject.ID != user.ID || subject.Name != user.Name || subject.Email != user.Email {
		t.Fatalf("created subject = %#v, want full person identity", subject)
	}
	longEmail := strings.Repeat("a", 237) + "é" + strings.Repeat("b", 20)
	name := memberRoleBindingName(longEmail)
	if len(name) > 249 || !utf8.ValidString(name) || strings.HasSuffix(name, "é") {
		t.Fatalf("truncated binding name is %d valid bytes: %q", len(name), name)
	}
}

func TestMemberPatchComparisonUsesOnlyIDs(t *testing.T) {
	left := fakeMemberBinding("left", "user-a", "role-member").Definition
	left.Subjects[0].User.Name = "Old name"
	left.Subjects[0].User.Email = "old@example.com"
	right := fakeMemberBinding("right", "user-a", "role-member").Definition
	right.Subjects[0].User.Name = "New name"
	right.Subjects[0].User.Email = "new@example.com"
	if !roleBindingDefinitionIDsEqual(left, right) {
		t.Fatal("names and emails affected the unclear-write comparison")
	}
	right.ChildOrganizationID = "child-org"
	if roleBindingDefinitionIDsEqual(left, right) {
		t.Fatal("different child organization IDs compared equal")
	}
	right.ChildOrganizationID = ""
	right.RoleID = "role-owner"
	if roleBindingDefinitionIDsEqual(left, right) {
		t.Fatal("different role IDs compared equal")
	}
	right.RoleID = left.RoleID
	right.Scopes[0].Organization.ID = "another-org"
	if roleBindingDefinitionIDsEqual(left, right) {
		t.Fatal("different scope IDs compared equal")
	}
	right.Scopes = left.Scopes
	right.Subjects[0].User.ID = "another-user"
	if roleBindingDefinitionIDsEqual(left, right) {
		t.Fatal("different subject IDs compared equal")
	}
}
