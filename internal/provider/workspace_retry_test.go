package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
)

const (
	workspaceChangingMessage = "workspace changed during update; retry the request"
	workspaceIdleUpdateHelp  = "This update also changes idle_timeout. Kimchi may not accept a new idle timeout for an existing workspace."
)

func workspaceRetryConfig(fake *fakeAPI, name, memory, storage string) string {
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  memory = %q
  storage = %q
}
resource "kimchi_workspace" "test" {
  name = %q
  template = kimchi_workspace_template.backend
  allow_restart = true
}
`, memory, storage, name)
}

func checkWorkspacePatchBody(request fakeRecordedRequest, expected map[string]any) error {
	var actual map[string]any
	if err := json.Unmarshal(request.Body, &actual); err != nil {
		return err
	}
	if !reflect.DeepEqual(actual, expected) {
		return fmt.Errorf("PATCH body = %#v, want %#v", actual, expected)
	}
	return nil
}

func TestAccWorkspace_ConcurrentChangeRetryThenAccepted(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: workspaceRetryConfig(fake, "retry", "8Gi", "10Gi")},
			{
				PreConfig: func() {
					fake.setWorkspacePatchRefusals(fakeWorkspacePatchRefusal{status: http.StatusBadRequest, message: workspaceChangingMessage})
					fake.clearRecordedRequests()
				},
				Config: workspaceRetryConfig(fake, "retry", "16Gi", "10Gi"),
				Check: testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
					patches := workspaceRequests(requests, "PATCH")
					if len(patches) != 2 {
						return fmt.Errorf("PATCH count = %d, want 2", len(patches))
					}
					firstPatch, secondPatch := -1, -1
					getBetween := 0
					for i, request := range requests {
						switch {
						case request.Method == http.MethodPatch && strings.Contains(request.Path, "/workspaces") && firstPatch == -1:
							firstPatch = i
						case request.Method == http.MethodPatch && strings.Contains(request.Path, "/workspaces") && secondPatch == -1:
							secondPatch = i
						case request.Method == http.MethodGet && strings.Contains(request.Path, "/workspaces") && firstPatch != -1 && secondPatch == -1:
							getBetween++
						}
					}
					if getBetween != 1 {
						return fmt.Errorf("GETs between refused and retry PATCH = %d, want 1", getBetween)
					}
					expected := map[string]any{"organizationId": "org1", "id": testWorkspaceID, "memory": "16Gi", "reboot": true}
					for _, patch := range patches {
						if err := checkWorkspacePatchBody(patch, expected); err != nil {
							return err
						}
					}
					return nil
				}),
			},
			{Config: workspaceRetryConfig(fake, "retry", "16Gi", "10Gi"), PlanOnly: true, ExpectNonEmptyPlan: false},
		},
	})
}

func TestAccWorkspaceCLI_UpdateSendsImmediateReboot(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"INITIALIZING", "FAILED"} {
		t.Run(status, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newWorkspaceCLI(t, workspaceRetryConfig(fake, "retry", "8Gi", "10Gi"))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

			fake.setWorkspaceStatusScript([]string{status, status, "INITIALIZING", "ACTIVE", "ACTIVE"})
			fake.clearRecordedRequests()
			cli.write(workspaceRetryConfig(fake, "retry", "16Gi", "10Gi"))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

			requests := fake.recordedRequests()
			patches := workspaceRequests(requests, "PATCH")
			if len(patches) != 1 {
				t.Fatalf("PATCH count = %d, want 1", len(patches))
			}
			if err := checkWorkspacePatchBody(patches[0], map[string]any{"organizationId": "org1", "id": testWorkspaceID, "memory": "16Gi", "reboot": true}); err != nil {
				t.Fatal(err)
			}
			for index, request := range requests {
				if request.Method != http.MethodPatch || !strings.Contains(request.Path, "/workspaces/") {
					continue
				}
				if index == 0 || requests[index-1].Method != http.MethodGet || !strings.Contains(requests[index-1].Path, "/workspaces/") {
					t.Fatalf("PATCH was not sent immediately after the update read: %#v", requests)
				}
				if got := len(workspaceRequests(requests[:index], "GET")); got != 2 {
					t.Fatalf("GET count before PATCH = %d, want only refresh and update reads", got)
				}
			}
		})
	}
}

func TestAccWorkspace_ConcurrentChangeRetryStopsAfterThreePatches(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	refusal := fakeWorkspacePatchRefusal{status: http.StatusConflict, message: workspaceChangingMessage}
	expectedDetail := "Kimchi refused the update 3 times because the workspace was changing at the same moment. Run Terraform again in a minute. Last answer: " + workspaceChangingMessage
	expectedErrorPattern := `Workspace was changing during the update(?s:.*)` + strings.ReplaceAll(regexp.QuoteMeta(expectedDetail), " ", `[[:space:]]+`)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: workspaceRetryConfig(fake, "retry", "8Gi", "10Gi")},
			{
				PreConfig: func() {
					fake.setWorkspacePatchRefusals(refusal, refusal, refusal)
					fake.clearRecordedRequests()
				},
				Config:      workspaceRetryConfig(fake, "retry", "16Gi", "10Gi"),
				ExpectError: regexp.MustCompile(expectedErrorPattern),
			},
			{
				PreConfig: func() {
					if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 3 {
						t.Fatalf("PATCH count after failed apply = %d, want 3", got)
					}
					fake.clearRecordedRequests()
				},
				Config: workspaceRetryConfig(fake, "retry", "16Gi", "10Gi"),
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(testWorkspaceAddress, plancheck.ResourceActionUpdate),
				}},
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testWorkspaceAddress, "template.memory", "16Gi"),
					testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
						return requireExactlyOneWorkspaceWrite(requests, "PATCH", map[string]any{"organizationId": "org1", "id": testWorkspaceID, "memory": "16Gi", "reboot": true})
					}),
				),
			},
		},
	})
}

func TestAccWorkspace_ConcurrentChangeRetryExcludesOtherRefusals(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusConflict} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{
					{Config: workspaceRetryConfig(fake, "retry", "8Gi", "10Gi")},
					{
						PreConfig: func() {
							fake.setWorkspacePatchRefusals(fakeWorkspacePatchRefusal{status: status, message: "workspace patch refused for another reason"})
							fake.clearRecordedRequests()
						},
						Config:      workspaceRetryConfig(fake, "retry", "16Gi", "10Gi"),
						ExpectError: regexp.MustCompile(`workspace patch refused for another reason`),
					},
				},
			})
			if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 1 {
				t.Fatalf("PATCH count = %d, want 1", got)
			}
		})
	}
}

func TestAccWorkspace_ConcurrentChangeRetryRecomputesStorage(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: workspaceRetryConfig(fake, "retry", "8Gi", "10Gi")},
			{
				PreConfig: func() {
					fake.setWorkspacePatchRefusals(fakeWorkspacePatchRefusal{status: http.StatusBadRequest, message: workspaceChangingMessage})
					fake.changeWorkspaceBetweenPatchAttempts(func(workspace *fakeWorkspace) { workspace.Storage = "20Gi" })
					fake.clearRecordedRequests()
				},
				Config: workspaceRetryConfig(fake, "retry", "16Gi", "20Gi"),
				Check: testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
					patches := workspaceRequests(requests, "PATCH")
					if len(patches) != 2 {
						return fmt.Errorf("PATCH count = %d, want 2", len(patches))
					}
					if err := checkWorkspacePatchBody(patches[0], map[string]any{"organizationId": "org1", "id": testWorkspaceID, "memory": "16Gi", "pvcSize": "20Gi", "reboot": true}); err != nil {
						return err
					}
					return checkWorkspacePatchBody(patches[1], map[string]any{"organizationId": "org1", "id": testWorkspaceID, "memory": "16Gi", "reboot": true})
				}),
			},
		},
	})
}

func TestAccWorkspace_ConcurrentChangeRetrySkipsRestartWhenHibernated(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: workspaceRetryConfig(fake, "retry", "8Gi", "10Gi")},
			{
				PreConfig: func() {
					fake.setWorkspacePatchRefusals(fakeWorkspacePatchRefusal{status: http.StatusBadRequest, message: workspaceChangingMessage})
					fake.changeWorkspaceBetweenPatchAttempts(func(workspace *fakeWorkspace) { workspace.Status = "SUSPENDED" })
					fake.clearRecordedRequests()
				},
				Config: workspaceRetryConfig(fake, "retry", "16Gi", "10Gi"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testWorkspaceAddress, "status", "SUSPENDED"),
					testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
						patches := workspaceRequests(requests, "PATCH")
						if len(patches) != 2 {
							return fmt.Errorf("PATCH count = %d, want 2", len(patches))
						}
						if err := checkWorkspacePatchBody(patches[1], map[string]any{"organizationId": "org1", "id": testWorkspaceID, "memory": "16Gi"}); err != nil {
							return err
						}
						if got := len(workspaceRequests(requests, "GET")); got != 4 {
							return fmt.Errorf("GET count = %d, want refresh, initial, retry and final reads without a restart wait", got)
						}
						return nil
					}),
				),
			},
		},
	})
}

func TestAccWorkspace_ConcurrentChangeRetryRechecksRestartPermission(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, workspaceIdleConfig(fake, `idle_timeout = "4h"`, ""))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setWorkspaceStatus("SUSPENDED")
	fake.setWorkspacePatchRefusals(fakeWorkspacePatchRefusal{status: http.StatusBadRequest, message: workspaceChangingMessage})
	fake.changeWorkspaceBetweenPatchAttempts(func(workspace *fakeWorkspace) { workspace.Status = "ACTIVE" })
	fake.clearRecordedRequests()
	cli.write(workspaceIdleConfig(fake, `idle_timeout = "8h"`, ""))

	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil {
		t.Fatal("retry with restart permission refused unexpectedly succeeded")
	}
	normalizedOutput := strings.Join(strings.Fields(output), " ")
	expected := "Changing idle_timeout needs a restart, and this workspace is running. A restart stops running programs and sessions; files in the home directory stay. Set allow_restart = true, or hibernate the workspace first, then run Terraform again."
	if !strings.Contains(normalizedOutput, "Workspace restart required") || !strings.Contains(normalizedOutput, expected) {
		t.Fatalf("retry restart error lacks %q:\n%s", expected, output)
	}
	if strings.Contains(normalizedOutput, "Terraform changed nothing on this workspace.") {
		t.Fatalf("retry restart error claims nothing changed after a refused PATCH:\n%s", output)
	}
	if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 1 {
		t.Fatalf("PATCH count = %d, want 1", got)
	}
}

func TestAccWorkspace_ConcurrentChangeRetryDoesNotRepeatRename(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: workspaceRetryConfig(fake, "before", "8Gi", "10Gi")},
			{
				PreConfig: func() {
					fake.setWorkspacePatchRefusals(fakeWorkspacePatchRefusal{status: http.StatusBadRequest, message: workspaceChangingMessage})
					fake.clearRecordedRequests()
				},
				Config: workspaceRetryConfig(fake, "after", "16Gi", "10Gi"),
				Check: testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
					if err := requireExactlyOneWorkspaceWrite(requests, "PUT", map[string]any{"description": "after"}); err != nil {
						return err
					}
					if got := len(workspaceRequests(requests, "PATCH")); got != 2 {
						return fmt.Errorf("PATCH count = %d, want 2", got)
					}
					return nil
				}),
			},
		},
	})
}

func TestAccWorkspaceCLI_RefusedIdleTimeoutAddsExistingWorkspaceHelp(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, workspaceIdleConfig(fake, `idle_timeout = "4h"`, "allow_restart = true"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setWorkspacePatchRefusals(fakeWorkspacePatchRefusal{status: http.StatusBadRequest, message: "workspace patch refused"})
	fake.clearRecordedRequests()
	cli.write(workspaceIdleConfig(fake, `idle_timeout = "8h"`, "allow_restart = true"))

	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil {
		t.Fatal("refused PATCH unexpectedly succeeded")
	}
	paragraph := workspaceIdleUpdateHelp + ` Set idle_timeout back to "4h", or remove it, and apply again to make the other changes.`
	if got := strings.Join(strings.Fields(output), " "); !strings.Contains(got, paragraph) {
		t.Fatalf("error lacks idle-timeout paragraph with old value:\n%s", output)
	}
	if !regexp.MustCompile(`workspace patch refused\r?\n\s*\r?\n\s*This update also changes idle_timeout`).MatchString(output) {
		t.Fatalf("idle-timeout paragraph is not separated by an empty line:\n%s", output)
	}
}

func TestAccWorkspaceCLI_RefusedPatchWithoutIdleTimeoutOmitsIdleHelp(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, workspaceRetryConfig(fake, "retry", "8Gi", "10Gi"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setWorkspacePatchRefusals(fakeWorkspacePatchRefusal{status: http.StatusBadRequest, message: "workspace patch refused"})
	fake.clearRecordedRequests()
	cli.write(workspaceRetryConfig(fake, "retry", "16Gi", "10Gi"))

	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil {
		t.Fatal("refused PATCH unexpectedly succeeded")
	}
	if !strings.Contains(output, "workspace patch refused") {
		t.Fatalf("error lacks API message:\n%s", output)
	}
	if strings.Contains(strings.Join(strings.Fields(output), " "), workspaceIdleUpdateHelp) {
		t.Fatalf("PATCH without idleTimeout has idle-timeout paragraph:\n%s", output)
	}
	if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 1 {
		t.Fatalf("PATCH count = %d, want 1", got)
	}
}
