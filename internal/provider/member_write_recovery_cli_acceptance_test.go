package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestAccMemberCLI_UnclearWriteAndFailedReadback(t *testing.T) {
	t.Parallel()
	for _, test := range memberFaultCases() {
		t.Run(test.operation, func(t *testing.T) {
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
			fake.setMemberWriteError(test.operation, http.StatusServiceUnavailable, false, false)
			fake.memberOptions.readErrors = map[string][]int{}
			fake.memberOptions.readErrorsAfterWrite = map[string][]int{"/v1/organizations/org1/users": {http.StatusInternalServerError}}
			fake.clearRecordedRequests()
			output, err := cli.run(context.Background(), command, "-auto-approve", "-no-color", "-input=false")
			if err == nil || !strings.Contains(output, "Member change may have been applied") {
				t.Fatalf("unclear write with failed readback: %v\n%s", err, output)
			}
			if got := len(memberRequests(fake.recordedRequests(), test.method, test.path)); got != 1 {
				t.Fatalf("write attempts = %d, want 1", got)
			}
			if got := len(memberRequests(fake.recordedRequests(), http.MethodGet, "/users")); got == 0 {
				t.Fatal("readback was not attempted")
			}
		})
	}
}

func TestAccMemberCLI_UnclearInvitationSuccessIsReadBack(t *testing.T) {
	t.Parallel()
	for _, response := range []string{"missing-id", "malformed"} {
		t.Run(response, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.memberOptions.invitationResponse = response
			cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
			output := cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
			if !strings.Contains(output, "email may not have been sent") {
				t.Fatalf("unclear invitation warning missing:\n%s", output)
			}
			if len(fake.memberOrganization().invitations) != 1 {
				t.Fatalf("readback did not settle invitation: %#v", fake.memberOrganization().invitations)
			}
			if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/v1/invitations")); got != 1 {
				t.Fatalf("invitation POST attempts = %d, want 1", got)
			}
		})
	}
}

func TestAccMemberCLI_UnclearPatchIgnoresSubjectMetadata(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-ana", "ana@example.com")
	fake.mu.Lock()
	fake.members[fakeMemberOrgID].users[len(fake.members[fakeMemberOrgID].users)-1].Name = "Ana Example"
	fake.mu.Unlock()
	fake.setMemberBindings(fakeMemberBinding("binding-ana-viewer", "user-ana", "role-viewer"))
	fake.memberOptions.enrichBindingSubjects = true
	fake.setMemberWriteError("updateBinding", http.StatusServiceUnavailable, false, true)
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := len(memberRequests(fake.recordedRequests(), http.MethodPatch, "/role-bindings/binding-ana-viewer")); got != 1 {
		t.Fatalf("binding PATCH attempts = %d, want 1", got)
	}
}

func TestAccMemberCLI_CreatedBindingContainsPersonIdentity(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-ana", "ana@example.com")
	fake.mu.Lock()
	fake.members[fakeMemberOrgID].users[len(fake.members[fakeMemberOrgID].users)-1].Name = "Ana Example"
	fake.mu.Unlock()
	shared := fakeMemberBinding("binding-shared-viewer", "user-ana", "role-viewer")
	shared.Definition.Subjects = append(shared.Definition.Subjects, kimchiapi.RoleSubject{User: &kimchiapi.UserSubject{ID: fakeMemberOwnerID}})
	fake.setMemberBindings(shared)
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	posts := memberRequests(fake.recordedRequests(), http.MethodPost, "/role-bindings")
	if len(posts) != 1 {
		t.Fatalf("binding POST count = %d", len(posts))
	}
	var body []kimchiapi.NewRoleBinding
	if err := json.Unmarshal(posts[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 1 || len(body[0].Definition.Subjects) != 1 {
		t.Fatalf("created binding body = %#v", body)
	}
	subject := body[0].Definition.Subjects[0].User
	if subject == nil || subject.ID != "user-ana" || subject.Name != "Ana Example" || subject.Email != "ana@example.com" {
		t.Fatalf("created subject = %#v", subject)
	}
}

func TestMemberFiftyCreatesUseFewerRequests(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	client, err := kimchiapi.New(fake.server.URL, "test-key", "test")
	if err != nil {
		t.Fatal(err)
	}
	resource := &memberResource{organizationID: fakeMemberOrgID, directory: newMemberDirectoryStore(client, fakeMemberOrgID)}
	for index := 0; index < 50; index++ {
		var diagnostics diag.Diagnostics
		email := "person" + fmt.Sprintf("%02d", index) + "@example.com"
		_, _, ok := resource.applyMember(context.Background(), &diagnostics, email, "member", "", false, false)
		if !ok || diagnostics.HasError() {
			t.Fatalf("create %d failed: %v", index, diagnostics)
		}
	}
	requests := fake.recordedRequests()
	counts := map[string]int{}
	for _, path := range []string{"/v1/me", "/users", "/roles", "/role-bindings", "/v1/invitations"} {
		counts[path] = len(memberRequests(requests, http.MethodGet, path))
	}
	if counts["/v1/me"] != 1 || counts["/roles"] != 1 {
		t.Fatalf("static reads were not cached: %v", counts)
	}
	for _, path := range []string{"/users", "/role-bindings", "/v1/invitations"} {
		if counts[path] != 100 {
			t.Errorf("GET %s = %d, want 100; all counts %v", path, counts[path], counts)
		}
	}
	posts := len(memberRequests(requests, http.MethodPost, "/v1/invitations"))
	total := posts + counts["/v1/me"] + counts["/roles"] + counts["/users"] + counts["/role-bindings"] + counts["/v1/invitations"]
	if posts != 50 || total != 352 {
		t.Fatalf("50 creates used %d member requests (%d writes), want 352 total; reads %v", total, posts, counts)
	}
}

func TestAccMemberCLI_PlanReadFailureText(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.memberOptions.readErrors = map[string][]int{"/v1/organizations/org1/users": {http.StatusInternalServerError}}
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
	if err == nil || !strings.Contains(output, "Unable to read members") || strings.Contains(output, "Unable to plan member") {
		t.Fatalf("plan read error: %v\n%s", err, output)
	}
}
