package provider

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestAccWorkspaceCLI_WholeUnknownTemplatePlansUnknownStatusAndApplies(t *testing.T) {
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
  name = "unknown template"
  template = terraform_data.selection.output
  allow_restart = true
}
`, memory)
	}
	cli := newWorkspaceCLI(t, config("8Gi"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	cli.write(config("16Gi"))
	fake.clearRecordedRequests()
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err != nil {
		t.Fatalf("apply with an unknown template failed: %v\n%s", err, output)
	}
	normalizedOutput := strings.Join(strings.Fields(output), " ")
	for _, text := range []string{
		"Warning: Workspace template is not known yet",
		"The template is only known during the apply. If it is a different one, the workspace follows its size and network rules from then on, but keeps the packages, startup script and files it was created with. " + workspaceReplacementHelp,
	} {
		if !strings.Contains(normalizedOutput, text) {
			t.Errorf("whole-unknown template warning lacks %q:\n%s", text, output)
		}
	}
	expected := map[string]any{"organizationId": "org1", "id": testWorkspaceID, "memory": "16Gi", "reboot": true}
	if err := requireExactlyOneWorkspaceWrite(fake.recordedRequests(), "PATCH", expected); err != nil {
		t.Fatal(err)
	}
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("unknown-template update did not settle:\n%s", next)
	}
}

func TestWorkspaceAPIChangesSkipsUnmanagedUnknownAndFreshLargerStorage(t *testing.T) {
	t.Parallel()
	template := types.ObjectValueMust(workspaceTemplateAttrTypes, map[string]attr.Value{
		"id":      types.StringValue("00000000-0000-0000-0000-000000000001"),
		"cpu":     quantityStringNull(),
		"memory":  quantityStringValue("4Gi"),
		"storage": quantityStringValue("10Gi"),
		"network": types.ObjectUnknown(networkAttrTypes),
	})
	plan := workspaceModel{Template: template}
	state := workspaceModel{Template: template}
	current := &kimchiapi.Workspace{Spec: &kimchiapi.WorkspaceSpec{Resources: &kimchiapi.WorkspaceResources{
		Cpu: stringPointer("2"), Memory: stringPointer("4Gi"), PvcSize: stringPointer("20Gi"),
	}}}
	changes := workspaceAPIChanges(context.Background(), plan, state, current)
	if changes.cpu {
		t.Error("null planned CPU counts as a change")
	}
	if changes.network {
		t.Error("unknown planned network counts as a change")
	}
	if changes.storage {
		t.Error("storage already larger in the fresh answer counts as a shrinking update")
	}
}

func TestNormalizeWorkspaceTemplateUsesSemanticValuesAndPlannedNulls(t *testing.T) {
	t.Parallel()
	network := types.ObjectValueMust(networkAttrTypes, map[string]attr.Value{
		"default": types.StringValue("deny"),
		"allowed": types.SetValueMust(types.StringType, []attr.Value{}),
		"denied":  types.SetNull(types.StringType),
	})
	makeObject := func(cpu, memory attr.Value, storage quantityValue) types.Object {
		return types.ObjectValueMust(workspaceTemplateAttrTypes, map[string]attr.Value{
			"id": types.StringValue("00000000-0000-0000-0000-000000000001"), "cpu": cpu,
			"memory": memory, "storage": storage, "network": network,
		})
	}
	state := makeObject(quantityStringValue("2"), quantityStringValue("8Gi"), quantityStringValue("20Gi"))
	planned := makeObject(
		quantityStringValue("2000m"),
		quantityStringValue("8192Mi"),
		quantityValue{StringValue: basetypes.NewStringUnknown()},
	)
	configured := makeObject(quantityStringValue("2000m"), quantityStringValue("8192Mi"), quantityStringNull())

	normalized := normalizeWorkspaceTemplate(context.Background(), planned, configured, state)
	values, known := workspaceTemplateFromObject(normalized)
	if !known {
		t.Fatal("normalized template is not known")
	}
	if got := values.CPU.ValueString(); got != "2" {
		t.Errorf("cpu = %q, want state spelling", got)
	}
	if got := values.Memory.ValueString(); got != "8Gi" {
		t.Errorf("memory = %q, want state spelling", got)
	}
	if got := values.Storage.ValueString(); got != "20Gi" {
		t.Errorf("unmanaged storage = %q, want retained state", got)
	}
}

func TestWorkspaceNetworkRemovalIsNotNormalizedBackToState(t *testing.T) {
	t.Parallel()
	network := types.ObjectValueMust(networkAttrTypes, map[string]attr.Value{
		"default": types.StringValue("deny"),
		"allowed": types.SetValueMust(types.StringType, []attr.Value{types.StringValue("example.com")}),
		"denied":  types.SetValueMust(types.StringType, []attr.Value{}),
	})
	values := workspaceTemplateValues{
		ID:      types.StringValue("00000000-0000-0000-0000-000000000001"),
		CPU:     quantityStringNull(),
		Memory:  quantityStringNull(),
		Storage: quantityStringNull(),
		Network: network,
	}
	state := workspaceModel{Template: values.object()}
	values.Network = types.ObjectNull(networkAttrTypes)
	plan := workspaceModel{Template: values.object()}

	normalized := normalizeWorkspaceTemplate(context.Background(), plan.Template, plan.Template, state.Template)
	plan.Template = normalized
	if !workspaceNetworkRemoval(plan, state) {
		t.Fatal("planned null network was retained from state")
	}
	if changes := workspaceAPIChanges(context.Background(), plan, state, &kimchiapi.Workspace{}); !changes.network {
		t.Fatal("network removal does not require a PATCH")
	}
}

func TestTemplateNetworkPolicy(t *testing.T) {
	t.Parallel()
	if policy := templateNetworkPolicy(&kimchiapi.WorkspaceTemplate{}); policy.DenyByDefault == nil || !*policy.DenyByDefault {
		t.Fatalf("missing template rules = %#v, want deny by default", policy)
	}
	allow := false
	policy := templateNetworkPolicy(&kimchiapi.WorkspaceTemplate{Spec: &kimchiapi.TemplateSpec{EgressPolicy: &kimchiapi.EgressPolicy{DenyByDefault: &allow}}})
	if policy.DenyByDefault == nil || *policy.DenyByDefault {
		t.Fatalf("allow-all template rules = %#v", policy)
	}
}

func TestWorkspaceNetworkEqualTreatsMissingAndEmptyListsAsEqual(t *testing.T) {
	t.Parallel()
	missing := types.ObjectValueMust(networkAttrTypes, map[string]attr.Value{
		"default": types.StringValue("deny"), "allowed": types.SetNull(types.StringType), "denied": types.SetNull(types.StringType),
	})
	empty := types.ObjectValueMust(networkAttrTypes, map[string]attr.Value{
		"default": types.StringValue("deny"), "allowed": types.SetValueMust(types.StringType, []attr.Value{}), "denied": types.SetValueMust(types.StringType, []attr.Value{}),
	})
	if !workspaceNetworkEqual(context.Background(), missing, empty) {
		t.Fatal("missing and empty network lists compare as different")
	}
}
