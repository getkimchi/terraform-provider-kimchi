package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

func workspaceIdleConfig(fake *fakeAPI, idleLine, options string) string {
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" { name = "backend" }
resource "kimchi_workspace" "test" {
  name = "idle test"
  template = kimchi_workspace_template.backend
  %s
  %s
}
`, idleLine, options)
}

func expectedWorkspacePatch(idleTimeout string, reboot bool) map[string]any {
	body := map[string]any{
		"organizationId": "org1",
		"id":             testWorkspaceID,
		"idleTimeout":    idleTimeout,
	}
	if reboot {
		body["reboot"] = true
	}
	return body
}

func TestAccWorkspace_IdleTimeoutOnHibernatedWorkspaceDoesNotWakeIt(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: workspaceIdleConfig(fake, `idle_timeout = "4h"`, "")},
			{
				PreConfig: func() {
					fake.setWorkspaceStatus("SUSPENDED")
					fake.clearRecordedRequests()
				},
				Config: workspaceIdleConfig(fake, `idle_timeout = "8h"`, ""),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testWorkspaceAddress, "status", "SUSPENDED"),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "idle_timeout", "8h"),
					testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
						if err := requireExactlyOneWorkspaceWrite(requests, "PATCH", expectedWorkspacePatch("28800s", false)); err != nil {
							return err
						}
						if workspace := fake.getWorkspace(testWorkspaceID); workspace.Status != "SUSPENDED" {
							return fmt.Errorf("workspace was woken: %s", workspace.Status)
						}
						return nil
					}),
				),
			},
		},
	})
}

func TestAccWorkspace_RunningIdleChangeWithoutPermissionFailsAtApply(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: workspaceIdleConfig(fake, `idle_timeout = "4h"`, "")},
			{
				Config:      workspaceIdleConfig(fake, `idle_timeout = "8h"`, ""),
				ExpectError: regexp.MustCompile(`Workspace restart required`),
			},
		},
	})
	requests := fake.recordedRequests()
	if len(workspaceRequests(requests, "PATCH")) != 0 || len(workspaceRequests(requests, "PUT")) != 0 {
		t.Fatalf("refused plan sent a workspace write: %#v", requests)
	}
}

func TestAccWorkspace_AllowRestartPatchesRebootAndWaits(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: workspaceIdleConfig(fake, `idle_timeout = "4h"`, "")},
			{
				PreConfig: fake.clearRecordedRequests,
				Config:    workspaceIdleConfig(fake, `idle_timeout = "8h"`, "allow_restart = true"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testWorkspaceAddress, "status", "ACTIVE"),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "idle_timeout", "8h"),
					testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
						if err := requireExactlyOneWorkspaceWrite(requests, "PATCH", expectedWorkspacePatch("28800s", true)); err != nil {
							return err
						}
						if got := len(workspaceRequests(requests, "GET")); got < 5 {
							return fmt.Errorf("restart wait made only %d GETs", got)
						}
						return nil
					}),
				),
			},
		},
	})
}

func TestAccWorkspace_RefusedPatchIsNotRetried(t *testing.T) {
	for _, scenario := range []struct {
		status  int
		message string
	}{{400, `workspace patch refused`}, {403, `(?s)Not allowed to change this workspace.*Only the person or service account.*can change it.*lower[[:space:]]+role.*Access[[:space:]]+control[[:space:]]+>.*a[[:space:]]+new[[:space:]]+one[[:space:]]+is[[:space:]]+a[[:space:]]+Viewer.*Member[[:space:]]+is[[:space:]]+enough[[:space:]]+for[[:space:]]+what[[:space:]]+it[[:space:]]+creates[[:space:]]+itself.*Owner[[:space:]]+also[[:space:]]+covers[[:space:]]+what[[:space:]]+others[[:space:]]+created`}, {429, `(?s)Workspace limit reached.*workspace patch refused.*smaller template`}} {
		t.Run(fmt.Sprint(scenario.status), func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{
					{Config: workspaceIdleConfig(fake, `idle_timeout = "4h"`, "allow_restart = true")},
					{
						PreConfig:   func() { fake.setWorkspacePatchErrors(testWorkspaceID, scenario.status) },
						Config:      workspaceIdleConfig(fake, `idle_timeout = "8h"`, "allow_restart = true"),
						ExpectError: regexp.MustCompile(scenario.message),
					},
				},
			})
			if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 1 {
				t.Fatalf("PATCH count = %d, want 1", got)
			}
		})
	}
}

func TestAccWorkspace_RemovingAndRespellingIdleTimeoutIsEmptyPlan(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: workspaceIdleConfig(fake, `idle_timeout = "4h"`, "")},
			{
				PreConfig:        fake.clearRecordedRequests,
				Config:           workspaceIdleConfig(fake, "", ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.TestCheckResourceAttr(testWorkspaceAddress, "idle_timeout", "4h"),
			},
			{
				Config:           workspaceIdleConfig(fake, `idle_timeout = "240m"`, ""),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check:            resource.TestCheckResourceAttr(testWorkspaceAddress, "idle_timeout", "4h"),
			},
		},
	})
	for _, method := range []string{"PUT", "PATCH"} {
		if got := len(workspaceRequests(fake.recordedRequests(), method)); got != 0 {
			t.Fatalf("omission/equivalent spelling sent %d %s requests", got, method)
		}
	}
}

func TestAccWorkspace_LocalOnlyChangesSendNoWrite(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	options := `allow_restart = true
  delete_permanently = true
  timeouts = { create = "20m", update = "20m" }`

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: workspaceIdleConfig(fake, `idle_timeout = "4h"`, "")},
			{
				PreConfig: fake.clearRecordedRequests,
				Config:    workspaceIdleConfig(fake, `idle_timeout = "4h"`, options),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testWorkspaceAddress, "allow_restart", "true"),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "delete_permanently", "true"),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "timeouts.create", "20m"),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "timeouts.update", "20m"),
					testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
						for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
							if got := len(workspaceRequests(requests, method)); got != 0 {
								return fmt.Errorf("local-only update sent %d %s requests", got, method)
							}
						}
						return nil
					}),
				),
			},
			{Config: workspaceIdleConfig(fake, `idle_timeout = "4h"`, options), PlanOnly: true, ExpectNonEmptyPlan: false},
		},
	})
}

func TestAccWorkspace_PatchFailurePreservesRenameAndRetriesOnlyMemory(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := func(name, memory string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  memory = %q
}
resource "kimchi_workspace" "test" {
  name = %q
  template = kimchi_workspace_template.backend
  allow_restart = true
}
`, memory, name)
	}

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: config("before", "8Gi")},
			{
				PreConfig: func() {
					fake.setWorkspacePatchErrors(testWorkspaceID, 400)
					fake.clearRecordedRequests()
				},
				Config:      config("after", "16Gi"),
				ExpectError: regexp.MustCompile(`workspace patch refused`),
			},
			{
				PreConfig: fake.clearRecordedRequests,
				Config:    config("after", "16Gi"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testWorkspaceAddress, "name", "after"),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "template.memory", "16Gi"),
					testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
						if got := len(workspaceRequests(requests, "PUT")); got != 0 {
							return fmt.Errorf("next apply repeated the saved rename %d times", got)
						}
						return requireExactlyOneWorkspaceWrite(requests, "PATCH", map[string]any{"organizationId": "org1", "id": testWorkspaceID, "memory": "16Gi", "reboot": true})
					}),
				),
			},
		},
	})
}

func TestAccWorkspace_ExternalHibernationKeepsPlanAndOutputUnchanged(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := workspaceIdleConfig(fake, `idle_timeout = "4h"`, "") + `
output "workspace_name" { value = kimchi_workspace.test.name }
`

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				PreConfig:        func() { fake.setWorkspaceStatus("SUSPENDED") },
				Config:           config,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{plancheck.ExpectEmptyPlan()}},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testWorkspaceAddress, "status", "SUSPENDED"),
					resource.TestCheckOutput("workspace_name", "idle test"),
				),
			},
		},
	})
	if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 0 {
		t.Fatalf("external hibernation triggered %d PATCH requests", got)
	}
}
