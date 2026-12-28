package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const (
	defaultWorkspacePollInterval = 3 * time.Second
	defaultWorkspaceTimeout      = 10 * time.Minute
	defaultRestartActiveAnswers  = 20
	maxWorkspacePatchAttempts    = 3
)

// workspaceChangedDuringUpdateMessage is how the API refuses a PATCH while
// the workspace is changing at the same moment; it asks for a new request.
const workspaceChangedDuringUpdateMessage = "workspace changed during update"

type workspaceResource struct {
	client         *kimchiapi.Client
	organizationID string
	pollInterval   time.Duration
}

func newWorkspaceResource(pollInterval time.Duration) resource.Resource {
	return &workspaceResource{pollInterval: pollInterval}
}

func (r *workspaceResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace"
}

func (r *workspaceResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	network := workspaceNetworkSchema()
	network.Description = "Outbound network rules in the template's form. When removed, the workspace gets the template's current rules."
	resp.Schema = schema.Schema{
		Description: "A cloud workspace that follows its template's size and network rules in place.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "Stable identifier of the workspace.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "Name shown in the Kimchi console. Changing it renames the workspace in place.",
				Required:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid name", validate: validateWorkspaceName},
				},
			},
			"template": schema.SingleNestedAttribute{
				Description: "The template this workspace follows. Pass the whole template resource.",
				Required:    true,
				Attributes: map[string]schema.Attribute{
					"id": schema.StringAttribute{
						Description: "UUID of the template used to create and configure the workspace.",
						Required:    true,
						Validators: []validator.String{
							stringValidator{summary: "Invalid template.id", validate: validateTemplateID},
						},
					},
					"cpu":     workspaceQuantityAttribute("CPU"),
					"memory":  workspaceQuantityAttribute("Memory"),
					"storage": workspaceQuantityAttribute("Storage"),
					"network": network,
				},
			},
			"idle_timeout": schema.StringAttribute{
				Description: "Go duration in whole seconds: \"0s\" or from 1h through 876000h. Omitting it preserves the current value. Kimchi currently refuses a new value for an existing workspace.",
				Optional:    true,
				Computed:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid idle_timeout", validate: validateWorkspaceIdleTimeout},
				},
				PlanModifiers: []planmodifier.String{
					omittedWorkspaceIdleTimeout{},
				},
			},
			"allow_restart": schema.BoolAttribute{
				Description: "Allow Terraform to restart a running workspace when a size or network change needs it.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"delete_permanently": schema.BoolAttribute{
				Description: "Permanently delete the workspace and its files on destroy instead of archiving it.",
				Optional:    true,
				Computed:    true,
				Default:     booldefault.StaticBool(false),
			},
			"timeouts": timeouts.Attributes(ctx, timeouts.Opts{Create: true, Update: true}),
			"status": schema.StringAttribute{
				Description: "Last workspace status returned by the API.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"uri": schema.StringAttribute{
				Description: "Address of the workspace.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func workspaceQuantityAttribute(name string) schema.StringAttribute {
	return schema.StringAttribute{
		Description: name + " request. Omit it to leave the workspace's current value unmanaged.",
		Optional:    true,
		Computed:    true,
		CustomType:  quantityType{},
	}
}

func (r *workspaceResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *providerData, got %T. This is a bug in the provider.", req.ProviderData))
		return
	}
	r.client = data.client
	r.organizationID = data.organizationID
}

func (r *workspaceResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config workspaceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := plan.Timeouts.Create(ctx, defaultWorkspaceTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	plannedTemplate, known := workspaceTemplateFromObject(plan.Template)
	if !known || plannedTemplate.ID.IsNull() || plannedTemplate.ID.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("template"), "Template is not known", "The template and its ID must be known when the workspace is created.")
		return
	}
	templateID := plannedTemplate.ID
	template, err := r.client.GetWorkspaceTemplate(ctx, r.organizationID, templateID.ValueString())
	if err != nil {
		addWorkspaceTemplateReadError(&resp.Diagnostics, err)
		return
	}
	resp.Diagnostics.Append(checkWorkspaceMatchesTemplate(ctx, config.Template, template)...)
	if resp.Diagnostics.HasError() {
		return
	}

	create := kimchiapi.Workspace{
		Description: plan.Name.ValueStringPointer(),
		TemplateId:  templateID.ValueStringPointer(),
	}
	if !config.IdleTimeout.IsNull() && !config.IdleTimeout.IsUnknown() {
		idleTimeout, err := workspaceIdleTimeoutToAPI(config.IdleTimeout.ValueString())
		if err != nil {
			resp.Diagnostics.AddAttributeError(path.Root("idle_timeout"), "Invalid idle_timeout", err.Error())
			return
		}
		create.IdleTimeout = &idleTimeout
	}

	created, err := r.client.CreateWorkspace(ctx, r.organizationID, create)
	if err != nil {
		addWorkspaceCreateError(&resp.Diagnostics, plan.Name.ValueString(), err)
		return
	}
	if created.Id == nil || *created.Id == "" {
		addWorkspaceUnclearCreateError(&resp.Diagnostics, plan.Name.ValueString(), errors.New("the create response did not contain a workspace ID"))
		return
	}

	current := workspaceStateWithoutUnknowns(plan)
	current.ID = types.StringValue(*created.Id)
	if created.Uri != nil {
		current.URI = types.StringValue(*created.Uri)
	}
	// Create answers do not establish readiness, even when they say ACTIVE.
	current.Status = types.StringNull()
	resp.Diagnostics.Append(resp.State.Set(ctx, &current)...)
	if resp.Diagnostics.HasError() {
		return
	}

	ready, err := r.waitUntilReady(ctx, current.Name.ValueString(), current.ID.ValueString(), true)
	if err != nil {
		resp.Diagnostics.AddError("Workspace did not become ready", err.Error())
		return
	}
	final := workspaceStateWithoutUnknowns(workspaceFinalFromAPI(ready, plan))
	final.ID = current.ID
	resp.Diagnostics.Append(resp.State.Set(ctx, &final)...)
}

func checkWorkspaceMatchesTemplate(ctx context.Context, configured types.Object, template *kimchiapi.WorkspaceTemplate) diag.Diagnostics {
	var diags diag.Diagnostics
	values, known := workspaceTemplateFromObject(configured)
	if !known {
		return diags
	}
	resources := &kimchiapi.WorkspaceResources{}
	var egress *kimchiapi.EgressPolicy
	if template.Spec != nil {
		if template.Spec.Resources != nil {
			resources = template.Spec.Resources
		}
		egress = template.Spec.EgressPolicy
	}
	quantities := []struct {
		name  string
		value quantityValue
		api   *string
	}{{"cpu", values.CPU, resources.Cpu}, {"memory", values.Memory, resources.Memory}, {"storage", values.Storage, resources.PvcSize}}
	for _, item := range quantities {
		if item.value.IsNull() || item.value.IsUnknown() {
			continue
		}
		actual := quantityStringNull()
		if item.api != nil {
			actual = quantityStringValue(*item.api)
		}
		if !quantityAttributesEqual(ctx, item.value, actual) {
			actualText := "not set"
			if !actual.IsNull() {
				actualText = actual.ValueString()
			}
			diags.AddAttributeError(path.Root("template").AtName(item.name), "Workspace value differs from its template", fmt.Sprintf("The requested %s is %q, but the template has %q. A new workspace always gets exactly what the template holds. Pass the template as it is, for example `template = kimchi_workspace_template.NAME`.", item.name, item.value.ValueString(), actualText))
		}
	}
	if !values.Network.IsNull() && !values.Network.IsUnknown() {
		expected, networkDiags := networkToAPI(ctx, values.Network)
		diags.Append(networkDiags...)
		if !networkDiags.HasError() && !egressPoliciesEqual(expected, egress) {
			diags.AddAttributeError(path.Root("template").AtName("network"), "Workspace network differs from its template", fmt.Sprintf("The requested network rules (%s) differ from the template's rules (%s). A new workspace always gets exactly what the template holds. Pass the template as it is, for example `template = kimchi_workspace_template.NAME`.", formatEgressPolicy(expected), formatEgressPolicy(egress)))
		}
	}
	return diags
}

func formatEgressPolicy(policy *kimchiapi.EgressPolicy) string {
	if policy == nil {
		return "not set"
	}
	defaultAction := "deny"
	if policy.DenyByDefault != nil && !*policy.DenyByDefault {
		defaultAction = "allow"
	}
	return fmt.Sprintf("default = %q, allowed = %s, denied = %s", defaultAction, formatNetworkList(policy.Allowed), formatNetworkList(policy.Denied))
}

func formatNetworkList(values *[]string) string {
	if values == nil {
		return "[]"
	}
	quoted := make([]string, len(*values))
	for i, value := range *values {
		quoted[i] = fmt.Sprintf("%q", value)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func (r *workspaceResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workspaceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	workspace, err := r.client.GetWorkspace(ctx, r.organizationID, state.ID.ValueString())
	if err != nil {
		if workspaceErrorStatus(err) == http.StatusNotFound {
			resp.State.RemoveResource(ctx)
			return
		}
		addWorkspaceAPIError(&resp.Diagnostics, "read", state.Name.ValueString(), err)
		return
	}
	if workspaceStatusGone(workspace) {
		resp.State.RemoveResource(ctx)
		return
	}
	if state.Name.IsNull() && (workspace.TemplateId == nil || *workspace.TemplateId == "") {
		resp.Diagnostics.AddError("Cannot import workspace", "This resource only manages workspaces created from a template. The workspace has no template ID and cannot be imported.")
		return
	}

	model := workspaceModelFromAPI(workspace, state)
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *workspaceResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state workspaceModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	timeout, diags := plan.Timeouts.Update(ctx, defaultWorkspaceTimeout)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	current, err := r.client.GetWorkspace(ctx, r.organizationID, state.ID.ValueString())
	if err != nil {
		if workspaceErrorStatus(err) == http.StatusNotFound {
			addWorkspaceDeletedOutsideTerraform(&resp.Diagnostics)
		} else {
			addWorkspaceAPIError(&resp.Diagnostics, "read", state.Name.ValueString(), err)
		}
		return
	}
	if workspaceStatusGone(current) {
		addWorkspaceDeletedOutsideTerraform(&resp.Diagnostics)
		return
	}

	changes := workspaceAPIChanges(ctx, plan, state, current)
	restartAttributes := changes.restartAttributes()
	restart := len(restartAttributes) > 0 && (current.Status == nil || *current.Status != kimchiapi.SUSPENDED)
	if restart && !plan.AllowRestart.ValueBool() {
		resp.Diagnostics.AddError("Workspace restart required", fmt.Sprintf(workspaceRestartApplyExplanation, strings.Join(restartAttributes, ", ")))
		return
	}

	var removedNetwork *kimchiapi.EgressPolicy
	if workspaceNetworkRemoval(plan, state) {
		template, _ := workspaceTemplateFromObject(plan.Template)
		currentTemplate, readErr := r.client.GetWorkspaceTemplate(ctx, r.organizationID, template.ID.ValueString())
		if readErr != nil {
			if workspaceErrorStatus(readErr) == http.StatusNotFound {
				resp.Diagnostics.AddAttributeError(path.Root("template").AtName("network"), "Cannot update the network rules", "The template no longer exists, so Terraform cannot read its network rules. Terraform changed nothing on this workspace. Set `template.network` explicitly on this workspace.")
			} else {
				addWorkspaceTemplateReadError(&resp.Diagnostics, readErr)
			}
			return
		}
		removedNetwork = templateNetworkPolicy(currentTemplate)
	}

	// Persist each successful write so a later refusal cannot undo it in state.
	if changes.name {
		_, err = r.client.RenameWorkspace(ctx, r.organizationID, state.ID.ValueString(), plan.Name.ValueString())
		if err != nil {
			addWorkspaceUpdateError(&resp.Diagnostics, err, "")
			return
		}
		saved := state
		saved.Name = plan.Name
		saved.AllowRestart = plan.AllowRestart
		saved.DeletePermanently = plan.DeletePermanently
		saved.Timeouts = plan.Timeouts
		resp.Diagnostics.Append(resp.State.Set(ctx, &saved)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}

	if len(restartAttributes) > 0 {
		var patched bool
		restart, patched = r.patchWorkspace(ctx, &resp.Diagnostics, plan, state, current, removedNetwork)
		if resp.Diagnostics.HasError() {
			return
		}
		if patched {
			saved := workspaceStateWithoutUnknowns(plan)
			resp.Diagnostics.Append(resp.State.Set(ctx, &saved)...)
			if resp.Diagnostics.HasError() {
				return
			}
		}
	}

	var final *kimchiapi.Workspace
	if restart {
		restarted, restartSeen, waitErr := r.waitUntilRestartReady(ctx, plan.Name.ValueString(), state.ID.ValueString())
		final, err = restarted, waitErr
		if !restartSeen && err == nil {
			resp.Diagnostics.AddWarning("Workspace restart was not observed", "The API kept reporting ACTIVE, so Terraform could not see the restart. The workspace may be unreachable for a moment.")
		}
	} else {
		final, err = r.client.GetWorkspace(ctx, r.organizationID, state.ID.ValueString())
	}
	if err != nil {
		if restart {
			resp.Diagnostics.AddError("Workspace did not become ready", err.Error())
		} else {
			addWorkspaceAPIError(&resp.Diagnostics, "read", plan.Name.ValueString(), err)
		}
		return
	}
	model := workspaceStateWithoutUnknowns(workspaceFinalFromAPI(final, plan))
	model.ID = plan.ID
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

// patchWorkspace sends the update's PATCH and repeats it while the API refuses
// it with "workspace changed during update": the workspace was changing at the
// same moment and the API asks for the request to be sent again. Repeating is
// safe here for that reason alone; every other refusal is final and every
// other write, the rename included, is never repeated. Each try starts from a
// fresh answer, so fields that are right by now are left out, the restart
// decision is made again, and allow_restart is checked again. The results say
// whether the workspace restarts and whether a PATCH was accepted. Both are
// false when nothing is left to change.
func (r *workspaceResource) patchWorkspace(ctx context.Context, diags *diag.Diagnostics, plan, state workspaceModel, current *kimchiapi.Workspace, removedNetwork *kimchiapi.EgressPolicy) (restart, patched bool) {
	id := state.ID.ValueString()
	for attempt := 1; ; attempt++ {
		changes := workspaceAPIChanges(ctx, plan, state, current)
		restartAttributes := changes.restartAttributes()
		if len(restartAttributes) == 0 {
			return false, false
		}
		needsRestart := current.Status == nil || *current.Status != kimchiapi.SUSPENDED
		if needsRestart && !plan.AllowRestart.ValueBool() {
			diags.AddError("Workspace restart required", fmt.Sprintf(workspaceRestartRetryExplanation, strings.Join(restartAttributes, ", ")))
			return false, false
		}
		update, buildDiags := buildWorkspacePatch(ctx, r.organizationID, id, plan, changes, needsRestart, removedNetwork)
		diags.Append(buildDiags...)
		if buildDiags.HasError() {
			return false, false
		}
		_, err := r.client.UpdateWorkspace(ctx, r.organizationID, id, update)
		if err == nil {
			return needsRestart, true
		}
		if !workspaceChangedDuringUpdate(err) {
			addWorkspaceUpdateError(diags, err, workspaceIdleTimeoutUpdateFollowUp(update.IdleTimeout, state))
			return false, false
		}
		if attempt == maxWorkspacePatchAttempts {
			diags.AddError("Workspace was changing during the update", fmt.Sprintf("Kimchi refused the update %d times because the workspace was changing at the same moment. Run Terraform again in a minute. Last answer: %s", maxWorkspacePatchAttempts, workspaceAPIErrorMessage(err)))
			return false, false
		}
		if current, err = r.nextWorkspaceAnswer(ctx, id); err != nil {
			if workspaceErrorStatus(err) == http.StatusNotFound {
				addWorkspaceDeletedOutsideTerraform(diags)
			} else {
				addWorkspaceAPIError(diags, "read", plan.Name.ValueString(), err)
			}
			return false, false
		}
		if workspaceStatusGone(current) {
			addWorkspaceDeletedOutsideTerraform(diags)
			return false, false
		}
	}
}

// workspaceChangedDuringUpdate reports the API's refusal that asks for the
// PATCH to be sent again. It is recognised by its message and only with
// status 400 or 409; any other refusal keeps its usual handling.
func workspaceChangedDuringUpdate(err error) bool {
	var apiErr *kimchiapi.APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	return (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusConflict) &&
		strings.Contains(apiErr.Message, workspaceChangedDuringUpdateMessage)
}

// workspaceAPIErrorMessage returns the message the API sent with an error.
func workspaceAPIErrorMessage(err error) string {
	var apiErr *kimchiapi.APIError
	if errors.As(err, &apiErr) && apiErr.Message != "" {
		return apiErr.Message
	}
	return err.Error()
}

// workspaceIdleTimeoutUpdateFollowUp explains a 400 refusal of a PATCH that
// tried to change idle_timeout: the API documents the field but currently
// refuses it for an existing workspace. It is decided by what was sent, never
// by the text of the answer.
func workspaceIdleTimeoutUpdateFollowUp(sent *string, state workspaceModel) string {
	if sent == nil {
		return ""
	}
	if state.IdleTimeout.IsNull() || state.IdleTimeout.IsUnknown() {
		return "This update also changes idle_timeout. Kimchi may not accept a new idle timeout for an existing workspace. Remove idle_timeout and apply again to make the other changes."
	}
	return fmt.Sprintf("This update also changes idle_timeout. Kimchi may not accept a new idle timeout for an existing workspace. Set idle_timeout back to %q, or remove it, and apply again to make the other changes.", state.IdleTimeout.ValueString())
}

// templateNetworkPolicy returns the template's current rules. An absent policy
// denies all egress; an allow-by-default policy is preserved unchanged.
func templateNetworkPolicy(template *kimchiapi.WorkspaceTemplate) *kimchiapi.EgressPolicy {
	var policy *kimchiapi.EgressPolicy
	if template.Spec != nil {
		policy = template.Spec.EgressPolicy
	}
	if emptyNetworkPolicy(policy) {
		deny := true
		return &kimchiapi.EgressPolicy{DenyByDefault: &deny}
	}
	return policy
}

func buildWorkspacePatch(ctx context.Context, organizationID, id string, plan workspaceModel, changes workspacePlanChange, restart bool, removedNetwork *kimchiapi.EgressPolicy) (kimchiapi.UpdateWorkspaceRequest, diag.Diagnostics) {
	var diags diag.Diagnostics
	update := kimchiapi.UpdateWorkspaceRequest{OrganizationId: organizationID, Id: id}
	template, _ := workspaceTemplateFromObject(plan.Template)
	if changes.cpu {
		update.Cpu = template.CPU.ValueStringPointer()
	}
	if changes.memory {
		update.Memory = template.Memory.ValueStringPointer()
	}
	if changes.storage {
		update.PvcSize = template.Storage.ValueStringPointer()
	}
	if changes.network {
		egress := removedNetwork
		if !template.Network.IsNull() {
			var networkDiags diag.Diagnostics
			egress, networkDiags = networkToAPI(ctx, template.Network)
			diags.Append(networkDiags...)
			if networkDiags.HasError() {
				return update, diags
			}
		}
		empty := []string{}
		if egress.Allowed == nil {
			egress.Allowed = &empty
		}
		if egress.Denied == nil {
			egress.Denied = &empty
		}
		update.EgressPolicy = egress
	}
	if changes.idle {
		idleTimeout, err := workspaceIdleTimeoutToAPI(plan.IdleTimeout.ValueString())
		if err != nil {
			diags.AddAttributeError(path.Root("idle_timeout"), "Invalid idle_timeout", err.Error())
			return update, diags
		}
		update.IdleTimeout = &idleTimeout
	}
	if restart {
		update.Reboot = &restart
	}
	return update, diags
}

func workspaceAPIChanges(ctx context.Context, plan, state workspaceModel, current *kimchiapi.Workspace) workspacePlanChange {
	changes := workspacePlanChange{name: current.Description == nil || *current.Description != plan.Name.ValueString()}
	template, _ := workspaceTemplateFromObject(plan.Template)
	prior, _ := workspaceTemplateFromObject(state.Template)
	cpu, memory, storage := workspaceResources(current)
	currentCPU := quantityFromAPI(cpu, quantityStringNull())
	currentMemory := quantityFromAPI(memory, quantityStringNull())
	currentStorage := quantityFromAPI(storage, quantityStringNull())
	changed := func(desired, actual quantityValue) bool {
		return !desired.IsUnknown() && !desired.IsNull() && !quantityAttributesEqual(ctx, desired, actual)
	}
	changes.cpu = changed(template.CPU, currentCPU)
	changes.memory = changed(template.Memory, currentMemory)
	changes.storage = changed(template.Storage, currentStorage) && !quantityLess(template.Storage, currentStorage)
	changes.network = !template.Network.IsUnknown() && !workspaceNetworkEqual(ctx, template.Network, prior.Network)
	if !plan.IdleTimeout.IsUnknown() && !plan.IdleTimeout.IsNull() {
		actual := ""
		if current.IdleTimeout != nil {
			actual = *current.IdleTimeout
		}
		changes.idle = !equalWorkspaceDurations(plan.IdleTimeout.ValueString(), actual)
	}
	return changes
}

func (r *workspaceResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state workspaceModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	permanent := state.DeletePermanently.ValueBool()
	err := r.client.DeleteWorkspace(ctx, r.organizationID, state.ID.ValueString(), permanent)
	if err == nil || workspaceErrorStatus(err) == http.StatusNotFound {
		return
	}
	if workspaceErrorStatus(err) == http.StatusForbidden {
		resp.Diagnostics.AddError("Not allowed to delete this workspace", forbiddenExistingResourceDetail("workspace", "delete"))
		return
	}
	if !unclearWorkspaceWrite(err) || ctx.Err() != nil {
		addWorkspaceAPIError(&resp.Diagnostics, "delete", state.Name.ValueString(), err)
		return
	}

	workspace, readErr := r.client.GetWorkspace(ctx, r.organizationID, state.ID.ValueString())
	if readErr == nil {
		if workspace.Status != nil && *workspace.Status == kimchiapi.DELETING {
			return
		}
		if !permanent && workspace.Status != nil && *workspace.Status == kimchiapi.ARCHIVED {
			return
		}
	} else if workspaceErrorStatus(readErr) == http.StatusNotFound {
		return
	}
	resp.Diagnostics.AddError("Workspace deletion was not confirmed", fmt.Sprintf("%v\n\nThe delete request may or may not have been made. Running Terraform again checks the workspace before trying anything else. Only one delete request was sent.", err))
}

func (r *workspaceResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if err := kimchiapi.ValidateID("workspace id", req.ID); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
