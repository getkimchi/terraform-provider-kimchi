package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type workspaceCLI struct {
	*testTerraformCLI
	plan string
}

func newWorkspaceCLI(t *testing.T, config string) *workspaceCLI {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test disabled")
	}
	dir := t.TempDir()
	cli := &workspaceCLI{
		testTerraformCLI: newTestTerraformCLI(t, dir),
		plan:             filepath.Join(dir, "saved.tfplan"),
	}
	cli.write(config)
	return cli
}

func (c *workspaceCLI) write(config string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, "main.tf"), []byte(config), 0o600); err != nil {
		c.t.Fatal(err)
	}
}

func twoTemplateWorkspaceConfig(fake *fakeAPI, templateReference, name, lifecycle string) string {
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  description = "one"
  memory = "8Gi"
}
resource "kimchi_workspace_template" "other" {
  name = "other"
  memory = "8Gi"
  depends_on = [kimchi_workspace_template.backend]
}
resource "kimchi_workspace" "test" {
  name = %q
  template = %s
  %s
}
`, name, templateReference, lifecycle)
}

func TestAccWorkspaceCLI_ExplicitReplaceUsesNewTemplate(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	original := twoTemplateWorkspaceConfig(fake, "kimchi_workspace_template.backend", "replace me", "")
	cli := newWorkspaceCLI(t, original)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	cli.write(twoTemplateWorkspaceConfig(fake, "kimchi_workspace_template.other", "replace me", ""))
	fake.clearRecordedRequests()
	cli.mustRun("plan", "-no-color", "-input=false", "-replace="+testWorkspaceAddress, "-out="+cli.plan)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	workspace := fake.getWorkspace(testWorkspaceID2)
	if workspace == nil || workspace.TemplateID != "00000000-0000-0000-0000-000000000002" {
		t.Fatalf("replacement workspace = %#v, want new template", workspace)
	}
	if fake.getWorkspace(testWorkspaceID) != nil && fake.getWorkspace(testWorkspaceID).Status != "ARCHIVED" {
		t.Fatalf("original workspace was not deleted: %#v", fake.getWorkspace(testWorkspaceID))
	}
	requests := fake.recordedRequests()
	if workspacePOSTCount(requests) != 1 || len(workspaceRequests(requests, "DELETE")) != 1 {
		t.Fatalf("replacement requests = %#v", requests)
	}
}

func TestAccWorkspaceCLI_SavedPlanRechecksRestartPermission(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, workspaceIdleConfig(fake, `idle_timeout = "4h"`, ""))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	fake.setWorkspaceStatus("SUSPENDED")
	cli.write(workspaceIdleConfig(fake, `idle_timeout = "8h"`, ""))
	cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
	fake.setWorkspaceStatus("ACTIVE")
	fake.clearRecordedRequests()
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	if err == nil || !strings.Contains(output, "Workspace restart required") || !strings.Contains(output, "allow_restart = true") {
		t.Fatalf("saved plan apply did not repeat restart check: %v\n%s", err, output)
	}
	requests := fake.recordedRequests()
	if len(workspaceRequests(requests, "PATCH")) != 0 || len(workspaceRequests(requests, "PUT")) != 0 {
		t.Fatalf("saved plan sent a write after refusal: %#v", requests)
	}
}

func TestAccWorkspaceCLI_ForbiddenRefreshExplainsAccessDuringPlan(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, testWorkspaceBaseConfig(fake))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setWorkspaceForbidRead(true)

	output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
	if err == nil {
		t.Fatalf("plan with a forbidden workspace refresh succeeded:\n%s", output)
	}
	normalized := strings.Join(strings.Fields(output), " ")
	for _, fragment := range []string{
		"Not allowed to read this workspace",
		"Only the person or service account that created the workspace, or an organization owner, can read it.",
		"The API key belongs to someone else with a lower role, or to another organization.",
		serviceAccountRoleHint,
	} {
		if !strings.Contains(normalized, strings.Join(strings.Fields(fragment), " ")) {
			t.Errorf("plan lacks %q:\n%s", fragment, output)
		}
	}
	if strings.Contains(normalized, "Kimchi API refused the workspace request") {
		t.Fatalf("plan retained the generic 403 message:\n%s", output)
	}
}

func TestAccWorkspaceCLI_InterruptWhileWaitingKeepsTaintedWorkspace(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setWorkspaceStatusScript(repeatedWorkspaceStatus("INITIALIZING", 5000))
	cli := newWorkspaceCLI(t, testWorkspaceBaseConfig(fake))
	cmd := cli.command("apply", "-auto-approve", "-no-color", "-input=false")
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	deadline := time.Now().Add(30 * time.Second)
	for len(workspaceRequests(fake.recordedRequests(), "GET")) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(workspaceRequests(fake.recordedRequests(), "GET")) == 0 {
		_ = cmd.Process.Kill()
		t.Fatal("terraform did not start waiting")
	}
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("interrupted apply unexpectedly succeeded")
		}
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("interrupted apply did not stop promptly")
	}

	normalizedOutput := strings.Join(strings.Fields(output.String()), " ")
	if !strings.Contains(normalizedOutput, "terraform untaint <address>") {
		t.Fatalf("interrupted apply lacks untaint guidance:\n%s", output.String())
	}

	stateBytes, err := os.ReadFile(filepath.Join(cli.dir, "terraform.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	var state struct {
		Resources []struct {
			Type      string `json:"type"`
			Instances []struct {
				Status     string         `json:"status"`
				Attributes map[string]any `json:"attributes"`
			} `json:"instances"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(stateBytes, &state); err != nil {
		t.Fatal(err)
	}
	for _, stateResource := range state.Resources {
		if stateResource.Type != "kimchi_workspace" || len(stateResource.Instances) != 1 {
			continue
		}
		instance := stateResource.Instances[0]
		if instance.Status != "tainted" || instance.Attributes["id"] != testWorkspaceID {
			t.Fatalf("interrupted workspace state = %#v, want tainted %s", instance, testWorkspaceID)
		}
		return
	}
	t.Fatal("interrupted workspace is missing from state")
}
