package provider

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	workspaceRestartChange           = "Changing %s needs a restart, and this workspace is running. A restart stops running programs and sessions; files in the home directory stay."
	workspaceRestartApplyNextSteps   = "Set allow_restart = true, or hibernate the workspace first, then run Terraform again."
	workspaceRestartPlanExplanation  = workspaceRestartChange + " The apply will stop at this workspace unless you set allow_restart = true or hibernate the workspace first. If this plan replaces the workspace, its files are deleted instead."
	workspaceRestartApplyExplanation = workspaceRestartChange + " Terraform changed nothing on this workspace. " + workspaceRestartApplyNextSteps
	workspaceRestartRetryExplanation = workspaceRestartChange + " " + workspaceRestartApplyNextSteps
	workspaceReplacementHelp         = "To rebuild it from the new template, run `terraform apply -replace=kimchi_workspace.NAME`, using the workspace's resource address. This deletes that workspace with its files and creates a new, empty one."
	workspaceTemplateWarning         = "The workspace follows the size and network rules of the new template from now on, but keeps the packages, startup script and files it was created with. " + workspaceReplacementHelp + " If this plan replaces the workspace, it is rebuilt from the new template and its files are deleted."
	workspaceUnknownTemplateWarning  = "The template is only known during the apply. If it is a different one, the workspace follows its size and network rules from then on, but keeps the packages, startup script and files it was created with. " + workspaceReplacementHelp
	workspaceNetworkRemovalSummary   = "Network rules are no longer set"
	workspaceNetworkRemovalDetail    = "The workspace gets the rules its template has at the time of the apply. If the template has none, the workspace has no internet access."
	workspaceEndedSummary            = "Workspace has ended"
	workspaceEndedDetail             = "Kimchi reports this workspace as TERMINATED: it has ended and cannot be resumed. To get a new, empty workspace, run `terraform apply -replace=<address>` with this workspace's resource address. This deletes the old workspace with its files, archiving it first unless delete_permanently is true."
)

type workspaceRestartWarning struct {
	attributes []string
	allowed    bool
}

func (r *workspaceResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}

	var plan, state, config workspaceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if req.State.Raw.IsNull() {
		return
	}
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if state.Status.ValueString() == "TERMINATED" {
		resp.Diagnostics.AddAttributeWarning(path.Root("status"), workspaceEndedSummary, workspaceEndedDetail)
	}

	plan.Template = normalizeWorkspaceTemplate(ctx, plan.Template, config.Template, state.Template)
	if plan.Template.IsUnknown() {
		plan.Status = types.StringUnknown()
		resp.Diagnostics.AddAttributeWarning(path.Root("template"), "Workspace template is not known yet", workspaceUnknownTemplateWarning)
		resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
		return
	}

	plannedTemplate, _ := workspaceTemplateFromObject(plan.Template)
	stateTemplate, _ := workspaceTemplateFromObject(state.Template)
	if quantityLess(plannedTemplate.Storage, stateTemplate.Storage) {
		plannedTemplate.Storage = stateTemplate.Storage
		plan.Template = plannedTemplate.object()
		resp.Diagnostics.AddAttributeWarning(
			path.Root("template").AtName("storage"),
			"Workspace storage cannot shrink",
			fmt.Sprintf("The workspace keeps its %s, because workspace storage cannot shrink. "+workspaceReplacementHelp+" If this plan replaces the workspace, the new one gets the smaller storage. To hide this warning, add `lifecycle { ignore_changes = [template.storage] }`.", stateTemplate.Storage.ValueString()),
		)
	}
	if plannedTemplate.ID.IsUnknown() || plannedTemplate.ID.IsNull() || !plannedTemplate.ID.Equal(stateTemplate.ID) {
		resp.Diagnostics.AddAttributeWarning(path.Root("template").AtName("id"), "Workspace follows a different template", workspaceTemplateWarning)
	}
	if workspaceNetworkRemoval(plan, state) {
		resp.Diagnostics.AddAttributeWarning(path.Root("template").AtName("network"), workspaceNetworkRemovalSummary, workspaceNetworkRemovalDetail)
	}
	changes := workspacePlanChanges(ctx, plan, state)
	if changes.statusChanges() {
		plan.Status = types.StringUnknown()
	}
	resp.Diagnostics.Append(resp.Plan.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if warning, ok := workspaceRestartPlanWarning(ctx, plan, state, changes); ok {
		if warning.allowed {
			resp.Diagnostics.AddWarning(
				"Workspace will be restarted",
				fmt.Sprintf("Changing %s restarts this running workspace. Running programs and sessions stop; files in the home directory stay. If this plan replaces the workspace, its files are deleted instead.", strings.Join(warning.attributes, ", ")),
			)
		} else {
			resp.Diagnostics.AddWarning(
				"Workspace restart required",
				fmt.Sprintf(workspaceRestartPlanExplanation, strings.Join(warning.attributes, ", ")),
			)
		}
	}
}

// Nested attribute modifiers do not run while their containing object is unknown.
func normalizeWorkspaceTemplate(ctx context.Context, planned, configured, state types.Object) types.Object {
	plan, planKnown := workspaceTemplateFromObject(planned)
	config, configKnown := workspaceTemplateFromObject(configured)
	prior, stateKnown := workspaceTemplateFromObject(state)
	if !planKnown || !stateKnown {
		return planned
	}
	if !configKnown {
		config = plan
	}
	plan.CPU = normalizedWorkspaceQuantity(ctx, plan.CPU, config.CPU, prior.CPU)
	plan.Memory = normalizedWorkspaceQuantity(ctx, plan.Memory, config.Memory, prior.Memory)
	plan.Storage = normalizedWorkspaceQuantity(ctx, plan.Storage, config.Storage, prior.Storage)

	if workspaceNetworkEqual(ctx, plan.Network, prior.Network) {
		plan.Network = prior.Network
	}
	return plan.object()
}

func normalizedWorkspaceQuantity(ctx context.Context, planned, configured, prior quantityValue) quantityValue {
	switch {
	case configured.IsNull():
		return prior
	case quantityAttributesEqual(ctx, planned, prior):
		return prior
	default:
		return planned
	}
}

type workspacePlanChange struct {
	name    bool
	cpu     bool
	memory  bool
	storage bool
	network bool
	idle    bool
}

func (c workspacePlanChange) restartAttributes() []string {
	var names []string
	for _, changed := range []struct {
		changed bool
		name    string
	}{{c.cpu, "template.cpu"}, {c.memory, "template.memory"}, {c.storage, "template.storage"}, {c.network, "template.network"}, {c.idle, "idle_timeout"}} {
		if changed.changed {
			names = append(names, changed.name)
		}
	}
	return names
}

func (c workspacePlanChange) statusChanges() bool {
	return c.name || len(c.restartAttributes()) > 0
}

func workspaceNetworkRemoval(plan, state workspaceModel) bool {
	planned, planKnown := workspaceTemplateFromObject(plan.Template)
	prior, stateKnown := workspaceTemplateFromObject(state.Template)
	return planKnown && stateKnown && planned.Network.IsNull() && !prior.Network.IsNull()
}

func workspacePlanChanges(ctx context.Context, plan, state workspaceModel) workspacePlanChange {
	planned, _ := workspaceTemplateFromObject(plan.Template)
	prior, _ := workspaceTemplateFromObject(state.Template)
	return workspacePlanChange{
		name:    !plan.Name.Equal(state.Name),
		cpu:     !quantityAttributesEqual(ctx, planned.CPU, prior.CPU),
		memory:  !quantityAttributesEqual(ctx, planned.Memory, prior.Memory),
		storage: !quantityAttributesEqual(ctx, planned.Storage, prior.Storage),
		network: !workspaceNetworkEqual(ctx, planned.Network, prior.Network),
		idle:    !plan.IdleTimeout.Equal(state.IdleTimeout),
	}
}

type omittedWorkspaceIdleTimeout struct{}

func (m omittedWorkspaceIdleTimeout) Description(context.Context) string {
	return "keeps the current idle timeout when configuration omits it"
}

func (m omittedWorkspaceIdleTimeout) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m omittedWorkspaceIdleTimeout) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	if req.ConfigValue.IsNull() {
		resp.PlanValue = req.StateValue
		return
	}
	if req.ConfigValue.IsUnknown() || req.StateValue.IsNull() {
		return
	}
	if equalWorkspaceDurations(req.ConfigValue.ValueString(), req.StateValue.ValueString()) {
		resp.PlanValue = req.StateValue
	}
}

func workspaceRestartPlanWarning(ctx context.Context, plan, state workspaceModel, changes workspacePlanChange) (workspaceRestartWarning, bool) {
	attributes := changes.restartAttributes()
	if len(attributes) == 0 || state.Status.IsUnknown() || state.Status.IsNull() || state.Status.ValueString() == "SUSPENDED" {
		return workspaceRestartWarning{}, false
	}
	template, known := workspaceTemplateFromObject(plan.Template)
	if !known || template.CPU.IsUnknown() || template.Memory.IsUnknown() || template.Storage.IsUnknown() || !workspaceFullyKnown(ctx, template.Network) {
		return workspaceRestartWarning{}, false
	}
	if plan.IdleTimeout.IsUnknown() {
		return workspaceRestartWarning{}, false
	}
	return workspaceRestartWarning{attributes: attributes, allowed: plan.AllowRestart.ValueBool()}, true
}
