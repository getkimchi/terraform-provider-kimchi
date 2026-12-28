package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func followedWorkspaceConfig(fake *fakeAPI, memory string, allowRestart bool, name string) string {
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  cpu = "4000m"
  memory = %q
  devkit_packages = ["jq"]
}

resource "kimchi_workspace" "test" {
  name = %q
  template = kimchi_workspace_template.backend
  idle_timeout = "4h"
  allow_restart = %t
}
`, memory, name, allowRestart)
}

func templateUpdateRequests(requests []fakeRecordedRequest) []fakeRecordedRequest {
	var result []fakeRecordedRequest
	for _, request := range requests {
		if request.Method == "PATCH" && strings.Contains(request.Path, "/workspace-templates/") {
			result = append(result, request)
		}
	}
	return result
}

func requireNoWorkspaceWrites(t *testing.T, fake *fakeAPI) {
	t.Helper()
	for _, method := range []string{"POST", "PUT", "PATCH"} {
		if requests := workspaceRequests(fake.recordedRequests(), method); len(requests) != 0 {
			t.Fatalf("unexpected workspace %s requests: %#v", method, requests)
		}
	}
}

func TestAccWorkspaceCLI_TemplateMemoryChangeUpdatesBothAndWaitsForRestart(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, followedWorkspaceConfig(fake, "8192Mi", true, "backend dev"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setWorkspaceStatus("ACTIVE")

	cli.write(followedWorkspaceConfig(fake, "16Gi", true, "backend dev"))
	fake.clearRecordedRequests()
	plan := cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
	t.Logf("workspace update plan:\n%s", plan)
	if got := strings.Count(plan, "Warning: Workspace will be restarted"); got != 1 {
		t.Fatalf("plan has %d restart warnings, want 1:\n%s", got, plan)
	}
	if strings.Contains(plan, "Template change only applies to new workspaces") {
		t.Fatalf("memory-only edit produced a creation-only warning:\n%s", plan)
	}
	normalizedPlan := strings.Join(strings.Fields(plan), " ")
	for _, fragment := range []string{"kimchi_workspace_template.backend will be updated in-place", "kimchi_workspace.test will be updated in-place", "~ memory", `~ status = "ACTIVE" -> (known after apply)`} {
		if !strings.Contains(normalizedPlan, fragment) {
			t.Errorf("plan lacks %q:\n%s", fragment, plan)
		}
	}
	requireNoWorkspaceWrites(t, fake)

	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	requests := fake.recordedRequests()
	if got := len(templateUpdateRequests(requests)); got != 1 {
		t.Fatalf("template update count = %d, want 1", got)
	}
	expected := map[string]any{"organizationId": "org1", "id": testWorkspaceID, "memory": "16Gi", "reboot": true}
	if err := requireExactlyOneWorkspaceWrite(requests, "PATCH", expected); err != nil {
		t.Fatal(err)
	}
	if got := len(workspaceRequests(requests, "GET")); got < 8 {
		t.Fatalf("restart polling made %d GETs, want restart transition plus two ready answers", got)
	}
	workspace := fake.getWorkspace(testWorkspaceID)
	if workspace == nil || workspace.TemplateID != "00000000-0000-0000-0000-000000000001" || workspace.Memory != "16Gi" {
		t.Fatalf("updated workspace = %#v", workspace)
	}
	if got := workspacePOSTCount(requests); got != 0 {
		t.Fatalf("workspace was replaced with %d POSTs", got)
	}

	fake.clearRecordedRequests()
	nextPlan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(nextPlan, "No changes.") || strings.Contains(nextPlan, "Workspace will be restarted") {
		t.Fatalf("next plan not empty and quiet:\n%s", nextPlan)
	}
}

func TestAccWorkspaceCLI_PartiallyUnknownNetworkRulesReplanConsistently(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(hosts string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "terraform_data" "hosts" {
  input = %s
}
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  network = {
    default = "deny"
    allowed = terraform_data.hosts.output
    denied = []
  }
}
resource "kimchi_workspace" "test" {
  name = "partly unknown network"
  template = kimchi_workspace_template.backend
  allow_restart = true
}
`, hosts)
	}
	cli := newWorkspaceCLI(t, config("[]"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	cli.write(config(`["example.com"]`))
	fake.clearRecordedRequests()
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err != nil {
		t.Fatalf("apply with newly known network rules failed: %v\n%s", err, output)
	}
	expected := map[string]any{
		"organizationId": "org1", "id": testWorkspaceID, "reboot": true,
		"egressPolicy": map[string]any{"denyByDefault": true, "allowed": []any{"example.com"}, "denied": []any{}},
	}
	if err := requireExactlyOneWorkspaceWrite(fake.recordedRequests(), "PATCH", expected); err != nil {
		t.Fatal(err)
	}
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("newly known network rules did not settle:\n%s", next)
	}
}

func TestAccWorkspaceCLI_RestartNeverObservedSucceedsWithWarning(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, followedWorkspaceConfig(fake, "8Gi", true, "backend dev"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(followedWorkspaceConfig(fake, "16Gi", true, "backend dev"))
	fake.setWorkspaceRestartVisibility(testWorkspaceID, -1)

	output := cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := strings.Count(output, "Warning: Workspace restart was not observed"); got != 1 {
		t.Fatalf("apply has %d restart fallback warnings, want 1:\n%s", got, output)
	}
	if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 1 {
		t.Fatalf("PATCH count = %d, want 1", got)
	}
}

func TestAccWorkspaceCLI_RestartRefusedAtApplyBeforeRenameOrPatch(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, followedWorkspaceConfig(fake, "8Gi", false, "before"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setWorkspaceStatus("ACTIVE")
	cli.write(followedWorkspaceConfig(fake, "16Gi", false, "after"))

	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if got := strings.Count(plan, "Warning: Workspace restart required"); got != 1 {
		t.Fatalf("plan has %d refusal warnings, want 1:\n%s", got, plan)
	}
	fake.clearRecordedRequests()
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil || !strings.Contains(output, "Terraform changed nothing on this workspace") || !strings.Contains(output, "allow_restart = true") {
		t.Fatalf("apply did not refuse in place: %v\n%s", err, output)
	}
	if got := len(templateUpdateRequests(fake.recordedRequests())); got != 1 {
		t.Fatalf("template update count = %d, want 1", got)
	}
	requireNoWorkspaceWrites(t, fake)

	nextPlan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(nextPlan, "kimchi_workspace.test will be updated in-place") {
		t.Fatalf("refused change did not remain planned:\n%s", nextPlan)
	}
	cli.write(followedWorkspaceConfig(fake, "16Gi", true, "after"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	var patch map[string]any
	requests := workspaceRequests(fake.recordedRequests(), "PATCH")
	if len(requests) != 1 {
		t.Fatalf("successful retry PATCH count = %d, want 1", len(requests))
	}
	if err := json.Unmarshal(requests[0].Body, &patch); err != nil {
		t.Fatal(err)
	}
	if patch["memory"] != "16Gi" || patch["reboot"] != true {
		t.Fatalf("retry PATCH = %#v", patch)
	}
}
