package provider

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func terminatedWorkspaceConfig(fake *fakeAPI, memory, name string) string {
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

func TestAccWorkspaceCLI_TerminatedWorkspaceWarnsWithoutPlanningChange(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := terminatedWorkspaceConfig(fake, "8Gi", "ended")
	cli := newWorkspaceCLI(t, config)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	fake.setWorkspaceStatus("TERMINATED")
	for i := 0; i < 2; i++ {
		plan := cli.mustRun("plan", "-no-color", "-input=false")
		normalized := strings.Join(strings.Fields(plan), " ")
		for _, text := range []string{
			"Warning: Workspace has ended",
			"TERMINATED: it has ended and cannot be resumed.",
			"terraform apply -replace=<address>",
			"This deletes the old workspace with its files, archiving it first unless delete_permanently is true",
			"No changes.",
		} {
			if !strings.Contains(normalized, text) {
				t.Errorf("plan %d lacks %q:\n%s", i+1, text, plan)
			}
		}
		if strings.Contains(plan, "Workspace restart required") {
			t.Fatalf("terminated workspace has a restart warning:\n%s", plan)
		}
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	show := cli.mustRun("state", "show", testWorkspaceAddress)
	if !strings.Contains(strings.Join(strings.Fields(show), " "), `status = "TERMINATED"`) {
		t.Fatalf("state lost TERMINATED:\n%s", show)
	}

	fake.setWorkspaceStatus("ACTIVE")
	next := cli.mustRun("plan", "-no-color", "-input=false")
	if strings.Contains(next, "Workspace has ended") || !strings.Contains(next, "No changes.") {
		t.Fatalf("recovered workspace still warns or plans changes:\n%s", next)
	}
}

func TestAccWorkspaceCLI_TerminatedWorkspaceWithUnknownTemplateStillWarns(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(memory string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  memory = %q
}
resource "terraform_data" "selection" {
  input = {
    id = kimchi_workspace_template.backend.id
    memory = kimchi_workspace_template.backend.memory
  }
}
resource "kimchi_workspace" "test" {
  name = "ended with unknown template"
  template = terraform_data.selection.output
}
`, memory)
	}
	cli := newWorkspaceCLI(t, config("8Gi"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	fake.setWorkspaceStatus("TERMINATED")
	cli.write(config("16Gi"))
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	for _, warning := range []string{"Warning: Workspace template is not known yet", "Warning: Workspace has ended"} {
		if !strings.Contains(plan, warning) {
			t.Errorf("plan lacks %q:\n%s", warning, plan)
		}
	}
}

func TestAccWorkspaceCLI_TerminatedWorkspacePatchKeepsChangeInState(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(memory, name string) string {
		return terminatedWorkspaceConfig(fake, memory, name)
	}
	cli := newWorkspaceCLI(t, config("8Gi", "ended"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	fake.setWorkspaceStatusScript(repeatedWorkspaceStatus("TERMINATED", 10))
	cli.write(config("16Gi", "renamed"))
	fake.clearRecordedRequests()
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil || !strings.Contains(output, "Workspace did not become ready") || !strings.Contains(output, "status is TERMINATED") {
		t.Fatalf("terminated workspace did not report its wait error: %v\n%s", err, output)
	}
	requests := fake.recordedRequests()
	if err := requireExactlyOneWorkspaceWrite(requests, "PUT", map[string]any{"description": "renamed"}); err != nil {
		t.Fatal(err)
	}
	if err := requireExactlyOneWorkspaceWrite(requests, "PATCH", map[string]any{"organizationId": "org1", "id": testWorkspaceID, "memory": "16Gi", "reboot": true}); err != nil {
		t.Fatal(err)
	}

	nextPlan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(nextPlan, "No changes.") {
		t.Fatalf("accepted change was not preserved in state:\n%s", nextPlan)
	}
	show := cli.mustRun("state", "show", testWorkspaceAddress)
	normalized := strings.Join(strings.Fields(show), " ")
	for _, text := range []string{`name = "renamed"`, `memory = "16Gi"`} {
		if !strings.Contains(normalized, text) {
			t.Errorf("state lacks %q after the accepted PATCH:\n%s", text, show)
		}
	}
}

func TestAccWorkspaceCLI_TerminatedWorkspaceRenameOnlyWorks(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(name string) string {
		return terminatedWorkspaceConfig(fake, "8Gi", name)
	}
	cli := newWorkspaceCLI(t, config("before"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	fake.setWorkspaceStatus("TERMINATED")
	cli.write(config("after"))
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if err := requireExactlyOneWorkspaceWrite(fake.recordedRequests(), "PUT", map[string]any{"description": "after"}); err != nil {
		t.Fatal(err)
	}
	if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 0 {
		t.Fatalf("terminated workspace was patched %d times", got)
	}
	workspace := fake.getWorkspace(testWorkspaceID)
	if workspace.Status != "TERMINATED" || workspace.Name != "after" {
		t.Fatalf("renamed terminated workspace = %#v", workspace)
	}
	if show := cli.mustRun("state", "show", testWorkspaceAddress); !strings.Contains(strings.Join(strings.Fields(show), " "), `status = "TERMINATED"`) {
		t.Fatalf("state lost TERMINATED after rename:\n%s", show)
	}
}

func TestAccWorkspaceCLI_TerminatedWorkspaceCanBeReplaced(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, terminatedWorkspaceConfig(fake, "8Gi", "ended"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	fake.setWorkspaceStatus("TERMINATED")
	fake.clearRecordedRequests()
	cli.mustRun("plan", "-no-color", "-input=false", "-replace="+testWorkspaceAddress, "-out="+cli.plan)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	requests := fake.recordedRequests()
	if workspacePOSTCount(requests) != 1 || len(workspaceRequests(requests, "DELETE")) != 1 {
		t.Fatalf("replacement requests = %#v", requests)
	}
	if fake.getWorkspace(testWorkspaceID2) == nil {
		t.Fatal("terminated workspace was not replaced")
	}
	if old := fake.getWorkspace(testWorkspaceID); old == nil || old.Status != "ARCHIVED" {
		t.Fatalf("old workspace was not archived before replacement: %#v", old)
	}
}

func TestAccWorkspaceCLI_TerminatedWorkspaceCanBeDestroyed(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, terminatedWorkspaceConfig(fake, "8Gi", "ended"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	fake.setWorkspaceStatus("TERMINATED")
	fake.clearRecordedRequests()
	cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
	if got := len(workspaceRequests(fake.recordedRequests(), "DELETE")); got != 1 {
		t.Fatalf("DELETE count = %d, want 1", got)
	}
	if workspace := fake.getWorkspace(testWorkspaceID); workspace == nil || workspace.Status != "ARCHIVED" {
		t.Fatalf("terminated workspace was not archived: %#v", workspace)
	}
}
