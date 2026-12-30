package kimchiapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi/orgapi"
)

func TestRoleBindingDefinitionChildOrganizationIDRoundTrip(t *testing.T) {
	original := RoleBindingUpdate{
		Name: "binding",
		Definition: RoleBindingDefinition{
			ChildOrganizationID: "child-org",
			RoleID:              "role-member",
		},
	}
	encoded, err := json.Marshal(original)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"childOrganizationId":"child-org"`) {
		t.Fatalf("child organization ID missing from PATCH: %s", encoded)
	}
	var decoded RoleBindingUpdate
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Definition.ChildOrganizationID != original.Definition.ChildOrganizationID {
		t.Fatalf("child organization ID = %q, want %q", decoded.Definition.ChildOrganizationID, original.Definition.ChildOrganizationID)
	}
	empty, err := json.Marshal(RoleBindingDefinition{RoleID: "role-member"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(empty), "childOrganizationId") {
		t.Fatalf("empty child organization ID was not omitted: %s", empty)
	}
}

func TestConvertInvitationPreservesProduct(t *testing.T) {
	for _, product := range []string{"PRODUCT_TYPE_KIMCHI", "PRODUCT_TYPE_CASTAI", "PRODUCT_TYPE_UNSPECIFIED", ""} {
		t.Run(product, func(t *testing.T) {
			id := "invitation-1"
			value := orgapi.CastaiUsersV1beta1PendingInvitation{Id: &id, InviteEmail: "ana@example.com"}
			if product != "" {
				typed := orgapi.CastaiRbacV1beta1ProductType(product)
				value.Product = &typed
			}
			invitation, err := convertInvitation(value)
			if err != nil {
				t.Fatal(err)
			}
			if invitation.Product != product {
				t.Fatalf("product = %q, want %q", invitation.Product, product)
			}
		})
	}
}

func TestMemberDirectoryReadsRunConcurrently(t *testing.T) {
	for _, refresh := range []bool{false, true} {
		t.Run(fmt.Sprintf("refresh=%t", refresh), func(t *testing.T) {
			expected := []string{"/v1/me", "/v1/organizations/org1/users", "/v1/organizations/org1/roles", "/v1/invitations", "/v1/organizations/org1/role-bindings"}
			if refresh {
				expected = []string{"/v1/organizations/org1/users", "/v1/invitations", "/v1/organizations/org1/role-bindings"}
			}
			arrived := make(chan string, len(expected))
			release := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				arrived <- r.URL.Path
				<-release
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/v1/me":
					_, _ = w.Write([]byte(`{"id":"caller"}`))
				case "/v1/organizations/org1/users":
					_, _ = w.Write([]byte(`{"users":[]}`))
				case "/v1/organizations/org1/roles":
					_, _ = w.Write([]byte(`{"roles":[]}`))
				case "/v1/invitations":
					_, _ = w.Write([]byte(`{"invitations":[],"nextCursor":""}`))
				case "/v1/organizations/org1/role-bindings":
					_, _ = w.Write([]byte(`{"roleBindings":[],"nextPage":{"cursor":""},"totalCount":"0"}`))
				default:
					http.Error(w, "not found", http.StatusNotFound)
				}
			}))
			defer server.Close()
			client, err := New(server.URL, "test-key", "test")
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() {
				if refresh {
					_, err := client.RefreshMemberDirectory(context.Background(), "org1", &MemberDirectory{MeID: "caller", Roles: []OrganizationRole{}})
					done <- err
					return
				}
				_, err := client.ReadMemberDirectory(context.Background(), "org1")
				done <- err
			}()
			var paths []string
			timer := time.NewTimer(3 * time.Second)
			for range expected {
				select {
				case path := <-arrived:
					paths = append(paths, path)
				case <-timer.C:
					close(release)
					if err := <-done; err != nil {
						t.Logf("read cleanup: %v", err)
					}
					t.Fatalf("reads did not run concurrently; received %v", paths)
				}
			}
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			close(release)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			sort.Strings(paths)
			sort.Strings(expected)
			for index := range expected {
				if paths[index] != expected[index] {
					t.Fatalf("read paths = %v, want %v", paths, expected)
				}
			}
		})
	}
}
