package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

func TestAccWorkspace_DeletedOutsideTerraformPlansCreate(t *testing.T) {
	for _, status := range []string{"not_found", "ARCHIVED", "DELETING"} {
		t.Run(status, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{
					{Config: testWorkspaceBaseConfig(fake)},
					{
						PreConfig: func() {
							if status == "not_found" {
								fake.deleteWorkspace(testWorkspaceID)
							} else {
								fake.setWorkspaceStatus(status)
							}
						},
						Config:             testWorkspaceBaseConfig(fake),
						PlanOnly:           true,
						ExpectNonEmptyPlan: true,
						ConfigPlanChecks: resource.ConfigPlanChecks{PostApplyPostRefresh: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(testWorkspaceAddress, plancheck.ResourceActionCreate),
						}},
					},
				},
			})
		})
	}
}

func TestAccWorkspace_DestroyArchiveAndPermanent(t *testing.T) {
	for _, permanent := range []bool{false, true} {
		t.Run(fmt.Sprintf("permanent_%t", permanent), func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			options := ""
			if permanent {
				options = "delete_permanently = true"
			}
			config := workspaceIdleConfig(fake, `idle_timeout = "4h"`, options)

			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{
					{Config: config},
					{
						PreConfig: fake.clearRecordedRequests,
						Config:    config,
						Destroy:   true,
						Check: testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
							deletes := workspaceRequests(requests, "DELETE")
							if len(deletes) != 1 {
								return fmt.Errorf("DELETE count = %d, want 1", len(deletes))
							}
							expectedQuery := ""
							if permanent {
								expectedQuery = "deleteOption=IMMEDIATE_DELETE"
							}
							if deletes[0].Query != expectedQuery {
								return fmt.Errorf("DELETE query = %q, want %q", deletes[0].Query, expectedQuery)
							}
							if fake.templateCount() != 0 {
								return fmt.Errorf("destroying workspace and template together left %d templates", fake.templateCount())
							}
							return nil
						}),
					},
				},
			})
		})
	}
}

func TestAccWorkspace_DeleteWithoutAnswerChecksGetOnce(t *testing.T) {
	for _, permanent := range []bool{false, true} {
		t.Run(fmt.Sprintf("permanent_%t", permanent), func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			options := ""
			if permanent {
				options = "delete_permanently = true"
			}
			config := workspaceIdleConfig(fake, "", options)
			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{
					{Config: config},
					{
						PreConfig: func() {
							fake.setWorkspaceDeleteDrops(1)
							fake.clearRecordedRequests()
						},
						Config:  config,
						Destroy: true,
					},
				},
			})
			requests := fake.recordedRequests()
			if got := len(workspaceRequests(requests, "DELETE")); got != 1 {
				t.Fatalf("DELETE count = %d, want 1", got)
			}
			confirmationGets := 0
			seenDelete := false
			for _, request := range requests {
				if !strings.Contains(request.Path, "/workspaces/") {
					continue
				}
				if request.Method == "DELETE" {
					seenDelete = true
				} else if seenDelete && request.Method == "GET" {
					confirmationGets++
				}
			}
			if confirmationGets != 1 {
				t.Fatalf("confirmation GET count = %d, want 1", confirmationGets)
			}
		})
	}
}

func TestAccWorkspace_UnconfirmedDeleteLeavesStateForNextRun(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := workspaceIdleConfig(fake, "", "")
	firstDeleteCount := 0

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig: func() {
					fake.setWorkspaceDeleteErrors(503)
					fake.clearRecordedRequests()
				},
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`Workspace deletion was not confirmed`),
			},
			{
				PreConfig: func() {
					firstDeleteCount = len(workspaceRequests(fake.recordedRequests(), "DELETE"))
				},
				Config:  config,
				Destroy: true,
			},
		},
	})
	if firstDeleteCount != 1 {
		t.Fatalf("first run DELETE count = %d, want 1", firstDeleteCount)
	}
	if got := len(workspaceRequests(fake.recordedRequests(), "DELETE")); got != 2 {
		t.Fatalf("second run did not use retained state: total DELETE count = %d, want 2", got)
	}
}

func TestAccWorkspace_DeleteForbiddenMessage(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := workspaceIdleConfig(fake, "", "")
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:   func() { fake.setWorkspaceForbidDelete(true) },
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)Not allowed to delete this workspace.*Only the person or service account.*can delete it.*lower[[:space:]]+role.*another organization.*Access[[:space:]]+control[[:space:]]+>.*a[[:space:]]+new[[:space:]]+one[[:space:]]+is[[:space:]]+a[[:space:]]+Viewer.*Member[[:space:]]+is[[:space:]]+enough[[:space:]]+for[[:space:]]+what[[:space:]]+it[[:space:]]+creates[[:space:]]+itself.*Owner[[:space:]]+also[[:space:]]+covers[[:space:]]+what[[:space:]]+others[[:space:]]+created`),
			},
			{
				PreConfig: func() { fake.setWorkspaceForbidDelete(false) },
				Config:    config,
				Destroy:   true,
			},
		},
	})
}

func TestAccWorkspace_ImportMatchingConfigurationAndDefaultFlags(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := testWorkspaceBaseConfig(fake)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				Config:            config,
				ResourceName:      testWorkspaceAddress,
				ImportState:       true,
				ImportStateIdFunc: testAccImportStateIDFunc(testWorkspaceAddress),
				ImportStateVerify: true,
			},
			{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
		},
	})
	if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 0 {
		t.Fatalf("import without state or configured network rules sent %d PATCHes", got)
	}
	for _, request := range fake.recordedRequests() {
		if strings.Contains(request.Path, ":suspend") || strings.Contains(request.Path, ":resume") {
			t.Fatalf("provider called forbidden action %s", request.Path)
		}
	}
	if fake.wasListCalled() {
		t.Fatal("provider called a list operation")
	}
}

func TestAccWorkspace_ImportWithoutTemplateIsRefused(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	id := "10000000-0000-0000-0000-000000000099"
	fake.setWorkspace(&fakeWorkspace{ID: id, Name: "not from template", Status: "ACTIVE", URI: "wss://import.example.test"})
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace" "test" {
  name = "not from template"
  template = { id = "00000000-0000-0000-0000-000000000001" }
}
`
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{{
			Config:        config,
			ResourceName:  testWorkspaceAddress,
			ImportState:   true,
			ImportStateId: id,
			ExpectError:   regexp.MustCompile(`only manages workspaces created from a template`),
		}},
	})
}
