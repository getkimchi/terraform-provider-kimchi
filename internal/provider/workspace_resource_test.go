package provider

import (
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/terraform"
)

const (
	testWorkspaceAddress = "kimchi_workspace.test"
	testWorkspaceID      = "10000000-0000-0000-0000-000000000001"
)

var testAccFastProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"kimchi": providerserver.NewProtocol6WithError(&kimchiProvider{version: "test", workspacePollInterval: testWorkspacePollInterval}),
}

const testWorkspacePollInterval = 5 * time.Millisecond

func testWorkspaceBaseConfig(fake *fakeAPI) string {
	return testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "backend" {
  name = "backend"
}

resource "kimchi_workspace" "test" {
  name        = "backend dev"
  template = kimchi_workspace_template.backend
  idle_timeout = "4h"
}
`
}

func testCheckWorkspaceID(target *string) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		rs := state.RootModule().Resources[testWorkspaceAddress]
		if rs == nil {
			return fmt.Errorf("%s missing from state", testWorkspaceAddress)
		}
		*target = rs.Primary.ID
		return nil
	}
}

func testCheckWorkspaceRequests(fake *fakeAPI, check func([]fakeRecordedRequest) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		return check(fake.recordedRequests())
	}
}

func requireExactlyOneWorkspaceWrite(requests []fakeRecordedRequest, method string, expected map[string]any) error {
	writes := workspaceRequests(requests, method)
	if len(writes) != 1 {
		return fmt.Errorf("%s requests = %d, want 1", method, len(writes))
	}
	var actual map[string]any
	if err := json.Unmarshal(writes[0].Body, &actual); err != nil {
		return err
	}
	if !reflect.DeepEqual(actual, expected) {
		return fmt.Errorf("%s body = %#v, want %#v", method, actual, expected)
	}
	return nil
}

func TestAccWorkspace_CreateWaitsForConsecutiveReadyAnswers(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setWorkspaceStatusScript([]string{"INITIALIZING", "ACTIVE", "INITIALIZING", "ACTIVE", "ACTIVE"})
	config := testWorkspaceBaseConfig(fake)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testWorkspaceAddress, "id", testWorkspaceID),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "name", "backend dev"),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "idle_timeout", "4h"),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "status", "ACTIVE"),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "uri", "wss://quiet-otter.example.test"),
					resource.TestCheckNoResourceAttr(testWorkspaceAddress, "secretReferences"),
					testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
						for _, request := range requests {
							if request.Method == "POST" && request.Path == "/ai-optimizer/v1beta/organizations/org1/workspaces" {
								var actual map[string]any
								if err := json.Unmarshal(request.Body, &actual); err != nil {
									return err
								}
								expected := map[string]any{"description": "backend dev", "templateId": "00000000-0000-0000-0000-000000000001", "idleTimeout": "14400s"}
								if !reflect.DeepEqual(actual, expected) {
									return fmt.Errorf("create body = %#v, want %#v", actual, expected)
								}
							}
						}
						if got := len(workspaceRequests(requests, "PATCH")); got != 0 {
							return fmt.Errorf("new workspace without network rules got %d PATCHes", got)
						}
						if got := len(workspaceRequests(requests, "GET")); got != 5 {
							return fmt.Errorf("GET count = %d, want 5", got)
						}
						return nil
					}),
				),
			},
			{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
		},
	})
}
