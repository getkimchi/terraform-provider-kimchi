package provider

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func workspaceIDOnlyConfig(fake *fakeAPI) string {
	return testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace" "test" {
  name = "external template"
  template = { id = "00000000-0000-0000-0000-000000000099" }
}
`
}

func TestAccWorkspace_CreateTemplateReadErrorsDoNotUseCreateMessages(t *testing.T) {
	for _, scenario := range []struct {
		status  int
		message string
	}{
		{status: 401, message: `(?s)Kimchi API key was not accepted.*The API key was not accepted by the Kimchi API`},
		{status: 403, message: `(?s)Unable to read workspace template.*403`},
		{status: 429, message: `(?s)Unable to read workspace template.*429`},
		{status: 503, message: `(?s)Unable to read workspace template.*503`},
	} {
		t.Run(fmt.Sprint(scenario.status), func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.setTemplate(&fakeTemplate{ID: "00000000-0000-0000-0000-000000000099", Name: "external"})
			fake.templateReadErrors = []int{scenario.status, scenario.status, scenario.status, scenario.status, scenario.status}
			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{{
					Config:      workspaceIDOnlyConfig(fake),
					ExpectError: regexp.MustCompile(scenario.message),
				}},
			})
			if got := workspacePOSTCount(fake.recordedRequests()); got != 0 {
				t.Fatalf("failed template read caused %d workspace POSTs", got)
			}
		})
	}
}

func TestAccWorkspace_CreateWithoutIDOrBodyWarnsWorkspaceMayExist(t *testing.T) {
	for _, response := range []string{"missing_id", "empty"} {
		t.Run(response, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.workspaceOptions.createResponse = response
			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{{
					Config:      testWorkspaceBaseConfig(fake),
					ExpectError: regexp.MustCompile(`(?s)Workspace may have been created.*backend dev.*console\s+before applying again.*delete it there or import it`),
				}},
			})
			if got := workspacePOSTCount(fake.recordedRequests()); got != 1 {
				t.Fatalf("POST count = %d, want exactly 1", got)
			}
		})
	}
}

func TestAccWorkspace_MissingURIBecomesNullInFinalState(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.workspaceOptions.omitURI = true
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{{
			Config: testWorkspaceBaseConfig(fake),
			Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(testWorkspaceAddress, "status", "ACTIVE"),
				resource.TestCheckNoResourceAttr(testWorkspaceAddress, "uri"),
			),
		}},
	})
}

func TestAccWorkspace_CreateReportsSizeAndNetworkMismatchesTogether(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  memory = "8Gi"
  network = { default = "deny", allowed = ["example.com"], denied = [] }
}
resource "kimchi_workspace" "test" {
  name = "multiple mismatches"
  template = merge(kimchi_workspace_template.backend, {
    memory = "32Gi"
    network = { default = "allow", allowed = [], denied = [] }
  })
}
`
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{{
			Config:      config,
			ExpectError: regexp.MustCompile(`(?s)requested memory is "32Gi".*requested network rules.*default = "allow"`),
		}},
	})
	if got := workspacePOSTCount(fake.recordedRequests()); got != 0 {
		t.Fatalf("multiple mismatches caused %d workspace POSTs", got)
	}
}

func TestAccWorkspace_CreateCanonicalTemplateValuesAndEmptyPlan(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := workspaceCustomConfig(fake, `  cpu = "4000m"
  memory = "8192Mi"
  storage = "20480Mi"
  network = { default = "deny", allowed = ["example.com"], denied = [] }`, " canonical ", `  idle_timeout = "4h"`)

	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testWorkspaceAddress, "template.cpu", "4000m"),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "template.memory", "8192Mi"),
					resource.TestCheckResourceAttr(testWorkspaceAddress, "template.storage", "20480Mi"),
					testCheckWorkspaceRequests(fake, func(requests []fakeRecordedRequest) error {
						expected := map[string]any{"description": " canonical ", "templateId": "00000000-0000-0000-0000-000000000001", "idleTimeout": "14400s"}
						return requireExactlyOneWorkspaceWrite(requests, "POST", expected)
					}),
				),
			},
			{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
		},
	})
}

func TestAccWorkspace_CreateRejectsValuesDifferentFromTemplate(t *testing.T) {
	t.Parallel()
	for _, scenario := range []struct {
		name     string
		merge    string
		expected string
	}{
		{name: "memory", merge: `{ memory = "32Gi" }`, expected: `(?s)requested memory is "32Gi".*template has "8Gi".*template = kimchi_workspace_template.NAME`},
		{name: "network", merge: `{ network = { default = "allow", allowed = [], denied = [] } }`, expected: `(?s)requested network rules.*default = "allow".*template's rules.*default = "deny"`},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			config := testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  memory = "8Gi"
  network = { default = "deny", allowed = ["example.com"], denied = [] }
}
resource "kimchi_workspace" "test" {
  name = "mismatch"
  template = merge(kimchi_workspace_template.backend, %s)
}
`, scenario.merge)
			resource.ParallelTest(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps:                    []resource.TestStep{{Config: config, ExpectError: regexp.MustCompile(scenario.expected)}},
			})
			if got := workspacePOSTCount(fake.recordedRequests()); got != 0 {
				t.Fatalf("mismatched template caused %d workspace POSTs", got)
			}
		})
	}
}

func TestAccWorkspace_CreateFromIDOnlyUsesDefaultsAndStaysUnmanaged(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplate(&fakeTemplate{ID: "00000000-0000-0000-0000-000000000099", Name: "external"})
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace" "test" {
  name = "external template"
  template = { id = "00000000-0000-0000-0000-000000000099" }
}
`
	resource.ParallelTest(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: config, Check: resource.ComposeTestCheckFunc(
				resource.TestCheckResourceAttr(testWorkspaceAddress, "template.cpu", "2"),
				resource.TestCheckResourceAttr(testWorkspaceAddress, "template.memory", "4Gi"),
				resource.TestCheckResourceAttr(testWorkspaceAddress, "template.storage", "10Gi"),
				resource.TestCheckNoResourceAttr(testWorkspaceAddress, "template.network"),
			)},
			{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
		},
	})
}

func TestAccWorkspaceCLI_CreateFromForEachTemplate(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "templates" {
  for_each = { a = "8Gi", b = "16Gi" }
  name = each.key
  memory = each.value
}
resource "kimchi_workspace" "test" {
  name = "for_each"
  template = kimchi_workspace_template.templates["a"]
}
`
	cli := newWorkspaceCLI(t, config)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("for_each-backed template did not settle:\n%s", next)
	}
}

func TestAccWorkspaceCLI_CreateFromModuleOutputObject(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfig(fake.server.URL) + `
module "backend" { source = "./child" }
resource "kimchi_workspace" "test" {
  name = "module object"
  template = module.backend.template
}
`
	cli := newWorkspaceCLI(t, config)
	child := filepath.Join(cli.dir, "child")
	if err := os.Mkdir(child, 0o700); err != nil {
		t.Fatal(err)
	}
	childConfig := `
terraform {
  required_providers {
    kimchi = { source = "getkimchi/kimchi" }
  }
}
resource "kimchi_workspace_template" "backend" {
  name = "module-backend"
  memory = "8Gi"
}
output "template" { value = kimchi_workspace_template.backend }
`
	if err := os.WriteFile(filepath.Join(child, "main.tf"), []byte(childConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	cli.mustRun("init", "-backend=false", "-no-color", "-input=false")
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("module-backed template did not settle:\n%s", next)
	}
}

func TestAccWorkspaceCLI_AnotherTemplateIsFollowedWithoutReplacingWorkspace(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(reference, otherName string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "backend" {
  name = "backend"
  memory = "8Gi"
}
resource "kimchi_workspace_template" "other" {
  name = %q
  memory = "16Gi"
  depends_on = [kimchi_workspace_template.backend]
}
resource "kimchi_workspace" "test" {
  name = "follow"
  template = %s
  allow_restart = true
}
`, otherName, reference)
	}
	cli := newWorkspaceCLI(t, config("kimchi_workspace_template.backend", "other"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.clearRecordedRequests()

	cli.write(config("kimchi_workspace_template.other", "other"))
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if got := strings.Count(plan, "Warning: Workspace follows a different template"); got != 1 {
		t.Fatalf("selection plan has %d warnings, want 1:\n%s", got, plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := len(workspaceRequests(fake.recordedRequests(), "PATCH")); got != 1 {
		t.Fatalf("different-sized template PATCH count = %d, want 1", got)
	}
	if !strings.Contains(cli.mustRun("show", "-no-color"), "00000000-0000-0000-0000-000000000002") {
		t.Fatal("state did not take the selected template ID")
	}

	cli.write(config("kimchi_workspace_template.other", "renamed"))
	plan = cli.mustRun("plan", "-no-color", "-input=false")
	if got := strings.Count(plan, "Warning: Workspace follows a different template"); got != 1 {
		t.Fatalf("rename plan has %d warnings, want 1:\n%s", got, plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if !strings.Contains(cli.mustRun("show", "-no-color"), "00000000-0000-0000-0000-000000000003") {
		t.Fatal("state did not take the renamed template's new ID")
	}

	fake.deleteTemplate("00000000-0000-0000-0000-000000000003")
	plan = cli.mustRun("plan", "-no-color", "-input=false")
	if got := strings.Count(plan, "Warning: Workspace follows a different template"); got != 1 {
		t.Fatalf("recreated-template plan has %d warnings, want 1:\n%s", got, plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if !strings.Contains(cli.mustRun("show", "-no-color"), "00000000-0000-0000-0000-000000000004") {
		t.Fatal("state did not take the recreated template's new ID")
	}
	requests := fake.recordedRequests()
	if workspacePOSTCount(requests) != 0 || len(workspaceRequests(requests, "DELETE")) != 0 || len(workspaceRequests(requests, "PUT")) != 0 {
		t.Fatalf("workspace was not kept in place: %#v", requests)
	}
	if got := len(workspaceRequests(requests, "PATCH")); got != 1 {
		t.Fatalf("same-sized rename/recreation sent extra PATCHes; total = %d, want 1", got)
	}
	workspace := fake.getWorkspace(testWorkspaceID)
	if workspace == nil || workspace.TemplateID != "00000000-0000-0000-0000-000000000001" {
		t.Fatalf("fake no longer returns the creation-time template: %#v", workspace)
	}
	next := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(next, "No changes.") || strings.Contains(next, "Workspace follows a different template") {
		t.Fatalf("next plan not empty and quiet:\n%s", next)
	}
}

func TestAccWorkspaceCLI_IgnoreStorageSuppressesShrinkWarning(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(storage string) string {
		return workspaceCustomConfig(fake, fmt.Sprintf("  memory = \"8Gi\"\n  storage = %q", storage), "ignored storage", "  lifecycle { ignore_changes = [template.storage] }")
	}
	cli := newWorkspaceCLI(t, config("20Gi"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(config("10Gi"))
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if strings.Contains(plan, "kimchi_workspace.test will be updated in-place") || strings.Contains(plan, "Workspace storage cannot shrink") {
		t.Fatalf("ignore_changes did not hide the workspace storage diff and warning:\n%s", plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	for _, method := range []string{"PUT", "PATCH"} {
		if got := len(workspaceRequests(fake.recordedRequests(), method)); got != 0 {
			t.Fatalf("ignored storage sent a workspace %s request", method)
		}
	}
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("ignored storage did not settle after the template update:\n%s", next)
	}
}

func TestAccWorkspaceCLI_ImportWithNetworkWritesOnlyRulesThenSettles(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplate(&fakeTemplate{ID: "00000000-0000-0000-0000-000000000001", Name: "backend", CPU: "2", Memory: "8Gi", Storage: "10Gi", Network: &fakeNetwork{DenyByDefault: true, Allowed: []string{"example.com"}}})
	fake.setWorkspace(&fakeWorkspace{ID: testWorkspaceID, Name: "import network", TemplateID: "00000000-0000-0000-0000-000000000001", CPU: "2", Memory: "8Gi", Storage: "10Gi", Status: "ACTIVE", URI: "wss://quiet-otter.example.test"})
	config := workspaceCustomConfig(fake, `  memory = "8Gi"
  network = { default = "deny", allowed = ["example.com"], denied = [] }`, "import network", "  allow_restart = true")
	cli := newWorkspaceCLI(t, config)
	cli.mustRun("import", "-no-color", "-input=false", "kimchi_workspace_template.backend", "00000000-0000-0000-0000-000000000001")
	cli.mustRun("import", "-no-color", "-input=false", testWorkspaceAddress, testWorkspaceID)
	fake.clearRecordedRequests()
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, "kimchi_workspace.test will be updated in-place") || !strings.Contains(plan, "+ network") {
		t.Fatalf("import did not plan only the network rules:\n%s", plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	expected := map[string]any{"organizationId": "org1", "id": testWorkspaceID, "reboot": true, "egressPolicy": map[string]any{"denyByDefault": true, "allowed": []any{"example.com"}, "denied": []any{}}}
	if err := requireExactlyOneWorkspaceWrite(fake.recordedRequests(), "PATCH", expected); err != nil {
		t.Fatal(err)
	}
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("imported workspace did not settle:\n%s", next)
	}
}
