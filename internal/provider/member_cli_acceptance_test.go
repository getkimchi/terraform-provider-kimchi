package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

type memberCLI struct {
	*testTerraformCLI
}

func newMemberCLI(t *testing.T, fake *fakeAPI, config string) *memberCLI {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test disabled")
	}
	directory := t.TempDir()
	cli := &memberCLI{testTerraformCLI: newTestTerraformCLI(t, directory)}
	cli.write(memberConfig(fake, config))
	return cli
}

func (c *memberCLI) write(config string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, "main.tf"), []byte(config), 0o600); err != nil {
		c.t.Fatal(err)
	}
}

func (c *memberCLI) resourceConfig(fake *fakeAPI, config string) {
	c.write(memberConfig(fake, config))
}

func memberConfig(fake *fakeAPI, config string) string {
	return testAccProviderConfig(fake.server.URL) + config
}

func oneMemberConfig(email, role string) string {
	return fmt.Sprintf(`
resource "kimchi_member" "test" {
  email = %q
  role  = %q
}
`, email, role)
}

func memberRequests(requests []fakeRecordedRequest, method, suffix string) []fakeRecordedRequest {
	var result []fakeRecordedRequest
	for _, request := range requests {
		if request.Method == method && strings.HasSuffix(request.Path, suffix) {
			result = append(result, request)
		}
	}
	return result
}

func TestAccMemberCLI_InviteAcceptRoleChangeAndRemove(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newMemberCLI(t, fake, oneMemberConfig("Ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	state := strings.Join(strings.Fields(cli.mustRun("state", "show", "kimchi_member.test")), " ")
	for _, wanted := range []string{`id = "ana@example.com"`, `email = "Ana@example.com"`, `role = "member"`, `status = "invited"`} {
		if !strings.Contains(state, wanted) {
			t.Fatalf("state lacks %q:\n%s", wanted, state)
		}
	}
	posts := memberRequests(fake.recordedRequests(), http.MethodPost, "/v1/invitations")
	if len(posts) != 1 {
		t.Fatalf("invitation POSTs = %d, want 1", len(posts))
	}
	if posts[0].Header.Get("X-CastAi-Organization-Id") != "org1" || posts[0].Header.Get("Origin") != "https://app.kimchi.dev" {
		t.Fatalf("invitation headers = %#v", posts[0].Header)
	}
	var body map[string]any
	if err := json.Unmarshal(posts[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(posts[0].Body), `"userEmail":"ana@example.com"`) || !strings.Contains(string(posts[0].Body), "role-kimchi-member") {
		t.Fatalf("invitation body = %s", posts[0].Body)
	}
	fake.clearRecordedRequests()
	if plan := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(plan, "No changes.") {
		t.Fatalf("second plan is not empty:\n%s", plan)
	}
	for _, path := range []string{"/v1/me", "/users", "/roles", "/role-bindings", "/v1/invitations"} {
		if got := len(memberRequests(fake.recordedRequests(), http.MethodGet, path)); got != 1 {
			t.Errorf("GET %s count = %d, want 1", path, got)
		}
	}

	fake.acceptInvitation("Ana@example.com")
	if plan := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(plan, "No changes.") {
		t.Fatalf("plan after accepting =\n%s", plan)
	}
	cli.mustRun("apply", "-refresh-only", "-auto-approve", "-no-color", "-input=false")
	acceptedState := strings.Join(strings.Fields(cli.mustRun("state", "show", "kimchi_member.test")), " ")
	if !strings.Contains(acceptedState, `status = "active"`) || strings.Contains(acceptedState, "user_id = null") {
		t.Fatalf("accepted state =\n%s", acceptedState)
	}
	cli.resourceConfig(fake, oneMemberConfig("Ana@example.com", "viewer"))
	fake.clearRecordedRequests()
	applyOutput := cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := len(memberRequests(fake.recordedRequests(), http.MethodPatch, "/role-bindings/binding-joined-2")); got != 1 {
		t.Fatalf("accepted binding PATCH count = %d, want 1; apply output\n%s\nrequests %#v", got, applyOutput, fake.recordedRequests())
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("role change did not settle:\n%s", output)
	}
	cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
	if len(fake.memberOrganization().users) != 1 {
		t.Fatalf("users after destroy = %#v", fake.memberOrganization().users)
	}
}

func TestAccMemberCLI_ExpiredInvitationAndImportNotFound(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.expireInvitations("ana@example.com")
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, "Invitation is no longer open") || !strings.Contains(plan, "will be created") {
		t.Fatalf("expired invitation plan:\n%s", plan)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/v1/invitations")); got != 1 {
		t.Fatalf("replacement invitation count = %d", got)
	}
	missing := newMemberCLI(t, fake, oneMemberConfig("nobody@example.com", "member"))
	output, err := missing.run(context.Background(), "import", "-no-color", "-input=false", "kimchi_member.test", "NoBody@example.com")
	if err == nil || !strings.Contains(output, "Member not found") {
		t.Fatalf("missing import: %v\n%s", err, output)
	}
}

func TestAccMemberCLI_ImportActiveAndEmptyPlan(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-ana", "Ana@example.com")
	fake.setMemberBindings(fakeMemberBinding("binding-ana", "user-ana", "role-member"))
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("import", "-no-color", "-input=false", "kimchi_member.test", "Ana@example.com")
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("matching import was not empty:\n%s", output)
	}
}

func TestAccMemberCLI_DuplicateAccountsAndEmailValidation(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.addMemberUser("user-a", "ana@example.com")
	fake.addMemberUser("user-b", "Ana@example.com")
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
	normalized := strings.Join(strings.Fields(output), " ")
	if err == nil || !strings.Contains(normalized, "more than one account") || !strings.Contains(normalized, "remove one of them in the console") {
		t.Fatalf("duplicate account plan: %v\n%s", err, output)
	}
	for _, email := range []string{"", "ana example.com", "a@@example.com", "Ana <ana@example.com>", "ana@example.com ", "@example.com", "ana@"} {
		t.Run(fmt.Sprintf("invalid_%q", email), func(t *testing.T) {
			cli.resourceConfig(fake, oneMemberConfig(email, "member"))
			output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
			if err == nil || !strings.Contains(output, "Invalid email") {
				t.Fatalf("invalid email %q: %v\n%s", email, err, output)
			}
		})
	}
}

func seedMemberInvitationWithProduct(fake *fakeAPI, id, email, product, roleID string) {
	fake.mu.Lock()
	defer fake.mu.Unlock()
	fake.members[fakeMemberOrgID].invitations = append(fake.members[fakeMemberOrgID].invitations, kimchiapi.MemberInvitation{
		ID: id, Email: email, Product: product,
		Bindings: []kimchiapi.InvitationRoleBinding{{RoleID: roleID, Scopes: []kimchiapi.InvitationRoleScope{{ID: fakeMemberOrgID, Type: "ORGANIZATION"}}}},
	})
}

func TestAccMemberCLI_DestroyPreservesOtherProductInvitation(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	seedMemberInvitationWithProduct(fake, "invitation-kimchi", "ana@example.com", "PRODUCT_TYPE_KIMCHI", "role-kimchi-member")
	seedMemberInvitationWithProduct(fake, "invitation-castai", "Ana@example.com", "PRODUCT_TYPE_CASTAI", "role-member")
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.clearRecordedRequests()
	cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
	if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/v1/invitations/invitation-kimchi")); got != 1 {
		t.Fatalf("managed invitation cancellations = %d, want 1", got)
	}
	if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/v1/invitations/invitation-castai")); got != 0 {
		t.Fatalf("other-product invitation cancellations = %d, want 0", got)
	}
	invitations := fake.memberOrganization().invitations
	if len(invitations) != 1 || invitations[0].ID != "invitation-castai" || invitations[0].Product != "PRODUCT_TYPE_CASTAI" {
		t.Fatalf("invitations after destroy = %#v", invitations)
	}
}

func TestAccMemberCLI_CreateBesideOtherProductInvitation(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	seedMemberInvitationWithProduct(fake, "invitation-castai", "Ana@example.com", "PRODUCT_TYPE_CASTAI", "role-member")
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/v1/invitations")); got != 1 {
		t.Fatalf("new Kimchi invitations = %d, want 1", got)
	}
	if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/v1/invitations/invitation-castai")); got != 0 {
		t.Fatalf("other-product invitation cancellations = %d, want 0", got)
	}
	invitations := fake.memberOrganization().invitations
	if len(invitations) != 2 {
		t.Fatalf("invitations after create = %#v, want both products", invitations)
	}
	byID := map[string]kimchiapi.MemberInvitation{}
	for _, invitation := range invitations {
		byID[invitation.ID] = invitation
	}
	if byID["invitation-castai"].Product != "PRODUCT_TYPE_CASTAI" || byID["invitation-1"].Product != "PRODUCT_TYPE_KIMCHI" {
		t.Fatalf("invitation products after create = %#v", invitations)
	}
}

func TestAccMemberCLI_CreateReplacesOtherProductInvitationWithSameSpelling(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	seedMemberInvitationWithProduct(fake, "invitation-castai", "ana@example.com", "PRODUCT_TYPE_CASTAI", "role-member")
	cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/v1/invitations")); got != 1 {
		t.Fatalf("new Kimchi invitations = %d, want 1", got)
	}
	if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "/v1/invitations/")); got != 0 {
		t.Fatalf("invitation cancellations = %d, want 0", got)
	}
	invitations := fake.memberOrganization().invitations
	if len(invitations) != 1 || invitations[0].Product != "PRODUCT_TYPE_KIMCHI" || invitations[0].Email != "ana@example.com" {
		t.Fatalf("invitations after create = %#v, want only the Kimchi invitation", invitations)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("second plan is not empty:\n%s", output)
	}
}

func TestAccMemberCLI_InvitationTakeovers(t *testing.T) {
	t.Parallel()
	newInvitationAPI := func(t *testing.T) *fakeAPI {
		fake := newFakeAPI(t, emptyOmitted)
		return fake
	}
	seedInvitation := func(fake *fakeAPI, id, email, roleID string) {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		fake.members[fakeMemberOrgID].invitations = append(fake.members[fakeMemberOrgID].invitations, kimchiapi.MemberInvitation{
			ID: id, Email: email, Bindings: []kimchiapi.InvitationRoleBinding{{RoleID: roleID, Scopes: []kimchiapi.InvitationRoleScope{{ID: fakeMemberOrgID, Type: "ORGANIZATION"}}}},
		})
	}
	t.Run("same role sends nothing", func(t *testing.T) {
		fake := newInvitationAPI(t)
		seedInvitation(fake, "invitation-existing", "Ana@example.com", "role-member")
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "member"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/v1/invitations")); got != 0 {
			t.Fatalf("same-role takeover sent %d invitations", got)
		}
	})
	t.Run("different role and spellings settle to one", func(t *testing.T) {
		fake := newInvitationAPI(t)
		seedInvitation(fake, "invitation-upper", "Ana@example.com", "role-member")
		seedInvitation(fake, "invitation-lower", "ana@example.com", "role-member")
		cli := newMemberCLI(t, fake, oneMemberConfig("ana@example.com", "viewer"))
		plan := cli.mustRun("plan", "-no-color", "-input=false")
		if !strings.Contains(plan, "open invitation will be replaced") {
			t.Fatalf("replacement warning missing:\n%s", plan)
		}
		fake.clearRecordedRequests()
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		if got := len(memberRequests(fake.recordedRequests(), http.MethodPost, "/v1/invitations")); got != 1 {
			t.Fatalf("new invitation count = %d", got)
		}
		if got := len(memberRequests(fake.recordedRequests(), http.MethodDelete, "invitation-upper")); got != 1 {
			t.Fatalf("other-spelling cancellation count = %d", got)
		}
		if got := len(fake.memberOrganization().invitations); got != 1 {
			t.Fatalf("open invitations = %d", got)
		}
	})
}
