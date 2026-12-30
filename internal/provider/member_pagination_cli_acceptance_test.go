package provider

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestAccMemberCLI_PaginatedInvitationsAndBindings(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.mu.Lock()
	organization := fake.members[fakeMemberOrgID]
	for index := 0; index < 102; index++ {
		email := fmt.Sprintf("person%03d@example.com", index)
		organization.invitations = append(organization.invitations, kimchiapi.MemberInvitation{
			ID:    fmt.Sprintf("invitation-paged-%03d", index),
			Email: email,
			Bindings: []kimchiapi.InvitationRoleBinding{{
				RoleID: "role-member",
				Scopes: []kimchiapi.InvitationRoleScope{{ID: fakeMemberOrgID, Type: "ORGANIZATION"}},
			}},
		})
		organization.bindings = append(organization.bindings, fakeMemberBinding(fmt.Sprintf("binding-paged-%03d", index), fmt.Sprintf("user-paged-%03d", index), "role-viewer"))
	}
	fake.mu.Unlock()
	cli := newMemberCLI(t, fake, oneMemberConfig("person101@example.com", "member"))
	fake.clearRecordedRequests()
	cli.mustRun("plan", "-no-color", "-input=false")
	if got := len(memberRequests(fake.recordedRequests(), http.MethodGet, "/v1/invitations")); got != 2 {
		t.Fatalf("invitation pages read = %d, want 2", got)
	}
	if got := len(memberRequests(fake.recordedRequests(), http.MethodGet, "/role-bindings")); got != 2 {
		t.Fatalf("role-binding pages read = %d, want 2", got)
	}
	for _, request := range fake.recordedRequests() {
		if request.Method == http.MethodGet && request.Path == "/v1/invitations" && request.Query == "" && request.Header.Get("X-CastAi-Organization-Id") != "org1" {
			t.Fatal("first invitation page has no organization header")
		}
	}
}
