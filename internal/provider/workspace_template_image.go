package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const defaultTemplateImageTimeout = time.Hour

func validateTemplateImage(value string) error {
	if value == "" {
		return errors.New("leave image out, or set it to null, for the default image")
	}
	if utf8.RuneCountInString(value) > 1024 {
		return errors.New("must be at most 1024 characters")
	}
	if strings.IndexFunc(value, unicode.IsSpace) >= 0 {
		return errors.New("must not contain white space")
	}
	if strings.Contains(value, "://") {
		return errors.New("must not contain \"://\"; use the image address without a scheme")
	}
	return nil
}

func (r *workspaceTemplateResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config workspaceTemplateModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !config.Image.IsNull() && !config.Image.IsUnknown() && !config.Packages.IsNull() && !config.Packages.IsUnknown() && len(config.Packages.Elements()) > 0 {
		resp.Diagnostics.AddAttributeError(
			path.Root("devkit_packages"),
			"Image and devkit_packages cannot be used together",
			"Put the tools in the container image and remove devkit_packages. Terraform did not send a request.",
		)
	}
	validateTemplateImageUser(config, &resp.Diagnostics)
}

func templateImageFromAPI(template *kimchiapi.WorkspaceTemplate) types.String {
	if template == nil || template.Spec == nil || template.Spec.ImageReference == nil || *template.Spec.ImageReference == "" {
		return types.StringNull()
	}
	return types.StringValue(*template.Spec.ImageReference)
}

func templateImageStatusFromAPI(template *kimchiapi.WorkspaceTemplate) types.String {
	if template == nil || template.Spec == nil || template.Spec.Image == nil || template.Spec.Image.Status == nil {
		return types.StringNull()
	}
	return types.StringValue(strings.TrimPrefix(string(*template.Spec.Image.Status), "STATUS_"))
}

func plannedTemplateImageStatus(plan, state workspaceTemplateModel, creating bool) types.String {
	if plan.Image.IsNull() {
		return types.StringNull()
	}
	if plan.Image.IsUnknown() || creating || state.ImageStatus.ValueString() != "READY" || !plan.Image.Equal(state.Image) {
		return types.StringUnknown()
	}
	return state.ImageStatus
}

func templateImageReferenceChanged(template *kimchiapi.WorkspaceTemplate, wanted string) bool {
	return template == nil || template.Spec == nil || template.Spec.ImageReference == nil || *template.Spec.ImageReference != wanted
}

func (r *workspaceTemplateResource) finishTemplateImageWrite(ctx context.Context, timeout time.Duration, model workspaceTemplateModel, current *kimchiapi.WorkspaceTemplate, creating bool, state *tfsdk.State, diags *diag.Diagnostics) {
	if model.Image.IsNull() {
		return
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	lastStatus := r.waitForTemplateImage(waitCtx, diags, model.Name.ValueString(), model.ID.ValueString(), model.Image.ValueString(), current, creating)
	diags.Append(state.SetAttribute(ctx, path.Root("image_status"), lastStatus)...)
}

func (r *workspaceTemplateResource) waitForTemplateImage(ctx context.Context, diags *diag.Diagnostics, name, id, wanted string, current *kimchiapi.WorkspaceTemplate, creating bool) types.String {
	lastStatus := types.StringNull()
	for {
		if templateImageReferenceChanged(current, wanted) {
			diags.AddError("Workspace template image changed during apply", fmt.Sprintf("The image of workspace template %q changed at the same time as Terraform changed it. Run Terraform again.", name))
			return lastStatus
		}
		status := templateImageStatusFromAPI(current)
		if status.ValueString() != "" {
			lastStatus = status
		}
		switch status.ValueString() {
		case "READY":
			return lastStatus
		case "FAILED":
			addTemplateImageFailedError(diags, name, current, creating)
			return lastStatus
		}

		next, err := r.nextTemplateImageAnswer(ctx, id)
		if err == nil {
			current = next
			continue
		}
		if ctx.Err() != nil {
			addTemplateImageWaitContextError(diags, ctx, name, lastStatus, creating)
			return lastStatus
		}
		switch apiErrorStatus(err) {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound:
			addTemplateImageCheckError(diags, name, creating, err)
			return lastStatus
		}
	}
}

func addTemplateImageFailedError(diags *diag.Diagnostics, name string, current *kimchiapi.WorkspaceTemplate, creating bool) {
	diags.AddError("Image could not be prepared", templateImageFailureReason(current)+"\n\n"+templateImageFailureFollowUp(name, creating))
}

func templateImageFailureReason(template *kimchiapi.WorkspaceTemplate) string {
	if template != nil && template.Spec != nil && template.Spec.Image != nil && template.Spec.Image.ErrorMessage != nil && *template.Spec.Image.ErrorMessage != "" {
		return *template.Spec.Image.ErrorMessage
	}
	return "Kimchi gave no reason."
}

func addTemplateImageReadWarning(diags *diag.Diagnostics, model workspaceTemplateModel, template *kimchiapi.WorkspaceTemplate) {
	if model.ImageStatus.ValueString() != "FAILED" {
		return
	}
	detail := templateImageFailureReason(template) + "\n\n" + fmt.Sprintf(
		"Workspace template %q could not get the image %s. The next apply tries again.",
		model.Name.ValueString(), model.Image.ValueString(),
	)
	diags.AddAttributeWarning(path.Root("image"), "Image could not be prepared", detail)
}

func templateImageFailureFollowUp(name string, creating bool) string {
	if creating {
		return fmt.Sprintf("Workspace template %q was created, but Terraform marked it as tainted and the next apply replaces it. Run `terraform untaint <address>` to keep it and only try the image again.", name)
	}
	return fmt.Sprintf("Workspace template %q was saved. New workspaces keep getting the last image of this template that worked, if there is one. The next apply tries again.", name)
}

func addTemplateImageWaitContextError(diags *diag.Diagnostics, ctx context.Context, name string, lastStatus types.String, creating bool) {
	status := lastStatus.ValueString()
	if status == "" {
		status = "UNKNOWN"
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		detail := fmt.Sprintf("The image of workspace template %q was still being prepared at the deadline; last status was %s. ", name, status)
		detail += templateImageNotReadyFollowUp(name, creating)
		detail += " Raise `timeouts` when the image needs more time."
		diags.AddError("Image is not ready yet", detail)
		return
	}
	detail := fmt.Sprintf("Stopped waiting for the image of workspace template %q; last status was %s. ", name, status)
	detail += templateImageNotReadyFollowUp(name, creating)
	diags.AddError("Stopped waiting for the image", detail)
}

func templateImageNotReadyFollowUp(name string, creating bool) string {
	if creating {
		return fmt.Sprintf("Workspace template %q was created, but Terraform marked it as tainted and the next apply replaces it. Run `terraform untaint <address>` to keep it; the next apply then waits for the image again.", name)
	}
	return "The template was saved. The next apply waits again."
}

func addTemplateImageCheckError(diags *diag.Diagnostics, name string, creating bool, err error) {
	if apiErrorStatus(err) == http.StatusNotFound {
		diags.AddError("Unable to check the image", fmt.Sprintf("Workspace template %q was deleted outside Terraform while Terraform waited for its image. Run Terraform again so it can create a new one.", name))
		return
	}
	var detail string
	switch apiErrorStatus(err) {
	case http.StatusUnauthorized:
		detail = fmt.Sprintf("Terraform could not check the image of workspace template %q. %s", name, apiUnauthorizedDetail)
	case http.StatusForbidden:
		detail = fmt.Sprintf("The API key may not read workspace template %q any more, so Terraform could not check its image.", name)
	}
	detail += "\n\n" + templateImageNotReadyFollowUp(name, creating)
	diags.AddError("Unable to check the image", detail)
}

func (r *workspaceTemplateResource) nextTemplateImageAnswer(ctx context.Context, id string) (*kimchiapi.WorkspaceTemplate, error) {
	timer := time.NewTimer(r.pollInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
	}
	return r.client.GetWorkspaceTemplate(ctx, r.organizationID, id)
}
