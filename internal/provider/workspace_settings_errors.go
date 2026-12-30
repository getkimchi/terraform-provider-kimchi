package provider

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const workspaceSettingsForbiddenDetail = "Only an organization owner can change the workspace settings. The API key belongs to someone with a lower role or to another organization. Use the API key of a person who is an organization owner."

const workspaceSettingsReadForbiddenDetail = "The API key may belong to another organization, or its role may not allow it to read workspace settings."

func addWorkspaceSettingsAPIError(diags *diag.Diagnostics, action string, err error) {
	var apiErr *kimchiapi.APIError
	if !errors.As(err, &apiErr) {
		diags.AddError(fmt.Sprintf("Unable to %s workspace settings", action), err.Error())
		return
	}

	switch apiErr.StatusCode {
	case http.StatusBadRequest:
		addAPIBadRequest(diags, "Kimchi API rejected the workspace settings", apiErr)
	case http.StatusUnauthorized:
		addAPIUnauthorized(diags)
	case http.StatusForbidden:
		detail := workspaceSettingsForbiddenDetail
		if action == "read" {
			detail = workspaceSettingsReadForbiddenDetail
		}
		diags.AddError(fmt.Sprintf("Not allowed to %s workspace settings", action), detail)
	case http.StatusTooManyRequests:
		diags.AddError("Too many workspace settings requests", apiErr.Message)
	default:
		diags.AddError(fmt.Sprintf("Kimchi API error (status %d)", apiErr.StatusCode), apiErr.Message)
	}
}

func addWorkspaceSettingsUnclearWriteError(diags *diag.Diagnostics, err error) {
	diags.AddError(
		"Workspace settings change may have been applied",
		fmt.Sprintf("The update did not receive a clear answer: %v\n\nThe change may have been made. Running Terraform again checks the current values before trying anything else. Only one update request was sent.", err),
	)
}
