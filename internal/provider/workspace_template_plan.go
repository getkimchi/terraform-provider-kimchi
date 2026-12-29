package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

func (r *workspaceTemplateResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	var plan, state workspaceTemplateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	creating := req.State.Raw.IsNull()
	if !creating {
		resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("image_status"), plannedTemplateImageStatus(plan, state, creating))...)
	if resp.Diagnostics.HasError() || creating || plan.ID.IsUnknown() {
		return
	}

	changed := templateCreationOnlyChanges(plan, state)
	if len(changed) == 0 {
		return
	}
	resp.Diagnostics.AddAttributeWarning(
		path.Root(changed[0]),
		"Template change only applies to new workspaces",
		"Only new workspaces get this change to "+strings.Join(changed, ", ")+". Workspaces that already exist keep what they have, including workspaces managed by Terraform. To rebuild one from the new template, run `terraform apply -replace=kimchi_workspace.NAME`; this deletes that workspace with its files and creates a new, empty one.",
	)
}

func templateCreationOnlyChanges(plan, state workspaceTemplateModel) []string {
	var changed []string
	for _, item := range []struct {
		name    string
		planned attr.Value
		prior   attr.Value
	}{
		{"devkit_packages", plan.Packages, state.Packages},
		{"startup_script", plan.StartupScript, state.StartupScript},
		{"files", plan.Files, state.Files},
		{"keep_deleted_for", plan.KeepDeletedFor, state.KeepDeletedFor},
		{"image", plan.Image, state.Image},
		{"image_user", plan.ImageUser, state.ImageUser},
	} {
		if !item.planned.Equal(item.prior) {
			changed = append(changed, item.name)
		}
	}
	for _, item := range []struct {
		name    string
		planned attr.Value
		prior   attr.Value
	}{
		{"cpu", plan.CPU, state.CPU},
		{"memory", plan.Memory, state.Memory},
		{"storage", plan.Storage, state.Storage},
	} {
		if item.planned.IsNull() && !item.prior.IsNull() {
			changed = append(changed, item.name)
		}
	}
	return changed
}
