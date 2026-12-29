package provider

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const apiUnauthorizedDetail = "The API key was not accepted by the Kimchi API. Check the api_key provider attribute or KIMCHI_API_KEY environment variable."

const (
	serviceAccountRoleHint       = "For a service account, check its role in the console under Access control > Service accounts: a new one is a Viewer. Member is enough for what it creates itself, Owner also covers what others created."
	serviceAccountCreateRoleHint = "For a service account, check its role in the console under Access control > Service accounts: a new one is a Viewer. Member is enough."
)

func forbiddenExistingResourceDetail(resourceType, action string) string {
	return fmt.Sprintf("Only the person or service account that created the %s, or an organization owner, can %s it. The API key belongs to someone else with a lower role, or to another organization. %s", resourceType, action, serviceAccountRoleHint)
}

func forbiddenCreateDetail(resourceType string) string {
	return fmt.Sprintf("The role of the API key may not allow it to create %s. %s", resourceType, serviceAccountCreateRoleHint)
}

func addAPIBadRequest(diags *diag.Diagnostics, summary string, apiErr *kimchiapi.APIError) {
	diags.AddError(summary, apiBadRequestDetail(apiErr))
}

func apiBadRequestDetail(apiErr *kimchiapi.APIError) string {
	detail := apiErr.Message
	if len(apiErr.FieldViolations) > 0 {
		lines := []string{detail, "Field violations:"}
		for _, violation := range apiErr.FieldViolations {
			if violation.Field != "" {
				lines = append(lines, fmt.Sprintf("- %s: %s", violation.Field, violation.Description))
			} else {
				lines = append(lines, "- "+violation.Description)
			}
		}
		detail = strings.Join(lines, "\n")
	}
	return detail
}

func addAPIUnauthorized(diags *diag.Diagnostics) {
	diags.AddError("Kimchi API key was not accepted", apiUnauthorizedDetail)
}

func apiErrorStatus(err error) int {
	var apiErr *kimchiapi.APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode
	}
	return 0
}

func unclearAPIWrite(err error) bool {
	var transportErr *kimchiapi.TransportError
	if errors.As(err, &transportErr) {
		return true
	}
	return apiErrorStatus(err) >= 500
}

func addWorkspaceDeletedOutsideTerraform(diags *diag.Diagnostics) {
	diags.AddError("Workspace was deleted outside Terraform", "The workspace no longer exists. Run Terraform again so it can create a new workspace.")
}

func addWorkspaceTemplateReadError(diags *diag.Diagnostics, err error) {
	if apiErrorStatus(err) == http.StatusUnauthorized {
		addAPIUnauthorized(diags)
		return
	}
	if apiErrorStatus(err) == http.StatusNotFound {
		diags.AddError("Workspace template not found", "The template with this ID does not exist in this organization.")
		return
	}
	diags.AddError("Unable to read workspace template", fmt.Sprintf("Terraform could not read the template: %v", err))
}

func addWorkspaceUnclearCreateError(diags *diag.Diagnostics, name string, err error) {
	diags.AddError("Workspace may have been created", fmt.Sprintf("The create request did not receive a clear answer: %v\n\nA workspace named %q may exist. Look for it in the Kimchi console before applying again, then delete it there or import it. Terraform did not send the create request again.", err, name))
}

func addWorkspaceCreateError(diags *diag.Diagnostics, name string, err error) {
	var apiErr *kimchiapi.APIError
	isAPIError := errors.As(err, &apiErr)
	switch {
	case unclearAPIWrite(err) || !isAPIError:
		addWorkspaceUnclearCreateError(diags, name, err)
	case apiErr.StatusCode == http.StatusNotFound:
		addWorkspaceTemplateReadError(diags, err)
	case apiErr.StatusCode == http.StatusTooManyRequests:
		addWorkspaceLimitError(diags, apiErr)
	case apiErr.StatusCode == http.StatusForbidden:
		diags.AddError("Not allowed to create a workspace", forbiddenCreateDetail("workspaces"))
	default:
		addWorkspaceAPIError(diags, "create", name, err)
	}
}

func addWorkspaceLimitError(diags *diag.Diagnostics, apiErr *kimchiapi.APIError) {
	diags.AddError("Workspace limit reached", fmt.Sprintf("%s\n\nHibernate or delete another workspace, use a smaller template, or ask an organization owner to raise the limit.", apiErr.Message))
}

// addWorkspaceUpdateError reports a refused or failed update write. followUp
// is appended to a 400 refusal's detail after an empty line; pass it when the
// request contained a change the API is known to refuse.
func addWorkspaceUpdateError(diags *diag.Diagnostics, err error, followUp string) {
	if unclearAPIWrite(err) {
		diags.AddError("Workspace change may have been applied", fmt.Sprintf("The update did not receive a clear answer: %v\n\nThe change may or may not have been made. Running Terraform again checks first. Terraform did not repeat the write or try different fields.", err))
		return
	}
	var apiErr *kimchiapi.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusForbidden:
			diags.AddError("Not allowed to change this workspace", forbiddenExistingResourceDetail("workspace", "change"))
			return
		case http.StatusTooManyRequests:
			addWorkspaceLimitError(diags, apiErr)
			return
		case http.StatusBadRequest:
			detail := apiBadRequestDetail(apiErr)
			if followUp != "" {
				detail += "\n\n" + followUp
			}
			diags.AddError("Kimchi API rejected the workspace", detail)
			return
		}
	}
	addWorkspaceAPIError(diags, "update", "", err)
}

func addWorkspaceAPIError(diags *diag.Diagnostics, action, name string, err error) {
	var apiErr *kimchiapi.APIError
	if !errors.As(err, &apiErr) {
		detail := err.Error()
		if name != "" {
			detail = fmt.Sprintf("Workspace %q: %s", name, detail)
		}
		diags.AddError(fmt.Sprintf("Unable to %s workspace", action), detail)
		return
	}
	switch apiErr.StatusCode {
	case http.StatusBadRequest:
		addAPIBadRequest(diags, "Kimchi API rejected the workspace", apiErr)
	case http.StatusUnauthorized:
		addAPIUnauthorized(diags)
	case http.StatusForbidden:
		if action == "update" {
			action = "change"
		}
		diags.AddError("Not allowed to "+action+" this workspace", forbiddenExistingResourceDetail("workspace", action))
	case http.StatusNotFound:
		diags.AddError("Workspace not found", "The workspace no longer exists. It may have been deleted outside Terraform.")
	default:
		diags.AddError(fmt.Sprintf("Kimchi API error (status %d)", apiErr.StatusCode), apiErr.Message)
	}
}
