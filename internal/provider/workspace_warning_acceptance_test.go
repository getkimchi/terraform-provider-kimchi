package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestAccWorkspace_UpdateWithoutStatusRequiresRestartPermission(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: workspaceIdleConfig(fake, `idle_timeout = "4h"`, "")},
			{
				PreConfig: func() {
					fake.workspaceOptions.omitStatus = true
					fake.clearRecordedRequests()
				},
				Config:      workspaceIdleConfig(fake, `idle_timeout = "8h"`, ""),
				ExpectError: regexp.MustCompile(`Workspace restart required`),
			},
		},
	})
	if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 0 {
		t.Fatalf("missing-status update sent %d PATCHes without restart permission", got)
	}
}

func TestAccWorkspaceCLI_ReplacementWarningsExplainDeletionAndContinuation(t *testing.T) {
	t.Parallel()
	for _, allowRestart := range []bool{false, true} {
		t.Run(fmt.Sprintf("allow_restart_%t", allowRestart), func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			config := func(reference, memory, idle string) string {
				return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  memory = %q
}
resource "kimchi_workspace_template" "other" {
  name = "other"
  memory = "16Gi"
  depends_on = [kimchi_workspace_template.backend]
}
resource "kimchi_workspace" "test" {
  name = "replace warnings"
  template = %s
  idle_timeout = %q
  allow_restart = %t
}
`, memory, reference, idle, allowRestart)
			}
			cli := newWorkspaceCLI(t, config("kimchi_workspace_template.backend", "8Gi", "4h"))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
			cli.write(config("kimchi_workspace_template.other", "8Gi", "8h"))
			output := cli.mustRun("plan", "-no-color", "-input=false", "-replace="+testWorkspaceAddress)
			for _, text := range []string{
				"Warning: Workspace follows a different template",
				"If this plan replaces the workspace, it is rebuilt from the new template and its files are deleted.",
			} {
				if !strings.Contains(strings.Join(strings.Fields(output), " "), text) {
					t.Errorf("replacement plan lacks %q:\n%s", text, output)
				}
			}
			if allowRestart {
				for _, text := range []string{"Warning: Workspace will be restarted", "If this plan replaces the workspace, its files are deleted instead."} {
					if !strings.Contains(strings.Join(strings.Fields(output), " "), text) {
						t.Errorf("replacement plan lacks %q:\n%s", text, output)
					}
				}
			} else {
				for _, text := range []string{
					"Warning: Workspace restart required",
					"Changing template.memory, idle_timeout needs a restart, and this workspace is running. A restart stops running programs and sessions; files in the home directory stay. The apply will stop at this workspace unless you set allow_restart = true or hibernate the workspace first. If this plan replaces the workspace, its files are deleted instead.",
				} {
					if !strings.Contains(strings.Join(strings.Fields(output), " "), text) {
						t.Errorf("replacement plan lacks %q:\n%s", text, output)
					}
				}
			}
		})
	}
}

func TestAccWorkspaceCLI_IdleRestartErrorTargetsWholeResource(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, workspaceIdleConfig(fake, `idle_timeout = "4h"`, ""))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(workspaceIdleConfig(fake, `idle_timeout = "8h"`, ""))
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil || !strings.Contains(output, "Workspace restart required") {
		t.Fatalf("idle change was not refused: %v\n%s", err, output)
	}
	normalizedOutput := strings.Join(strings.Fields(output), " ")
	expected := "Changing idle_timeout needs a restart, and this workspace is running. A restart stops running programs and sessions; files in the home directory stay. Terraform changed nothing on this workspace. Set allow_restart = true, or hibernate the workspace first, then run Terraform again."
	if !strings.Contains(normalizedOutput, expected) {
		t.Fatalf("restart error lacks %q:\n%s", expected, output)
	}
	if strings.Contains(output, "template = kimchi_workspace_template.backend") {
		t.Fatalf("idle-only restart error points at template instead of the whole resource:\n%s", output)
	}
}

func TestAccWorkspaceCLI_RestartPlanWarnsOnce(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, workspaceIdleConfig(fake, `idle_timeout = "4h"`, "allow_restart = true"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(workspaceIdleConfig(fake, `idle_timeout = "8h"`, "allow_restart = true"))
	fake.clearRecordedRequests()
	output := cli.mustRun("plan", "-no-color", "-input=false")
	if got := strings.Count(output, "Warning: Workspace will be restarted"); got != 1 {
		t.Fatalf("restart plan contained %d warnings, want 1:\n%s", got, output)
	}
	normalizedOutput := strings.Join(strings.Fields(output), " ")
	for _, text := range []string{"Running programs and sessions stop", "files in the home directory stay"} {
		if !strings.Contains(normalizedOutput, text) {
			t.Errorf("restart warning does not contain %q:\n%s", text, output)
		}
	}
	requests := fake.recordedRequests()
	if len(workspaceRequests(requests, "PATCH")) != 0 || len(workspaceRequests(requests, "PUT")) != 0 {
		t.Fatalf("warning-only plan sent a write: %#v", requests)
	}
	if strings.Contains(output, "secret-reference-marker") || strings.Contains(output, "test-key") {
		t.Fatalf("plan output exposed credentials or secret references:\n%s", output)
	}
}

func TestAccWorkspaceCLI_IgnoreChangesSuppressesTemplateWarning(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, twoTemplateWorkspaceConfig(fake, "kimchi_workspace_template.backend", "ignored", `lifecycle { ignore_changes = [template] }`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(twoTemplateWorkspaceConfig(fake, "kimchi_workspace_template.other", "ignored", `lifecycle { ignore_changes = [template] }`))
	output := cli.mustRun("plan", "-no-color", "-input=false")
	if strings.Contains(output, "Workspace follows a different template") {
		t.Fatalf("ignore_changes did not suppress warning:\n%s", output)
	}
	if !strings.Contains(output, "No changes.") {
		t.Fatalf("ignore_changes plan was not empty:\n%s", output)
	}
}
