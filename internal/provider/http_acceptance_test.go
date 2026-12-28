package provider

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestAccWorkspaceTemplate_RedirectIsErrorAndDoesNotForwardKey(t *testing.T) {
	var redirectedCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectedCalls.Add(1)
		if key := r.Header.Get("X-API-Key"); key != "" {
			t.Errorf("redirected request received API key %q", key)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"tpl-1","name":"redirect"}`)
	}))
	defer target.Close()

	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirect.Close()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig(redirect.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "redirect"
}
`,
				ExpectError: regexp.MustCompile(`(?s)answered with a redirect.*api_url may be wrong`),
			},
		},
	})
	if calls := redirectedCalls.Load(); calls != 0 {
		t.Fatalf("redirect target received %d requests, want 0", calls)
	}
}

func TestAccWorkspaceTemplate_ImportRejectsInvalidID(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "invalid-import"
}
`,
				ResourceName:  testResourceAddress,
				ImportState:   true,
				ImportStateId: "bad/id",
				ExpectError:   regexp.MustCompile(`(?s)Invalid import ID.*template id must be non-empty`),
			},
		},
	})
	if fake.wasListCalled() {
		t.Fatal("invalid import ID reached the list endpoint")
	}
}
