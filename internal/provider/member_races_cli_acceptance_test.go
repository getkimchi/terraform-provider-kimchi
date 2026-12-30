package provider

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func seedMemberRaceInvitation(fake *fakeAPI, id, email, roleID string) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.members[fakeMemberOrgID].invitations = append(fake.members[fakeMemberOrgID].invitations, kimchiapi.MemberInvitation{
		ID: id, Email: email,
		Bindings: []kimchiapi.InvitationRoleBinding{{RoleID: roleID, Scopes: []kimchiapi.InvitationRoleScope{{ID: fakeMemberOrgID, Type: "ORGANIZATION"}}}},
	})
}

func acceptMemberOnRequest(email string) func(*fakeMemberOrganization) {
	return func(organization *fakeMemberOrganization) {
		acceptFakeMemberInvitation(organization, email)
	}
}

func assertOnlyMemberOwnerUser(t *testing.T, fake *fakeAPI) {
	t.Helper()
	organization := fake.memberOrganization()
	if len(organization.users) != 1 || organization.users[0].ID != fakeMemberOwnerID {
		t.Fatalf("users after removal = %#v, want only the initial owner", organization.users)
	}
	if len(organization.invitations) != 0 {
		t.Fatalf("open invitations after removal = %#v", organization.invitations)
	}
}

func TestAccMemberCLI_DestroyAcceptanceRaces(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name             string
		secondInvitation bool
		unclearCancel    bool
	}{
		{name: "accepted just before cancel returns 404"},
		{name: "accepted during cancel without a clear answer", unclearCancel: true},
		{name: "accepted between two cancels", secondInvitation: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
			if test.secondInvitation {
				seedMemberRaceInvitation(fake, "invitation-extra", "Ana@example.com", "role-member")
				fake.addMemberRequestHook("cancelInvitation", func(*fakeMemberOrganization) {})
			}
			fake.addMemberRequestHook("cancelInvitation", acceptMemberOnRequest("ana@example.com"))
			if test.unclearCancel {
				fake.setMemberWriteError("cancelInvitation", http.StatusServiceUnavailable, false, true)
			}
			fake.clearRecordedRequests()
			cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
			assertOnlyMemberOwnerUser(t, fake)
			for _, id := range []string{"invitation-1", "invitation-extra"} {
				want := 0
				if id == "invitation-1" || test.secondInvitation {
					want = 1
				}
				if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/v1/invitations/"+id)); got != want {
					t.Errorf("DELETE %s count = %d, want %d", id, got, want)
				}
			}
			if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/users/user-joined-2")); got != 1 {
				t.Fatalf("active-person DELETE count = %d, want 1; requests %#v", got, fake.recordedRequests())
			}
		})
	}
}

func prepareInvitationRoleRace(t *testing.T, lifecycle string) (*fakeAPI, *memberCLI) {
	t.Helper()
	fake := newFakeAPI(t, emptyOmitted)
	if lifecycle == "update" {
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		seedMemberRaceInvitation(fake, "invitation-other-spelling", "Ana@example.com", "role-member")
		cli.resourceConfig(fake, oneMemberConfig("ana@example.com", "viewer"))
		return fake, cli
	}
	seedMemberRaceInvitation(fake, "invitation-existing", "Ana@example.com", "role-member")
	return fake, newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "viewer"))
}

func assertJoinedMemberSettled(t *testing.T, fake *fakeAPI, cli *memberCLI) {
	t.Helper()
	organization := fake.memberOrganization()
	if len(organization.invitations) != 0 {
		t.Fatalf("open invitations after role change = %#v; users %#v; state %s; requests %#v", organization.invitations, organization.users, cli.mustRun("state", "show", "kimchi_member.test"), fake.recordedRequests())
	}
	var joined *kimchiapi.MemberUser
	for index := range organization.users {
		if strings.EqualFold(organization.users[index].Email, "ana@example.com") {
			joined = &organization.users[index]
		}
	}
	if joined == nil {
		t.Fatalf("joined person is absent from users: %#v", organization.users)
	}
	catalog, err := resolveMemberRoles(organization.roles)
	if err != nil {
		t.Fatal(err)
	}
	if got := effectiveMemberRole(organization.bindings, fakeMemberOrgID, joined.ID, catalog); got != memberRoleViewer {
		t.Fatalf("joined person's effective role = %q, want viewer; bindings %#v", got, organization.bindings)
	}
	state := strings.Join(strings.Fields(cli.mustRun("state", "show", "kimchi_member.test")), " ")
	for _, wanted := range []string{`role = "viewer"`, `status = "active"`, `user_id = "` + joined.ID + `"`} {
		if !strings.Contains(state, wanted) {
			t.Errorf("settled state lacks %q: %s", wanted, state)
		}
	}
}

func TestAccMemberCLI_InvitationJoinRacesCreateAndUpdate(t *testing.T) {
	t.Parallel()
	for _, lifecycle := range []string{"create", "update"} {
		for _, race := range []string{"active 400", "joins through other invitation"} {
			t.Run(lifecycle+"/"+race, func(t *testing.T) {
				fake, cli := prepareInvitationRoleRace(t, lifecycle)
				if race == "active 400" {
					fake.addMemberRequestHook("createInvitation", acceptMemberOnRequest("ana@example.com"))
				} else {
					fake.addMemberRequestHook("cancelInvitation", acceptMemberOnRequest("ana@example.com"))
				}
				fake.clearRecordedRequests()
				cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
				assertJoinedMemberSettled(t, fake, cli)
			})
		}
	}
}

func TestAccMemberCLI_OtherInvitationBadRequestsStillFail(t *testing.T) {
	t.Parallel()
	for _, lifecycle := range []string{"create", "update"} {
		t.Run(lifecycle, func(t *testing.T) {
			fake, cli := prepareInvitationRoleRace(t, lifecycle)
			fake.addMemberRequestHook("createInvitation", func(*fakeMemberOrganization) {
				fake.memberOptions.forceInvitationBadRequest = true
			})
			fake.clearRecordedRequests()
			output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
			if err == nil || !strings.Contains(output, "invalid email") {
				t.Fatalf("unrelated invitation 400: %v\n%s", err, output)
			}
			organization := fake.memberOrganization()
			for _, user := range organization.users {
				if strings.EqualFold(user.Email, "ana@example.com") {
					t.Fatalf("unrelated 400 unexpectedly joined person: %#v", organization.users)
				}
			}
			if got := len(memberRequests(fake.recordedRequests(), http.MethodPatch, "/role-bindings/")) + len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/role-bindings/")); got != 0 {
				t.Fatalf("unrelated 400 changed bindings %d times", got)
			}
		})
	}
}

func removeOtherOwnerForRace(organization *fakeMemberOrganization) {
	users := organization.users[:0]
	for _, user := range organization.users {
		if user.ID != "user-other" && user.ID != "user-shared" {
			users = append(users, user)
		}
	}
	organization.users = users
	bindings := organization.bindings[:0]
	for _, binding := range organization.bindings {
		if binding.ID != "binding-other-owner" {
			bindings = append(bindings, binding)
		}
	}
	organization.bindings = bindings
}

func TestAccMemberCLI_LastOwnerRecheckedBeforeOwnerRemovingWrites(t *testing.T) {
	t.Parallel()
	for _, writeShape := range []string{"own binding PATCH", "shared binding PATCH", "binding DELETE"} {
		t.Run(writeShape, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.setMemberIdentity("user-caller", false)
			fake.addMemberUser("user-caller", "caller@example.com")
			fake.addMemberUser("user-other", "other@example.com")
			role := "member"
			var bindings []kimchiapi.RoleBinding
			switch writeShape {
			case "own binding PATCH":
				bindings = []kimchiapi.RoleBinding{
					fakeMemberBinding("binding-owner", fakeMemberOwnerID, "role-owner"),
					fakeMemberBinding("binding-other-owner", "user-other", "role-owner"),
				}
			case "shared binding PATCH":
				fake.addMemberUser("user-shared", "shared@example.com")
				shared := fakeMemberBinding("binding-shared-owner", fakeMemberOwnerID, "role-owner")
				shared.Definition.Subjects = append(shared.Definition.Subjects, kimchiapi.RoleSubject{User: &kimchiapi.UserSubject{ID: "user-shared", Email: "shared@example.com"}})
				bindings = []kimchiapi.RoleBinding{shared, fakeMemberBinding("binding-other-owner", "user-other", "role-owner")}
			case "binding DELETE":
				role = "viewer"
				bindings = []kimchiapi.RoleBinding{
					fakeMemberBinding("binding-a-member", fakeMemberOwnerID, "role-member"),
					fakeMemberBinding("binding-target-viewer", fakeMemberOwnerID, "role-viewer"),
					fakeMemberBinding("binding-z-owner", fakeMemberOwnerID, "role-owner"),
					fakeMemberBinding("binding-other-owner", "user-other", "role-owner"),
				}
			}
			fake.mu.Lock()
			fake.members[fakeMemberOrgID].bindings = bindings
			fake.mu.Unlock()
			cli := newMemberCLI(t, fake, oneMemberConfig("owner@example.com", role))
			cli.mustRun("plan", "-out=member.tfplan", "-no-color", "-input=false")
			switch writeShape {
			case "own binding PATCH":
				fake.addMemberRequestHook("readUsers", removeOtherOwnerForRace)
			case "shared binding PATCH":
				fake.addMemberRequestHook("createBinding", removeOtherOwnerForRace)
			case "binding DELETE":
				fake.addMemberRequestHook("deleteBinding", removeOtherOwnerForRace)
			}
			fake.clearRecordedRequests()
			output, err := cli.run(context.Background(), "apply", "-no-color", "-input=false", "member.tfplan")
			if err == nil || !strings.Contains(output, "last owner") {
				t.Fatalf("fresh last-owner check: %v\n%s\norganization %#v\nrequests %#v", err, output, fake.members[fakeMemberOrgID], fake.recordedRequests())
			}
			organization := fake.memberOrganization()
			catalog, catalogErr := resolveMemberRoles(organization.roles)
			if catalogErr != nil {
				t.Fatal(catalogErr)
			}
			if !hasDirectRole(organization.bindings, fakeMemberOrgID, fakeMemberOwnerID, memberRoleOwner, catalog) {
				t.Fatalf("person lost owner role: %#v", organization.bindings)
			}
			switch writeShape {
			case "own binding PATCH":
				if got := len(memberRequests(fake.recordedRequests(), http.MethodPatch, "/role-bindings/binding-owner")); got != 0 {
					t.Fatalf("own binding PATCH count = %d, want 0", got)
				}
			case "shared binding PATCH":
				if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/role-bindings")); got != 1 {
					t.Fatalf("lower-role grant count = %d, want 1", got)
				}
				if got := len(memberRequests(fake.recordedRequests(), http.MethodPatch, "/role-bindings/binding-shared-owner")); got != 0 {
					t.Fatalf("shared binding PATCH count = %d, want 0", got)
				}
			case "binding DELETE":
				if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/role-bindings/binding-a-member")); got != 1 {
					t.Fatalf("first higher binding DELETE count = %d, want 1", got)
				}
				if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/role-bindings/binding-z-owner")); got != 0 {
					t.Fatalf("last-owner binding DELETE count = %d, want 0", got)
				}
			}
		})
	}
}

func TestAccMemberCLI_ActivePersonInvitationsUseOrganizationEmail(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-ana", "ana@example.com")
	fake.setMemberBindings(fakeMemberBinding("binding-ana-member", "user-ana", "role-member"))
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.mu.Lock()
	for index := range fake.members[fakeMemberOrgID].users {
		if fake.members[fakeMemberOrgID].users[index].ID == "user-ana" {
			fake.members[fakeMemberOrgID].users[index].Email = "directory@example.com"
		}
	}
	fake.mu.Unlock()
	seedMemberRaceInvitation(fake, "invitation-directory", "Directory@example.com", "role-viewer")
	seedMemberRaceInvitation(fake, "invitation-other-address", "ana@example.com", "role-viewer")
	fake.clearRecordedRequests()
	cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
	organization := fake.memberOrganization()
	if len(organization.invitations) != 1 || organization.invitations[0].ID != "invitation-other-address" {
		t.Fatalf("invitations after active-person destroy = %#v, want only the other address", organization.invitations)
	}
	if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/v1/invitations/invitation-directory")); got != 1 {
		t.Fatalf("organization-email invitation cancellation count = %d, want 1", got)
	}
	if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/v1/invitations/invitation-other-address")); got != 0 {
		t.Fatalf("other-address invitation cancellation count = %d, want 0", got)
	}
	if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/users/user-ana")); got != 1 {
		t.Fatalf("active-person removal count = %d, want 1", got)
	}
}

func twoBlocksForAna() string {
	return `
resource "kimchi_member" "first" {
  email = "ana@example.com"
  role  = "member"
}
resource "kimchi_member" "second" {
  email = "Ana@example.com"
  role  = "member"
}
`
}

func TestAccMemberCLI_RemovingOneOfTwoBlocksFailsWithoutWrites(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newMemberCLI(t, fake, twoBlocksForAna())
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.resourceConfig(fake, oneMemberConfig("ana@example.com", "member"))
	fake.clearRecordedRequests()
	output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
	normalized := strings.Join(strings.Fields(output), " ")
	if err == nil || !strings.Contains(normalized, memberMoveSummary) || !strings.Contains(normalized, "terraform state rm ADDRESS") {
		t.Fatalf("duplicate-block removal plan: %v\n%s", err, output)
	}
	for _, request := range fake.recordedRequests() {
		if request.Method != http.MethodGet {
			t.Fatalf("duplicate-block removal plan wrote: %#v", request)
		}
	}
}

func TestAccMemberCLI_DuplicateBlocksAndChangedRoleCanDestroy(t *testing.T) {
	t.Parallel()
	t.Run("both duplicate blocks", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newMemberCLI(t, fake, twoBlocksForAna())
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		output := cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
		if strings.Contains(output, memberMoveSummary) {
			t.Fatalf("duplicate-block destroy was refused:\n%s", output)
		}
		if len(fake.memberOrganization().invitations) != 0 {
			t.Fatalf("invitations remain after duplicate-block destroy: %#v", fake.memberOrganization().invitations)
		}
	})
	t.Run("after role changes in configuration", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		cli.resourceConfig(fake, oneMemberConfig("ana@example.com", "viewer"))
		output := cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
		if strings.Contains(output, memberMoveSummary) {
			t.Fatalf("destroy after role edit was refused:\n%s", output)
		}
		if len(fake.memberOrganization().invitations) != 0 {
			t.Fatalf("invitations remain after destroy: %#v", fake.memberOrganization().invitations)
		}
	})
}
