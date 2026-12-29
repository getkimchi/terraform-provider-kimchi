package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

const testWorkspaceID2 = "10000000-0000-0000-0000-000000000002"

func repeatedWorkspaceStatus(status string, count int) []string {
	result := make([]string, count)
	for i := range result {
		result[i] = status
	}
	return result
}

func workspacePOSTCount(requests []fakeRecordedRequest) int {
	count := 0
	for _, request := range requests {
		if request.Method == "POST" && request.Path == "/ai-optimizer/v1beta/organizations/org1/workspaces" {
			count++
		}
	}
	return count
}

func TestAccWorkspace_CreateDeadlineTaintsAndNextApplyReplaces(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setWorkspaceStatusScript(repeatedWorkspaceStatus("INITIALIZING", 1000))
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "backend" { name = "backend" }
resource "kimchi_workspace" "test" {
  name = "backend dev"
  template = kimchi_workspace_template.backend
  idle_timeout = "4h"
  timeouts = { create = "1s" }
}
`

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`terraform untaint <address>`),
			},
			{
				PreConfig: fake.clearRecordedRequests,
				Config:    config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testWorkspaceAddress, "id", testWorkspaceID2),
					testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
						if got := workspacePOSTCount(requests); got != 1 {
							return fmt.Errorf("POST count on replacement apply = %d, want 1", got)
						}
						deletes := workspaceRequests(requests, "DELETE")
						if len(deletes) != 1 {
							return fmt.Errorf("DELETE count = %d, want 1", len(deletes))
						}
						if !strings.Contains(deletes[0].Path, testWorkspaceID) {
							return fmt.Errorf("replacement deleted %q, want original workspace", deletes[0].Path)
						}
						return nil
					}),
				),
			},
		},
	})
}

func TestAccWorkspace_CreateDeadlineWithoutIdleHasNoUnknownState(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setWorkspaceStatusScript(repeatedWorkspaceStatus("INITIALIZING", 1000))
	config := workspaceIdleConfig(fake, "", `timeouts = { create = "1s" }`)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`terraform untaint <address>`),
		}},
	})
}

func TestAccWorkspace_PollToleratesFailedAndTemporaryReadFailures(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setWorkspaceStatusScript([]string{"FAILED", "INITIALIZING", "ACTIVE", "ACTIVE"})
	fake.setWorkspaceReadErrors(testWorkspaceID, []int{502, 503})
	fake.setWorkspaceDropReads(testWorkspaceID, 4)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{{
			Config: testWorkspaceBaseConfig(fake),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(testWorkspaceAddress, "status", "ACTIVE"),
				testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
					if got := len(workspaceRequests(requests, "GET")); got < 10 {
						return fmt.Errorf("GET count = %d, expected retries and multiple polls", got)
					}
					return nil
				}),
			),
		}},
	})
}

func TestAccWorkspace_TerminalStatusAndDisappearanceStopWaiting(t *testing.T) {
	for _, scenario := range []string{"TERMINATED", "not_found"} {
		t.Run(scenario, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			if scenario == "TERMINATED" {
				fake.setWorkspaceStatusScript([]string{"TERMINATED"})
			} else {
				fake.setWorkspaceDeleteAfterReads(testWorkspaceID, 1)
			}

			expectedMessage := `status is TERMINATED`
			if scenario == "not_found" {
				expectedMessage = `status 404`
			}
			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{{
					Config:      testWorkspaceBaseConfig(fake),
					ExpectError: regexp.MustCompile(expectedMessage),
				}},
			})
			if got := len(workspaceRequests(fake.recordedRequests(), "GET")); got != map[string]int{"TERMINATED": 1, "not_found": 2}[scenario] {
				t.Fatalf("GET count = %d; polling did not stop quickly", got)
			}
		})
	}
}

func TestAccWorkspace_AmbiguousCreateIsNeverRepeated(t *testing.T) {
	for _, scenario := range []string{"dropped", "status_503"} {
		t.Run(scenario, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			if scenario == "dropped" {
				fake.setWorkspaceCreateDrops(1)
			} else {
				fake.setWorkspaceCreateErrors(503)
			}

			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{{
					Config:      testWorkspaceBaseConfig(fake),
					ExpectError: regexp.MustCompile(`(?s)Workspace may have been created.*backend dev.*console.*delete it there or import it`),
				}},
			})
			if got := workspacePOSTCount(fake.recordedRequests()); got != 1 {
				t.Fatalf("POST count = %d, want exactly 1", got)
			}
		})
	}
}

func TestAccWorkspace_CreateErrorMessages(t *testing.T) {
	for _, scenario := range []struct {
		name    string
		prepare func(*fakeAPI)
		config  func(*fakeAPI) string
		message string
	}{
		{name: "unknown_template", config: func(fake *fakeAPI) string {
			return testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace" "test" {
  name = "missing template"
  template = { id = "00000000-0000-0000-0000-000000000099" }
}
`
		}, message: `(?s)template with this ID does not exist in this organization`},
		{name: "limit", prepare: func(fake *fakeAPI) { fake.setWorkspaceLimit(true) }, config: testWorkspaceBaseConfig,
			message: `raise[[:space:]]+the[[:space:]]+limit`},
		{name: "forbidden", prepare: func(fake *fakeAPI) { fake.setWorkspaceForbidCreate(true) }, config: testWorkspaceBaseConfig,
			message: `(?s)Not allowed to create a workspace.*role of the API key.*create workspaces.*Access[[:space:]]+control[[:space:]]+>.*a[[:space:]]+new[[:space:]]+one[[:space:]]+is[[:space:]]+a[[:space:]]+Viewer.*Member[[:space:]]+is[[:space:]]+enough[.]`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			if scenario.prepare != nil {
				scenario.prepare(fake)
			}
			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps:                    []resource.TestStep{{Config: scenario.config(fake), ExpectError: regexp.MustCompile(scenario.message)}},
			})
			wantPOSTs := 1
			if scenario.name == "unknown_template" {
				wantPOSTs = 0
			}
			if got := workspacePOSTCount(fake.recordedRequests()); got != wantPOSTs {
				t.Fatalf("POST count = %d, want %d", got, wantPOSTs)
			}
		})
	}
}

func TestAccWorkspace_RenameOnlySendsOneMinimalPut(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := func(name string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  memory = "8192Mi"
}
resource "kimchi_workspace" "test" {
  name = %q
  template = kimchi_workspace_template.backend
}
`, name)
	}
	var originalID string

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("before rename"), Check: testCheckWorkspaceID(&originalID)},
			{
				PreConfig: fake.clearRecordedRequests,
				Config:    config("after rename"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrWith(testWorkspaceAddress, "id", func(value string) error {
						if value != originalID {
							return fmt.Errorf("workspace ID changed from %q to %q", originalID, value)
						}
						return nil
					}),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "name", "after rename"),
					testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
						if err := requireExactlyOneWorkspaceWrite(requests, "PUT", map[string]any{"description": "after rename"}); err != nil {
							return err
						}
						if len(workspaceRequests(requests, "PATCH")) != 0 || len(workspaceRequests(requests, "DELETE")) != 0 {
							return fmt.Errorf("rename sent an unrelated write: %#v", requests)
						}
						if got := len(workspaceRequests(requests, "GET")); got != 3 {
							return fmt.Errorf("rename GET count = %d, want refresh, pre-update and final reads", got)
						}
						return nil
					}),
				),
			},
		},
	})
}

func TestAccWorkspace_RenameNeverUpsertsGoneWorkspace(t *testing.T) {
	expectedDetail := "The workspace no longer exists. Run Terraform again so it can create a new workspace."
	expectedErrorPattern := `Workspace was deleted outside Terraform(?s:.*)` + strings.ReplaceAll(regexp.QuoteMeta(expectedDetail), " ", `[[:space:]]+`)
	for _, status := range []string{"not_found", "ARCHIVED", "DELETING"} {
		t.Run(status, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			config := func(name string) string {
				return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" { name = "backend" }
resource "kimchi_workspace" "test" {
  name = %q
  template = kimchi_workspace_template.backend
}
`, name)
			}

			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{
					{Config: config("original")},
					{
						PreConfig: func() {
							if status == "not_found" {
								fake.setWorkspaceDeleteAfterReads(testWorkspaceID, 1)
							} else {
								fake.setWorkspaceStatusScript([]string{"ACTIVE", status})
							}
						},
						Config:      config("renamed"),
						ExpectError: regexp.MustCompile(expectedErrorPattern),
					},
				},
			})
			if got := len(workspaceRequests(fake.recordedRequests(), "PUT")); got != 0 {
				t.Fatalf("PUT count = %d, want 0", got)
			}
		})
	}
}
