package provider

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestAccMemberCLI_RoleChangeBindingTopologies(t *testing.T) {
	t.Parallel()
	t.Run("upgrade single binding keeps every other field", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.addMemberUser("user-ana", "ana@example.com")
		binding := fakeMemberBinding("binding-single", "user-ana", "role-viewer")
		fake.setMemberBindings(binding)
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		cli.mustRun("import", "-no-color", "-input=false", "kimchi_member.test", "ana@example.com")
		fake.clearRecordedRequests()
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		patches := memberRequests(fake.recordedRequests(), http.MethodPatch, "/role-bindings/binding-single")
		if len(patches) != 1 {
			t.Fatalf("PATCH count = %d, want 1", len(patches))
		}
		var update kimchiapi.RoleBindingUpdate
		if err := json.Unmarshal(patches[0].Body, &update); err != nil {
			t.Fatal(err)
		}
		if update.Name != binding.Name || update.Description != binding.Description || update.Definition.RoleID != "role-kimchi-member" || !reflect.DeepEqual(update.Definition.Subjects, binding.Definition.Subjects) || !reflect.DeepEqual(update.Definition.Scopes, binding.Definition.Scopes) {
			t.Fatalf("single-binding update = %#v", update)
		}
	})
	t.Run("upgrade shared binding creates one person binding and leaves shared lower role", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.addMemberUser("user-ana", "ana@example.com")
		fake.addMemberUser("user-bea", "bea@example.com")
		shared := fakeMemberBinding("binding-shared", "user-ana", "role-member")
		shared.Definition.Subjects = append(shared.Definition.Subjects, kimchiapi.RoleSubject{User: &kimchiapi.UserSubject{ID: "user-bea", Email: "bea@example.com"}})
		fake.setMemberBindings(shared)
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "owner"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/role-bindings")); got != 1 {
			t.Fatalf("created bindings = %d, want 1", got)
		}
		current := roleBindingByID(fake.memberOrganization().bindings, "binding-shared")
		if current == nil || len(current.Definition.Subjects) != 2 || current.Definition.RoleID != "role-member" {
			t.Fatalf("shared lower binding was changed: %#v", current)
		}
	})
	t.Run("downgrade shared binding preserves exactly other subjects", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.addMemberUser("user-ana", "ana@example.com")
		fake.addMemberUser("user-bea", "bea@example.com")
		shared := fakeMemberBinding("binding-shared-owner", "user-ana", "role-owner")
		others := []kimchiapi.RoleSubject{{User: &kimchiapi.UserSubject{ID: "user-bea", Name: "Bea", Email: "bea@example.com"}}, {ServiceAccount: &kimchiapi.NamedRoleSubject{ID: "service-a", Name: "Automation"}}, {Group: &kimchiapi.NamedRoleSubject{ID: "group-a", Name: "Engineering"}}}
		shared.Definition.Subjects = append(shared.Definition.Subjects, others...)
		fake.setMemberBindings(shared)
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "viewer"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/role-bindings")); got != 1 {
			t.Fatalf("created viewer bindings = %d", got)
		}
		current := roleBindingByID(fake.memberOrganization().bindings, "binding-shared-owner")
		if current == nil || !reflect.DeepEqual(current.Definition.Subjects, others) {
			t.Fatalf("other subjects did not survive exactly: %#v", current)
		}
		if current.Name != shared.Name || current.Description != shared.Description || current.Definition.RoleID != shared.Definition.RoleID || !reflect.DeepEqual(current.Definition.Scopes, shared.Definition.Scopes) {
			t.Fatalf("shared binding fields changed: %#v", current)
		}
	})
	t.Run("downgrade deletes only-person higher binding after wanted role exists", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.addMemberUser("user-ana", "ana@example.com")
		fake.setMemberBindings(fakeMemberBinding("binding-ana-owner", "user-ana", "role-owner"), fakeMemberBinding("binding-ana-member", "user-ana", "role-member"))
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/role-bindings/binding-ana-owner")); got != 1 {
			t.Fatalf("higher binding DELETE count = %d", got)
		}
		if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/role-bindings/binding-ana-member")); got != 0 {
			t.Fatal("wanted role binding was deleted")
		}
	})
}

func TestAccMemberCLI_RoleChangeRefusals(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		managed string
		multi   bool
		want    string
	}{
		{name: "system", managed: "system", want: "single sign-on or the system"},
		{name: "idp", managed: "idp-sync", want: "single sign-on or the system"},
		{name: "sso", managed: "sso-default", want: "single sign-on or the system"},
		{name: "multiple scopes", multi: true, want: "another scope"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.setMemberIdentity("user-other", false)
			fake.addMemberUser("user-ana", "ana@example.com")
			fake.addMemberUser("user-other", "other@example.com")
			binding := fakeMemberBinding("binding-ana-owner", "user-ana", "role-owner")
			binding.ManagedBy = test.managed
			if test.multi {
				binding.Definition.Scopes = append(binding.Definition.Scopes, kimchiapi.RoleScope{Cluster: &kimchiapi.RoleScopeID{ID: "cluster-a"}})
			}
			fake.setMemberBindings(binding, fakeMemberBinding("binding-other-owner", "user-other", "role-owner"))
			cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
			output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
			if err == nil || !strings.Contains(strings.Join(strings.Fields(output), " "), test.want) {
				t.Fatalf("guard result: %v\n%s", err, output)
			}
			for _, request := range fake.recordedRequests() {
				if request.Method != http.MethodGet {
					t.Fatalf("plan sent write %#v", request)
				}
			}
		})
	}
}

func TestAccMemberCLI_ParentOrganizationRoleBinding(t *testing.T) {
	t.Parallel()
	const guardMessage = "the higher role comes from the parent organization; Terraform cannot lower it"
	prepare := func(t *testing.T) (*fakeAPI, kimchiapi.RoleBinding) {
		t.Helper()
		fake := newFakeAPI(t, emptyOmitted)
		fake.setMemberIdentity("user-other", false)
		fake.addMemberUser("user-ana", "ana@example.com")
		fake.addMemberUser("user-other", "other@example.com")
		parent := fakeMemberBinding("binding-parent", "user-ana", "role-owner")
		parent.Definition.ChildOrganizationID = "child-org"
		return fake, parent
	}
	assertNoWrites := func(t *testing.T, fake *fakeAPI) {
		t.Helper()
		for _, request := range fake.recordedRequests() {
			if request.Method != http.MethodGet {
				t.Fatalf("parent-managed binding caused a write: %#v", request)
			}
		}
	}
	t.Run("plan refuses to lower the role", func(t *testing.T) {
		fake, parent := prepare(t)
		fake.setMemberBindings(parent, fakeMemberBinding("binding-other-owner", "user-other", "role-owner"))
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
		if err == nil || !strings.Contains(output, guardMessage) {
			t.Fatalf("parent-managed plan: %v\n%s", err, output)
		}
		assertNoWrites(t, fake)
	})
	t.Run("apply rechecks before writing", func(t *testing.T) {
		fake, parent := prepare(t)
		fake.setMemberBindings(fakeMemberBinding("binding-ana-viewer", "user-ana", "role-viewer"), fakeMemberBinding("binding-other-owner", "user-other", "role-owner"))
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		cli.mustRun("plan", "-out=member.tfplan", "-no-color", "-input=false")
		fake.addMemberRequestHook("readUsers", func(organization *fakeMemberOrganization) {
			organization.bindings = append(organization.bindings, parent)
		})
		fake.clearRecordedRequests()
		output, err := cli.run(context.Background(), "apply", "-no-color", "-input=false", "member.tfplan")
		if err == nil || !strings.Contains(output, guardMessage) {
			t.Fatalf("parent-managed apply: %v\n%s", err, output)
		}
		assertNoWrites(t, fake)
		current := roleBindingByID(fake.memberOrganization().bindings, parent.ID)
		if current == nil || current.Definition.ChildOrganizationID != "child-org" || current.Definition.RoleID != "role-owner" {
			t.Fatalf("parent-managed binding changed: %#v", current)
		}
	})
}

func TestAccMemberCLI_SelfAndLastOwnerProtections(t *testing.T) {
	t.Parallel()
	t.Run("own role", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newMemberCLI(t, fake, oneMemberConfig("owner@example.com", "member"))
		output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
		if err == nil || !strings.Contains(output, "ask another owner") {
			t.Fatalf("own role plan: %v\n%s", err, output)
		}
	})
	t.Run("last owner role", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.setMemberIdentity("user-other", false)
		fake.addMemberUser("user-other", "other@example.com")
		cli := newMemberCLI(t, fake, oneMemberConfig("owner@example.com", "member"))
		output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
		if err == nil || !strings.Contains(output, "last owner") {
			t.Fatalf("last owner plan: %v\n%s", err, output)
		}
	})
	t.Run("own removal stops managing only", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newMemberCLI(t, fake, oneMemberConfig("owner@example.com", "owner"))
		cli.mustRun("import", "-no-color", "-input=false", "kimchi_member.test", "owner@example.com")
		plan := cli.mustRun("plan", "-destroy", "-no-color", "-input=false")
		if !strings.Contains(strings.Join(strings.Fields(plan), " "), memberProtectedDetail) {
			t.Fatalf("protected removal warning =\n%s", plan)
		}
		cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
		if len(fake.memberOrganization().users) != 1 || len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/users/user-owner")) != 0 {
			t.Fatal("self was removed")
		}
	})
	t.Run("last owner removal stops managing only", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.setMemberIdentity("user-other", false)
		fake.addMemberUser("user-other", "other@example.com")
		cli := newMemberCLI(t, fake, oneMemberConfig("owner@example.com", "owner"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
		if len(fake.memberOrganization().users) != 2 || roleBindingByID(fake.memberOrganization().bindings, "binding-owner") == nil {
			t.Fatal("last owner or binding was removed")
		}
	})
}

func TestAccMemberCLI_TwoOwnersLoweredInOneApply(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setMemberIdentity("caller", false)
	fake.addMemberUser("caller", "caller@example.com")
	fake.addMemberUser("owner-a", "a@example.com")
	fake.addMemberUser("owner-b", "b@example.com")
	fake.mu.Lock()
	fake.members[fakeMemberOrgID].bindings = []kimchiapi.RoleBinding{
		fakeMemberBinding("owner-a-binding", "owner-a", "role-owner"),
		fakeMemberBinding("owner-b-binding", "owner-b", "role-owner"),
		fakeMemberBinding("caller-binding", "caller", "role-viewer"),
	}
	fake.mu.Unlock()
	cli := newMemberCLI(t, fake, `
resource "kimchi_member" "a" {
  email = "a@example.com"
  role  = "member"
}
resource "kimchi_member" "b" {
  email = "b@example.com"
  role  = "member"
}
`)
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil || !strings.Contains(output, "last owner") {
		t.Fatalf("two-owner apply: %v\n%s", err, output)
	}
	catalog, catalogErr := resolveMemberRoles(fake.memberOrganization().roles)
	if catalogErr != nil {
		t.Fatal(catalogErr)
	}
	remainingOwners := 0
	for _, id := range []string{"owner-a", "owner-b"} {
		if hasDirectRole(fake.memberOrganization().bindings, fakeMemberOrgID, id, memberRoleOwner, catalog) {
			remainingOwners++
		}
	}
	if remainingOwners != 1 {
		t.Fatalf("remaining owner subjects = %d, bindings %#v", remainingOwners, fake.memberOrganization().bindings)
	}
}

func TestAccMemberCLI_RoleGrantMustExistBeforeHigherRemoval(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"updateBinding", "createBinding"} {
		t.Run(operation, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.addMemberUser("user-ana", "ana@example.com")
			binding := fakeMemberBinding("binding-ana-owner", "user-ana", "role-owner")
			if operation == "createBinding" {
				binding.Definition.Subjects = append(binding.Definition.Subjects, kimchiapi.RoleSubject{User: &kimchiapi.UserSubject{ID: fakeMemberOwnerID}})
			}
			fake.setMemberBindings(binding)
			fake.memberOptions.ignoreWrites = map[string]bool{operation: true}
			cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
			output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
			if err == nil || !strings.Contains(output, "Member role grant did not take effect") {
				t.Fatalf("unconfirmed role grant: %v\n%s", err, output)
			}
			current := roleBindingByID(fake.memberOrganization().bindings, binding.ID)
			if current == nil || !bindingHasUser(*current, "user-ana") {
				t.Fatalf("higher-role binding was changed after failed grant: %#v", fake.memberOrganization().bindings)
			}
			if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/role-bindings/"+binding.ID)); got != 0 {
				t.Fatalf("higher binding deletes = %d, want 0", got)
			}
		})
	}
}

func TestAccMemberCLI_UnchangedCallerRoleSkipsRoleGuard(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newMemberCLI(t, fake, oneMemberConfig("owner@example.com", "owner"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := len(memberRequests(fake.recordedRequests(), http.MethodPatch, "/role-bindings/binding-owner")); got != 0 {
		t.Fatalf("unchanged caller role PATCH count = %d", got)
	}
}

func TestAccMemberCLI_DestroyActiveCancelsAllInvitationsFirst(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-ana", "ana@example.com")
	fake.setMemberBindings(fakeMemberBinding("binding-ana-member", "user-ana", "role-member"))
	fake.mu.Lock()
	for index, email := range []string{"Ana@example.com", "ANA@example.com"} {
		fake.members[fakeMemberOrgID].invitations = append(fake.members[fakeMemberOrgID].invitations, kimchiapi.MemberInvitation{
			ID: "old-invitation-" + string(rune('a'+index)), Email: email,
			Bindings: []kimchiapi.InvitationRoleBinding{{RoleID: "role-viewer", Scopes: []kimchiapi.InvitationRoleScope{{ID: fakeMemberOrgID, Type: "ORGANIZATION"}}}},
		})
	}
	fake.mu.Unlock()
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.clearRecordedRequests()
	cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
	if len(fake.memberOrganization().invitations) != 0 {
		t.Fatalf("open invitations remain: %#v", fake.memberOrganization().invitations)
	}
	remove := memberRequests(fake.recordedRequests(), http.MethodDelete, "/users/user-ana")
	if len(remove) != 1 || remove[0].Query != "" {
		t.Fatalf("remove user requests = %#v, want one without product", remove)
	}
	requests := fake.recordedRequests()
	removeIndex := -1
	for index, request := range requests {
		if request.Method == http.MethodDelete && strings.HasSuffix(request.Path, "/users/user-ana") {
			removeIndex = index
		}
	}
	for _, id := range []string{"old-invitation-a", "old-invitation-b"} {
		matches := memberRequests(requests, http.MethodDelete, "/v1/invitations/"+id)
		if len(matches) != 1 {
			t.Fatalf("cancellation count for %s = %d", id, len(matches))
		}
		for index, request := range requests {
			if request.Method == http.MethodDelete && strings.HasSuffix(request.Path, "/v1/invitations/"+id) && index > removeIndex {
				t.Fatalf("invitation %s was cancelled after member removal", id)
			}
		}
	}
}

func TestAccMemberCLI_ReplacementPlanWarnsAboutFormerPerson(t *testing.T) {
	t.Parallel()
	t.Run("ordinary member", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.addMemberUser("user-ana", "ana@example.com")
		fake.setMemberBindings(fakeMemberBinding("binding-ana-member", "user-ana", "role-member"))
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		cli.resourceConfig(fake, oneMemberConfig("bea@example.com", "member"))
		plan := strings.Join(strings.Fields(cli.mustRun("plan", "-no-color", "-input=false")), " ")
		if !strings.Contains(plan, memberDestroyWarning) || !strings.Contains(plan, "loses access") || !strings.Contains(plan, "workspaces keep running") {
			t.Fatalf("replacement removal warning missing:\n%s", plan)
		}
	})
	for _, protected := range []string{"caller", "last owner"} {
		t.Run(protected, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			if protected == "last owner" {
				fake.setMemberIdentity("user-other", false)
				fake.addMemberUser("user-other", "other@example.com")
			}
			cli := newMemberCLI(t, fake, oneMemberConfig("owner@example.com", "owner"))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
			cli.resourceConfig(fake, oneMemberConfig("newperson@example.com", "member"))
			plan := strings.Join(strings.Fields(cli.mustRun("plan", "-no-color", "-input=false")), " ")
			if !strings.Contains(plan, "This member is protected from removal") || !strings.Contains(plan, memberProtectedDetail) {
				t.Fatalf("protected replacement warning missing:\n%s", plan)
			}
		})
	}
}

func TestAccMemberCLI_SavedPlanActivePersonLeft(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-ana", "ana@example.com")
	fake.setMemberBindings(fakeMemberBinding("binding-ana-member", "user-ana", "role-member"))
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.resourceConfig(fake, oneMemberConfig("ana@example.com", "viewer"))
	cli.mustRun("plan", "-out=member.tfplan", "-no-color", "-input=false")
	removeMemberForTest(fake, "user-ana")
	fake.clearRecordedRequests()
	output, err := cli.run(context.Background(), "apply", "-no-color", "-input=false", "member.tfplan")
	if err == nil || !strings.Contains(strings.Join(strings.Fields(output), " "), "The person left the organization after the plan was made; run Terraform again.") {
		t.Fatalf("active member disappearance: %v\n%s", err, output)
	}
	if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/v1/invitations")); got != 0 {
		t.Fatalf("departed member was invited %d times", got)
	}
}

func TestAccMemberCLI_FindsRejoinedAccountByEmail(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-old", "ana@example.com")
	fake.setMemberBindings(fakeMemberBinding("binding-old", "user-old", "role-member"))
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	removeMemberForTest(fake, "user-old")
	fake.addMemberUser("user-new", "Ana@example.com")
	fake.mu.Lock()
	fake.members[fakeMemberOrgID].bindings = append(fake.members[fakeMemberOrgID].bindings, fakeMemberBinding("binding-new", "user-new", "role-member"))
	fake.mu.Unlock()
	cli.resourceConfig(fake, oneMemberConfig("ana@example.com", "viewer"))
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(strings.Join(strings.Fields(plan), " "), "Plan: 0 to add, 1 to change, 0 to destroy") {
		t.Fatalf("rejoined account was treated as gone instead of updated:\n%s", plan)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	state := strings.Join(strings.Fields(cli.mustRun("state", "show", "kimchi_member.test")), " ")
	if !strings.Contains(state, `user_id = "user-new"`) {
		t.Fatalf("state did not adopt rejoined account: %s", state)
	}
	if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/v1/invitations")); got != 0 {
		t.Fatalf("rejoined account was invited %d times", got)
	}
}

func TestAccMemberCLI_DestroyProtectionWarnsAtApply(t *testing.T) {
	t.Parallel()
	t.Run("caller", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newMemberCLI(t, fake, oneMemberConfig("owner@example.com", "owner"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		output := strings.Join(strings.Fields(cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")), " ")
		if !strings.Contains(output, memberProtectedDetail) {
			t.Fatalf("caller apply warning missing:\n%s", output)
		}
	})
	t.Run("became last owner after plan", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.setMemberIdentity("user-other", false)
		fake.addMemberUser("user-other", "other@example.com")
		fake.setMemberBindings(fakeMemberBinding("binding-other-owner", "user-other", "role-owner"))
		cli := newMemberCLI(t, fake, oneMemberConfig("owner@example.com", "owner"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		cli.mustRun("plan", "-destroy", "-out=member.tfplan", "-no-color", "-input=false")
		fake.mu.Lock()
		fake.members[fakeMemberOrgID].bindings = []kimchiapi.RoleBinding{fakeMemberBinding("binding-owner", fakeMemberOwnerID, "role-kimchi-owner")}
		fake.mu.Unlock()
		fake.clearRecordedRequests()
		output := strings.Join(strings.Fields(cli.mustRun("apply", "-no-color", "-input=false", "member.tfplan")), " ")
		if !strings.Contains(output, memberProtectedDetail) {
			t.Fatalf("last-owner apply warning missing:\n%s", output)
		}
		if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/users/user-owner")); got != 0 {
			t.Fatal("last owner was removed")
		}
	})
}

func removeMemberForTest(fake *fakeAPI, userID string) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	organization := fake.members[fakeMemberOrgID]
	users := organization.users[:0]
	for _, user := range organization.users {
		if user.ID != userID {
			users = append(users, user)
		}
	}
	organization.users = users
	bindings := organization.bindings[:0]
	for _, binding := range organization.bindings {
		if !bindingHasUser(binding, userID) {
			bindings = append(bindings, binding)
		}
	}
	organization.bindings = bindings
}
