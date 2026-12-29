package provider

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const imageRegistryForbiddenDetail = "Only an organization owner can connect, change or remove a registry. The API key belongs to someone with a lower role or to another organization. Use the API key of a person who is an organization owner."

func addImageRegistryCreateError(diags *diag.Diagnostics, token string, err error) {
	var apiErr *kimchiapi.APIError
	if unclearAPIWrite(err) || !errors.As(err, &apiErr) {
		addImageRegistryUnclearCreateError(diags, token, err)
		return
	}
	addImageRegistryAPIError(diags, "create", token, err)
}

func addImageRegistryUnclearCreateError(diags *diag.Diagnostics, token string, err error) {
	diags.AddError(
		"Registry may have been created",
		fmt.Sprintf("The create request did not receive a clear answer: %s\n\nLook in the Kimchi console before applying again. Terraform did not send the create request again.", secretErrorDetail(err.Error(), token)),
	)
}

func addImageRegistryUpdateError(diags *diag.Diagnostics, token string, err error) {
	var apiErr *kimchiapi.APIError
	if unclearAPIWrite(err) || !errors.As(err, &apiErr) {
		diags.AddError(
			"Registry change may have been applied",
			fmt.Sprintf("The update did not receive a clear answer: %s\n\nRunning Terraform again checks first. Terraform did not repeat the write.", secretErrorDetail(err.Error(), token)),
		)
		return
	}
	addImageRegistryAPIError(diags, "change", token, err)
}

func addImageRegistryAPIError(diags *diag.Diagnostics, action, token string, err error) {
	var apiErr *kimchiapi.APIError
	if !errors.As(err, &apiErr) {
		diags.AddError(fmt.Sprintf("Unable to %s registry", action), secretErrorDetail(err.Error(), token))
		return
	}

	switch apiErr.StatusCode {
	case http.StatusBadRequest:
		diags.AddError("Kimchi API rejected the registry", secretErrorDetail(apiBadRequestDetail(withoutImageErrorCode(apiErr)), token))
	case http.StatusUnauthorized:
		addAPIUnauthorized(diags)
	case http.StatusForbidden:
		diags.AddError("Not allowed to "+action+" this registry", imageRegistryForbiddenDetail)
	case http.StatusNotFound:
		diags.AddError("Registry not found", "The registry no longer exists. It may have been deleted outside Terraform. Run Terraform again.")
	case http.StatusConflict:
		if action == "create" {
			diags.AddError(
				"Registry is already connected",
				"A registry with this host or this name is already connected. Import it with `terraform import kimchi_image_registry.<name> <id>`, or choose another name.",
			)
			return
		}
		diags.AddError("Registry update conflicted", "The name may be taken by another registry, or somebody changed this one at the same moment. Run Terraform again.")
	case http.StatusTooManyRequests:
		diags.AddError("Too many registry requests", secretErrorDetail(apiErr.Message, token))
	default:
		diags.AddError(fmt.Sprintf("Kimchi API error (status %d)", apiErr.StatusCode), secretErrorDetail(apiErr.Message, token))
	}
}
