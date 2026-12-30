package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

type memberFaultCase struct {
	name      string
	operation string
	method    string
	path      string
	prepare   func(*fakeAPI)
	command   string
}

func memberFaultCases() []memberFaultCase {
	return []memberFaultCase{
		{name: "create invitation", operation: "createInvitation", method: http.MethodPost, path: "/v1/invitations"},
		{name: "cancel invitation", operation: "cancelInvitation", method: http.MethodDelete, path: "/v1/invitations/invitation-other", prepare: func(fake *fakeAPI) {
			fake.mu.Lock()
			fake.members[fakeMemberOrgID].invitations = []kimchiapi.MemberInvitation{
				{ID: "invitation-keep", Email: "ana@example.com", Bindings: []kimchiapi.InvitationRoleBinding{{RoleID: "role-member", Scopes: []kimchiapi.InvitationRoleScope{{ID: fakeMemberOrgID, Type: "ORGANIZATION"}}}}},
				{ID: "invitation-other", Email: "Ana@example.com", Bindings: []kimchiapi.InvitationRoleBinding{{RoleID: "role-member", Scopes: []kimchiapi.InvitationRoleScope{{ID: fakeMemberOrgID, Type: "ORGANIZATION"}}}}},
			}
			fake.mu.Unlock()
		}},
		{name: "create binding", operation: "createBinding", method: http.MethodPost, path: "/role-bindings", prepare: func(fake *fakeAPI) {
			fake.addMemberUser("user-ana", "ana@example.com")
			shared := fakeMemberBinding("binding-shared-viewer", "user-ana", "role-viewer")
			shared.Definition.Subjects = append(shared.Definition.Subjects, kimchiapi.RoleSubject{User: &kimchiapi.UserSubject{ID: "user-other"}})
			fake.setMemberBindings(shared, fakeMemberBinding("binding-other", "user-other", "role-viewer"))
		}},
		{name: "update binding", operation: "updateBinding", method: http.MethodPatch, path: "/role-bindings/binding-ana-viewer", prepare: func(fake *fakeAPI) {
			fake.addMemberUser("user-ana", "ana@example.com")
			fake.setMemberBindings(fakeMemberBinding("binding-ana-viewer", "user-ana", "role-viewer"))
		}},
		{name: "delete binding", operation: "deleteBinding", method: http.MethodDelete, path: "/role-bindings/binding-ana-owner", prepare: func(fake *fakeAPI) {
			fake.addMemberUser("user-ana", "ana@example.com")
			fake.setMemberBindings(fakeMemberBinding("binding-ana-owner", "user-ana", "role-owner"), fakeMemberBinding("binding-ana-member", "user-ana", "role-member"))
		}},
		{name: "remove user", operation: "removeUser", method: http.MethodDelete, path: "/users/user-ana", command: "destroy", prepare: func(fake *fakeAPI) {
			fake.addMemberUser("user-ana", "ana@example.com")
			fake.setMemberBindings(fakeMemberBinding("binding-ana-member", "user-ana", "role-member"))
		}},
	}
}

func TestAccMemberCLI_UnclearAnswersForEveryWrite(t *testing.T) {
	t.Parallel()
	for _, test := range memberFaultCases() {
		for _, after := range []bool{false, true} {
			name := test.name + "/before change"
			if after {
				name = test.name + "/after change"
			}
			t.Run(name, func(t *testing.T) {
				fake := newFakeAPI(t, emptyOmitted)
				if test.prepare != nil {
					test.prepare(fake)
				}
				cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
				command := test.command
				if command == "" {
					command = "apply"
				}
				if command == "destroy" {
					cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
				}
				fake.setMemberWriteError(test.operation, http.StatusServiceUnavailable, false, after)
				fake.clearRecordedRequests()
				output, err := cli.run(context.Background(), command, "-auto-approve", "-no-color", "-input=false")
				if after && err != nil {
					t.Fatalf("confirmed write failed: %v\n%s", err, output)
				}
				if !after && (err == nil || !strings.Contains(output, "Member change may have been applied") || !strings.Contains(output, "did not repeat the write")) {
					t.Fatalf("unconfirmed write: %v\n%s", err, output)
				}
				if after && test.operation == "createInvitation" && !strings.Contains(output, "email may not have been sent") {
					t.Fatalf("unclear invitation warning missing:\n%s", output)
				}
				if got := len(memberRequests(fake.recordedRequests(), test.method, test.path)); got != 1 {
					t.Fatalf("%s request count = %d, want exactly 1; requests %#v", test.operation, got, fake.recordedRequests())
				}
			})
		}
	}
}

func TestAccMemberCLI_DroppedConnectionsBeforeAndAfterChange(t *testing.T) {
	t.Parallel()
	for _, after := range []bool{false, true} {
		t.Run(fmt.Sprintf("after=%t", after), func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
			fake.setMemberWriteError("createInvitation", 0, true, after)
			fake.clearRecordedRequests()
			output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
			if after && err != nil {
				t.Fatalf("confirmed dropped response: %v\n%s", err, output)
			}
			if !after && err == nil {
				t.Fatalf("dropped request before change succeeded:\n%s", output)
			}
			if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/v1/invitations")); got != 1 {
				t.Fatalf("POST retries = %d, want 1", got)
			}
		})
	}
}

func TestAccMemberCLI_WriteErrorTexts(t *testing.T) {
	t.Parallel()
	t.Run("forbidden HTML never exposed", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.memberOptions.forbidWrites = true
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
		normalized := strings.Join(strings.Fields(output), " ")
		if err == nil || !strings.Contains(normalized, memberForbiddenDetail) || strings.Contains(output, "<html>") || strings.Contains(output, "test-key") {
			t.Fatalf("forbidden result: %v\n%s", err, output)
		}
	})
	t.Run("service account invitation", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.setMemberIdentity("service-owner", true)
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
		normalized := strings.Join(strings.Fields(output), " ")
		if err == nil || !strings.Contains(normalized, "The API key does not belong to a person in this organization. A service account cannot invite people. Use the API key of a person who is an organization owner.") {
			t.Fatalf("service account result: %v\n%s", err, output)
		}
	})
}

func TestAccMemberCLI_FiftyMembersShareOneDirectoryRead(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	entries := make([]string, 0, 50)
	for index := 0; index < 50; index++ {
		entries = append(entries, fmt.Sprintf(`    "person%02d@example.com" = "member"`, index))
	}
	config := fmt.Sprintf(`
locals {
  people = {
%s
  }
}
resource "kimchi_member" "people" {
  for_each = local.people
  email    = each.key
  role     = each.value
}
`, strings.Join(entries, "\n"))
	cli := newMemberCLI(t, fake, config)
	fake.clearRecordedRequests()
	output := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(output, "Plan: 50 to add") {
		t.Fatalf("50-member plan:\n%s", output)
	}
	for _, path := range []string{"/v1/me", "/users", "/roles", "/role-bindings", "/v1/invitations"} {
		if got := len(memberRequests(fake.recordedRequests(), http.MethodGet, path)); got != 1 {
			t.Errorf("GET %s count = %d, want one shared read", path, got)
		}
	}
	for _, request := range fake.recordedRequests() {
		if request.Method != http.MethodGet {
			t.Fatalf("plan sent a write: %#v", request)
		}
		if strings.HasPrefix(request.Path, "/v1/") && request.Path != "/v1/organizations" && request.Header.Get("X-CastAi-Organization-Id") != "org1" {
			t.Errorf("member request lacks organization header: %#v", request)
		}
	}
}

func TestAccMemberCLI_ActiveRemovalOutsideInvitesAgain(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-ana", "ana@example.com")
	fake.setMemberBindings(fakeMemberBinding("binding-ana-member", "user-ana", "role-member"))
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.mu.Lock()
	fake.members[fakeMemberOrgID].users = fake.members[fakeMemberOrgID].users[:1]
	fake.members[fakeMemberOrgID].bindings = fake.members[fakeMemberOrgID].bindings[:1]
	fake.mu.Unlock()
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	normalizedPlan := strings.ToLower(strings.Join(strings.Fields(plan), " "))
	if !strings.Contains(normalizedPlan, "member is no longer in the organization") || !strings.Contains(normalizedPlan, "applying invites them again") {
		t.Fatalf("outside removal plan:\n%s", plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if len(fake.memberOrganization().invitations) != 1 {
		t.Fatalf("person was not invited again: %#v", fake.memberOrganization().invitations)
	}
}
