package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func workspaceCustomConfig(fake *fakeAPI, templateBody, name, options string) string {
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
%s
}
resource "kimchi_workspace" "test" {
  name = %q
  template = kimchi_workspace_template.backend
%s
}
`, templateBody, name, options)
}

func TestAccWorkspace_SeveralChangesOnHibernatedWorkspaceUseOnePutAndOnePatch(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	original := workspaceCustomConfig(fake, `  cpu = "1"
  memory = "8Gi"
  storage = "20Gi"
  network = { default = "deny", allowed = ["a.example"], denied = [] }`, "before", `  idle_timeout = "4h"
  allow_restart = true`)
	changed := workspaceCustomConfig(fake, `  cpu = "2"
  memory = "16Gi"
  storage = "40Gi"
  network = { default = "allow", allowed = [], denied = ["blocked.example"] }`, "after", `  idle_timeout = "8h"
  allow_restart = true`)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: original},
			{
				PreConfig: func() {
					fake.setWorkspaceStatus(testWorkspaceID, "SUSPENDED")
					fake.clearRecordedRequests()
				},
				Config: changed,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testWorkspaceAddress, "status", "SUSPENDED"),
					testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
						if err := requireExactlyOneWorkspaceWrite(requests, "PUT", map[string]any{"description": "after"}); err != nil {
							return err
						}
						expected := map[string]any{
							"organizationId": "org1", "id": testWorkspaceID,
							"cpu": "2", "memory": "16Gi", "pvcSize": "40Gi", "idleTimeout": "28800s",
							"egressPolicy": map[string]any{"denyByDefault": false, "allowed": []any{}, "denied": []any{"blocked.example"}},
						}
						if workspace := fake.getWorkspace(testWorkspaceID); workspace.Status != "SUSPENDED" {
							return fmt.Errorf("hibernated workspace was woken: %s", workspace.Status)
						}
						return requireExactlyOneWorkspaceWrite(requests, "PATCH", expected)
					}),
				),
			},
			{Config: changed, PlanOnly: true, ExpectNonEmptyPlan: false},
		},
	})
}

func TestBuildWorkspacePatchIncludesEmptyDeniedList(t *testing.T) {
	t.Parallel()
	template := types.ObjectValueMust(workspaceTemplateAttrTypes, map[string]attr.Value{
		"id":      types.StringValue("00000000-0000-0000-0000-000000000001"),
		"cpu":     quantityStringNull(),
		"memory":  quantityStringNull(),
		"storage": quantityStringNull(),
		"network": types.ObjectValueMust(networkAttrTypes, map[string]attr.Value{
			"default": types.StringValue("allow"),
			"allowed": types.SetValueMust(types.StringType, []attr.Value{types.StringValue("allowed.example")}),
			"denied":  types.SetNull(types.StringType),
		}),
	})
	update, diags := buildWorkspacePatch(context.Background(), "org1", testWorkspaceID, workspaceModel{Template: template}, workspacePlanChange{network: true}, true)
	if diags.HasError() {
		t.Fatalf("building network patch: %v", diags)
	}
	body, err := json.Marshal(update)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`"denyByDefault":false`, `"allowed":["allowed.example"]`, `"denied":[]`, `"reboot":true`} {
		if !strings.Contains(string(body), fragment) {
			t.Errorf("PATCH body %s lacks %s", body, fragment)
		}
	}
}

func TestAccWorkspaceCLI_SmallerStorageWarnsButOtherChangesProceed(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	original := workspaceCustomConfig(fake, `  memory = "8Gi"
  storage = "20Gi"`, "storage", `  allow_restart = true`)
	cli := newWorkspaceCLI(t, original)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(workspaceCustomConfig(fake, `  memory = "16Gi"
  storage = "10Gi"`, "storage", `  allow_restart = true`))

	plan := cli.mustRun("plan", "-no-color", "-input=false")
	normalizedPlan := strings.Join(strings.Fields(plan), " ")
	for _, warning := range []string{"Warning: Workspace storage cannot shrink", "The workspace keeps its 20Gi", "If this plan replaces the workspace, the new one gets the smaller storage.", "Warning: Workspace will be restarted"} {
		if !strings.Contains(normalizedPlan, warning) {
			t.Errorf("plan lacks %q:\n%s", warning, plan)
		}
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	expected := map[string]any{"organizationId": "org1", "id": testWorkspaceID, "memory": "16Gi", "reboot": true}
	if err := requireExactlyOneWorkspaceWrite(fake.recordedRequests(), "PATCH", expected); err != nil {
		t.Fatal(err)
	}
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("shrunk storage did not settle:\n%s", next)
	}
}

func TestAccWorkspaceCLI_RemovingCPUAndNetworkOnlyWarnsAtTemplate(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	original := workspaceCustomConfig(fake, `  cpu = "2"
  memory = "8Gi"
  network = { default = "deny", allowed = ["a.example"], denied = [] }`, " removals ", "")
	cli := newWorkspaceCLI(t, original)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(workspaceCustomConfig(fake, `  memory = "8Gi"`, " removals ", ""))
	fake.clearRecordedRequests()

	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if got := strings.Count(plan, "Warning: Template change only applies to new workspaces"); got != 1 {
		t.Fatalf("plan has %d template warnings, want 1:\n%s", got, plan)
	}
	if strings.Contains(plan, "kimchi_workspace.test will be updated in-place") || !strings.Contains(plan, "cpu, network") {
		t.Fatalf("removed values caused a workspace change or wrong warning:\n%s", plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	for _, method := range []string{"PUT", "PATCH"} {
		if got := len(workspaceRequests(fake.recordedRequests(), method)); got != 0 {
			t.Fatalf("removal sent %d workspace %s requests", got, method)
		}
	}
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("next plan is not empty:\n%s", next)
	}
}

func TestAccWorkspaceCLI_CreationOnlyTemplateFieldsWarnTogetherWithoutWorkspaceDiff(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	original := workspaceCustomConfig(fake, `  description = "one"
  memory = "8Gi"
  devkit_packages = ["jq"]
  startup_script = "echo one"
  files = { "a.txt" = "one" }
  keep_deleted_for = "1h"`, "creation fields", "")
	cli := newWorkspaceCLI(t, original)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(workspaceCustomConfig(fake, `  description = "one"
  memory = "8Gi"
  devkit_packages = ["node@22"]
  startup_script = "echo two"
  files = { "b.txt" = "two" }
  keep_deleted_for = "2h"`, "creation fields", ""))
	fake.clearRecordedRequests()

	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if got := strings.Count(plan, "Warning: Template change only applies to new workspaces"); got != 1 {
		t.Fatalf("plan has %d template warnings, want 1:\n%s", got, plan)
	}
	for _, name := range []string{"devkit_packages", "startup_script", "files", "keep_deleted_for"} {
		if !strings.Contains(plan, name) {
			t.Errorf("warning does not name %s:\n%s", name, plan)
		}
	}
	if strings.Contains(plan, "kimchi_workspace.test will be updated in-place") {
		t.Fatalf("creation-only fields changed the workspace:\n%s", plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	for _, method := range []string{"PUT", "PATCH"} {
		if got := len(workspaceRequests(fake.recordedRequests(), method)); got != 0 {
			t.Fatalf("creation-only fields sent workspace %s", method)
		}
	}

	cli.write(workspaceCustomConfig(fake, `  description = "two"
  memory = "8Gi"
  devkit_packages = ["node@22"]
  startup_script = "echo two"
  files = { "b.txt" = "two" }
  keep_deleted_for = "2h"`, "creation fields", ""))
	descriptionPlan := cli.mustRun("plan", "-no-color", "-input=false")
	if strings.Contains(descriptionPlan, "Template change only applies to new workspaces") {
		t.Fatalf("description-only edit warned:\n%s", descriptionPlan)
	}
}

func TestAccWorkspaceCLI_ExternalSizeDriftAndFreshAnswerControlPatch(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := followedWorkspaceConfig(fake, "8Gi", true, "drift")
	cli := newWorkspaceCLI(t, config)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	fake.setWorkspaceStatus(testWorkspaceID, "ACTIVE")
	setWorkspace := fake.getWorkspace(testWorkspaceID)
	setWorkspace.Memory = "4Gi"
	fake.setWorkspace(setWorkspace)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	expected := map[string]any{"organizationId": "org1", "id": testWorkspaceID, "memory": "8Gi", "reboot": true}
	if err := requireExactlyOneWorkspaceWrite(fake.recordedRequests(), "PATCH", expected); err != nil {
		t.Fatal(err)
	}

	setWorkspace = fake.getWorkspace(testWorkspaceID)
	setWorkspace.Memory = "4Gi"
	fake.setWorkspace(setWorkspace)
	cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
	setWorkspace = fake.getWorkspace(testWorkspaceID)
	setWorkspace.Memory = "8Gi"
	fake.setWorkspace(setWorkspace)
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 0 {
		t.Fatalf("fresh GET already had the planned size but apply sent %d PATCHes", got)
	}
}

func TestAccWorkspaceCLI_RestartRefusalDoesNotAffectSavedReplacement(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, followedWorkspaceConfig(fake, "8Gi", false, "replace"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setWorkspaceStatus(testWorkspaceID, "ACTIVE")
	cli.write(followedWorkspaceConfig(fake, "16Gi", false, "replace"))
	cli.mustRun("plan", "-no-color", "-input=false", "-replace="+testWorkspaceAddress, "-out="+cli.plan)
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	if workspace := fake.getWorkspace(testWorkspaceID2); workspace == nil || workspace.Memory != "16Gi" {
		t.Fatalf("replacement did not use the new template: %#v", workspace)
	}
	requests := fake.recordedRequests()
	if workspacePOSTCount(requests) != 1 || len(workspaceRequests(requests, "DELETE")) != 1 || len(workspaceRequests(requests, "PATCH")) != 0 {
		t.Fatalf("replacement sent wrong workspace requests: %#v", requests)
	}
}

func TestAccWorkspaceCLI_ReplacementTriggeredByDevkitPackageChange(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(pkg string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  memory = "8Gi"
  devkit_packages = [%q]
}
resource "kimchi_workspace" "test" {
  name = "trigger"
  template = kimchi_workspace_template.backend
  lifecycle { replace_triggered_by = [kimchi_workspace_template.backend.devkit_packages] }
}
`, pkg)
	}
	cli := newWorkspaceCLI(t, config("jq"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(config("node@22"))
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if fake.getWorkspace(testWorkspaceID2) == nil {
		t.Fatal("package-triggered replacement did not create a new workspace")
	}
	requests := fake.recordedRequests()
	if workspacePOSTCount(requests) != 1 || len(workspaceRequests(requests, "DELETE")) != 1 {
		t.Fatalf("replacement trigger requests = %#v", requests)
	}
}

func TestAccWorkspaceCLI_RestartPlanCanBeAppliedAfterExternalHibernation(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, workspaceIdleConfig(fake, `idle_timeout = "4h"`, ""))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(workspaceIdleConfig(fake, `idle_timeout = "8h"`, ""))
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, "Warning: Workspace restart required") {
		t.Fatalf("running plan did not warn: %s", plan)
	}
	fake.setWorkspaceStatus(testWorkspaceID, "SUSPENDED")
	output := cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if strings.Contains(output, "Workspace restart required") {
		t.Fatalf("hibernated apply was refused: %s", output)
	}
}
