package provider

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func workspaceNetworkConfig(fake *fakeAPI, templateNetwork, workspaceNetwork, options string) string {
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
%s
}
resource "kimchi_workspace" "test" {
  name = "network removal"
  template = {
    id = kimchi_workspace_template.backend.id
%s
  }
%s
}
`, templateNetwork, workspaceNetwork, options)
}

func TestAccWorkspaceCLI_NetworkRemovedWhileRunning(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	network := `  network = { default = "deny", allowed = ["example.com"], denied = [] }`
	config := func(templateNetwork string) string {
		return workspaceNetworkConfig(fake, templateNetwork, "    network = kimchi_workspace_template.backend.network", "  allow_restart = true")
	}
	cli := newWorkspaceCLI(t, config(network))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setWorkspaceStatus("ACTIVE")

	cli.write(config(""))
	fake.clearRecordedRequests()
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	normalized := strings.Join(strings.Fields(plan), " ")
	for _, text := range []string{
		"Warning: Network rules are no longer set",
		"The workspace gets the rules its template has at the time of the apply. If the template has none, the workspace has no internet access.",
		"Warning: Workspace will be restarted",
		"network = {",
		"} -> null",
		`status = "ACTIVE" -> (known after apply)`,
	} {
		if !strings.Contains(normalized, text) {
			t.Errorf("plan lacks %q:\n%s", text, plan)
		}
	}
	if strings.Contains(plan, "Template change only applies to new workspaces") {
		t.Fatalf("network removal produced a creation-only warning:\n%s", plan)
	}
	requireNoWorkspaceWrites(t, fake)

	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	expected := map[string]any{
		"organizationId": "org1", "id": testWorkspaceID, "reboot": true,
		"egressPolicy": map[string]any{"denyByDefault": true, "allowed": []any{}, "denied": []any{}},
	}
	if err := requireExactlyOneWorkspaceWrite(fake.recordedRequests(), "PATCH", expected); err != nil {
		t.Fatal(err)
	}
	if workspace := fake.getWorkspace(testWorkspaceID); workspace.Network == nil || !workspace.Network.DenyByDefault || len(workspace.Network.Allowed) != 0 || len(workspace.Network.Denied) != 0 {
		t.Fatalf("workspace did not get deny-all rules: %#v", workspace.Network)
	}
	if show := cli.mustRun("state", "show", testWorkspaceAddress); strings.Contains(show, "network =") {
		t.Fatalf("state still has template.network instead of null:\n%s", show)
	}
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") || strings.Contains(next, "Network rules are no longer set") {
		t.Fatalf("network removal did not settle quietly:\n%s", next)
	}
}

func TestAccWorkspaceCLI_NetworkRemovalAndPackageChangeWarnSeparately(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(templateBody string) string {
		return workspaceCustomConfig(fake, templateBody, "network and packages", "  allow_restart = true")
	}
	original := config(`  devkit_packages = ["jq"]
  network = { default = "deny", allowed = ["example.com"], denied = [] }`)
	cli := newWorkspaceCLI(t, original)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setWorkspaceStatus("ACTIVE")

	cli.write(config(`  devkit_packages = ["node@22"]`))
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	normalized := strings.Join(strings.Fields(plan), " ")
	for _, text := range []string{
		"Warning: Network rules are no longer set",
		"Warning: Template change only applies to new workspaces",
		"Only new workspaces get this change to devkit_packages.",
	} {
		if !strings.Contains(normalized, text) {
			t.Errorf("plan lacks %q:\n%s", text, plan)
		}
	}
	if strings.Count(plan, "Warning: Template change only applies to new workspaces") != 1 {
		t.Fatalf("plan has duplicate creation-only warnings:\n%s", plan)
	}
}

func TestAccWorkspaceCLI_NetworkRemovedWhileHibernated(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	network := `  network = { default = "allow", allowed = [], denied = ["blocked.example"] }`
	config := func(templateNetwork string) string {
		return workspaceNetworkConfig(fake, templateNetwork, "    network = kimchi_workspace_template.backend.network", "")
	}
	cli := newWorkspaceCLI(t, config(network))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	fake.setWorkspaceStatus("SUSPENDED")
	cli.write(config(""))
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	expected := map[string]any{
		"organizationId": "org1", "id": testWorkspaceID,
		"egressPolicy": map[string]any{"denyByDefault": true, "allowed": []any{}, "denied": []any{}},
	}
	if err := requireExactlyOneWorkspaceWrite(fake.recordedRequests(), "PATCH", expected); err != nil {
		t.Fatal(err)
	}
	if workspace := fake.getWorkspace(testWorkspaceID); workspace.Status != "SUSPENDED" {
		t.Fatalf("hibernated workspace was woken: %s", workspace.Status)
	}
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("network removal did not settle:\n%s", next)
	}
}

func TestAccWorkspaceCLI_NetworkRemovedOnlyFromWorkspacePreservesAllowAllTemplate(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	network := `  network = { default = "allow", allowed = [], denied = [] }`
	config := func(workspaceNetwork string) string {
		return workspaceNetworkConfig(fake, network, workspaceNetwork, "  allow_restart = true")
	}
	cli := newWorkspaceCLI(t, config("    network = kimchi_workspace_template.backend.network"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setWorkspaceStatus("ACTIVE")

	cli.write(config(""))
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	expected := map[string]any{
		"organizationId": "org1", "id": testWorkspaceID, "reboot": true,
		"egressPolicy": map[string]any{"denyByDefault": false, "allowed": []any{}, "denied": []any{}},
	}
	if err := requireExactlyOneWorkspaceWrite(fake.recordedRequests(), "PATCH", expected); err != nil {
		t.Fatal(err)
	}
	workspace := fake.getWorkspace(testWorkspaceID)
	if workspace.Network == nil || workspace.Network.DenyByDefault {
		t.Fatalf("allow-all template became deny: %#v", workspace.Network)
	}
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("network removal did not settle:\n%s", next)
	}
}

func TestAccWorkspaceCLI_UnknownNetworkThatBecomesNullUsesTemplateRules(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(otherName, networkExpression string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  network = { default = "deny", allowed = [], denied = [] }
}
resource "kimchi_workspace_template" "other" {
  name = %q
}
resource "kimchi_workspace" "test" {
  name = "unknown network"
  template = {
    id = kimchi_workspace_template.backend.id
    network = %s
  }
  allow_restart = true
}
`, otherName, networkExpression)
	}
	cli := newWorkspaceCLI(t, config("other", `{ default = "deny", allowed = [], denied = [] }`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setWorkspaceStatus("ACTIVE")

	cli.write(config("renamed", `length(kimchi_workspace_template.other.id) > 0 ? null : { default = "deny", allowed = [], denied = [] }`))
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if strings.Contains(plan, "Network rules are no longer set") {
		t.Fatalf("unknown network produced a removal warning:\n%s", plan)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	expected := map[string]any{
		"organizationId": "org1", "id": testWorkspaceID, "reboot": true,
		"egressPolicy": map[string]any{"denyByDefault": true, "allowed": []any{}, "denied": []any{}},
	}
	if err := requireExactlyOneWorkspaceWrite(fake.recordedRequests(), "PATCH", expected); err != nil {
		t.Fatal(err)
	}
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("newly null network did not settle:\n%s", next)
	}
}

func TestAccWorkspaceCLI_NetworkRemovalTemplateReadFailureStopsBeforeWrites(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name     string
		prepare  func(*fakeAPI)
		expected []string
	}{
		{
			name:     "template gone",
			prepare:  func(fake *fakeAPI) { fake.deleteTemplate("00000000-0000-0000-0000-000000000001") },
			expected: []string{"Cannot update the network rules", "Terraform changed nothing on this workspace", "Set `template.network` explicitly on this workspace", "template.network"},
		},
		{
			name:     "other read error",
			prepare:  func(fake *fakeAPI) { fake.setTemplateReadErrors(400) },
			expected: []string{"Unable to read workspace template", "Terraform could not read the template", "400"},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			network := `  network = { default = "deny", allowed = ["example.com"], denied = [] }`
			config := func(workspaceNetwork string) string {
				return workspaceNetworkConfig(fake, network, workspaceNetwork, "  allow_restart = true")
			}
			cli := newWorkspaceCLI(t, config("    network = kimchi_workspace_template.backend.network"))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

			cli.write(config(""))
			cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
			scenario.prepare(fake)
			fake.clearRecordedRequests()
			output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
			if err == nil {
				t.Fatalf("apply unexpectedly succeeded:\n%s", output)
			}
			normalized := strings.Join(strings.Fields(output), " ")
			for _, expected := range scenario.expected {
				if !strings.Contains(normalized, expected) {
					t.Errorf("error lacks %q:\n%s", expected, output)
				}
			}
			requireNoWorkspaceWrites(t, fake)
		})
	}
}

func TestAccWorkspaceCLI_NoNetworkRulesOnNewWorkspaceSendsNoPatch(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, workspaceNetworkConfig(fake, "", "", ""))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 0 {
		t.Fatalf("creation without rules sent %d PATCHes", got)
	}

	fake.clearRecordedRequests()
	output := cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if !strings.Contains(output, "No changes.") {
		t.Fatalf("workspace without rules produced a change:\n%s", output)
	}
	requireNoWorkspaceWrites(t, fake)
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("workspace without rules has a non-empty plan:\n%s", next)
	}
}
