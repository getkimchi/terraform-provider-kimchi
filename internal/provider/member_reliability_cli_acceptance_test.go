package provider

import (
	"net/http"
	"strings"
	"testing"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestAccMemberCLI_AnotherPersonReplacesResource(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-ana", "ana@example.com")
	fake.setMemberBindings(fakeMemberBinding("binding-ana-member", "user-ana", "role-member"))
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.resourceConfig(fake, oneMemberConfig("bea@example.com", "member"))
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, "must be replaced") {
		t.Fatalf("another person did not replace resource:\n%s", plan)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/users/user-ana")); got != 1 {
		t.Fatalf("former person removal count = %d", got)
	}
	if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/v1/invitations")); got != 1 {
		t.Fatalf("new person invitation count = %d", got)
	}
}

func TestAccMemberCLI_TakeoverWarningAndRoleNull(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-ana", "ana@example.com")
	clusterOwner := fakeMemberBinding("binding-cluster-owner", "user-ana", "role-owner")
	clusterOwner.Definition.Scopes = []kimchiapi.RoleScope{{Cluster: &kimchiapi.RoleScopeID{ID: "cluster-a"}}}
	groupOwner := fakeMemberBinding("binding-group-owner", "user-ana", "role-owner")
	groupOwner.Definition.Subjects = []kimchiapi.RoleSubject{{Group: &kimchiapi.NamedRoleSubject{ID: "group-a"}}}
	fake.setMemberBindings(clusterOwner, groupOwner)
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("import", "-no-color", "-input=false", "kimchi_member.test", "ana@example.com")
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	normalized := strings.Join(strings.Fields(plan), " ")
	if !strings.Contains(normalized, `role = (known after apply)`) && !strings.Contains(normalized, `role = "member"`) {
		t.Fatalf("roleless person plan did not offer the configured role:\n%s", plan)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if roleBindingByID(fake.memberOrganization().bindings, "binding-cluster-owner") == nil || roleBindingByID(fake.memberOrganization().bindings, "binding-group-owner") == nil {
		t.Fatal("cluster or group binding was touched")
	}
	state := strings.Join(strings.Fields(cli.mustRun("state", "show", "kimchi_member.test")), " ")
	if !strings.Contains(state, `role = "member"`) {
		t.Fatalf("state did not settle to member: %s", state)
	}
}

func TestAccMemberCLI_ActiveTakeoverWarning(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-ana", "ana@example.com")
	fake.setMemberBindings(fakeMemberBinding("binding-ana-member", "user-ana", "role-member"))
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	normalized := strings.Join(strings.Fields(plan), " ")
	for _, wanted := range []string{"already in the organization", "present role is member", "Removing this block later removes the person"} {
		if !strings.Contains(normalized, wanted) {
			t.Errorf("active takeover warning lacks %q:\n%s", wanted, plan)
		}
	}
}

func TestAccMemberCLI_InvitedRoleChangeUnknownActiveKnown(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.resourceConfig(fake, oneMemberConfig("ana@example.com", "viewer"))
	invitedPlan := cli.mustRun("plan", "-no-color", "-input=false")
	if strings.Count(invitedPlan, "(known after apply)") < 2 || !strings.Contains(invitedPlan, "status") || !strings.Contains(invitedPlan, "user_id = (known after apply)") {
		t.Fatalf("invited status and user ID are not unknown:\n%s", invitedPlan)
	}
	fake.acceptInvitation("ana@example.com")
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.resourceConfig(fake, oneMemberConfig("ana@example.com", "member"))
	activePlan := cli.mustRun("plan", "-no-color", "-input=false")
	if strings.Contains(activePlan, "status = (known after apply)") || strings.Contains(activePlan, "user_id = (known after apply)") {
		t.Fatalf("active computed fields became unknown:\n%s", activePlan)
	}
}

func TestAccMemberCLI_DestroyInvitationAndWarning(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	plan := cli.mustRun("plan", "-destroy", "-no-color", "-input=false")
	if !strings.Contains(plan, memberDestroyWarning) || !strings.Contains(plan, "invitations will be cancelled") {
		t.Fatalf("invitation destroy warning =\n%s", plan)
	}
	fake.clearRecordedRequests()
	cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
	if len(fake.memberOrganization().invitations) != 0 || len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/v1/invitations/invitation-1")) != 1 {
		t.Fatal("open invitation was not cancelled exactly once")
	}
}

func TestAccMemberCLI_ActiveDestroyWarning(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-ana", "ana@example.com")
	fake.setMemberBindings(fakeMemberBinding("binding-ana-member", "user-ana", "role-member"))
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	plan := cli.mustRun("plan", "-destroy", "-no-color", "-input=false")
	normalized := strings.Join(strings.Fields(plan), " ")
	for _, wanted := range []string{"loses access", "API keys stop working", "workspaces keep running and cost money until an owner deletes them"} {
		if !strings.Contains(normalized, wanted) {
			t.Errorf("destroy warning lacks %q:\n%s", wanted, plan)
		}
	}
}

func TestAccMemberCLI_GetFailuresUseExistingRetry(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.memberOptions.readErrors = map[string][]int{"/v1/organizations/org1/users": {http.StatusTooManyRequests, http.StatusServiceUnavailable}}
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	fake.clearRecordedRequests()
	cli.mustRun("plan", "-no-color", "-input=false")
	if got := len(memberRequests(fake.recordedRequests(), http.MethodGet, "/users")); got != 3 {
		t.Fatalf("users GET attempts = %d, want 3", got)
	}
	for _, request := range fake.recordedRequests() {
		if request.Method != http.MethodGet {
			t.Fatalf("plan sent a write: %#v", request)
		}
	}
}
