package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const secretWithheldValueDetail = "The API's answer is not shown because it repeats the secret value."

func addSecretCreateError(diags *diag.Diagnostics, name, value string, err error) {
	var apiErr *kimchiapi.APIError
	isAPIError := errors.As(err, &apiErr)
	if unclearAPIWrite(err) || !isAPIError {
		addSecretUnclearCreateError(diags, name, value, err)
		return
	}
	addSecretAPIError(diags, "create", value, err)
}

func addSecretUnclearCreateError(diags *diag.Diagnostics, name, value string, err error) {
	detail := secretErrorDetail(err.Error(), value)
	diags.AddError(
		"Secret may have been created",
		fmt.Sprintf("The create request did not receive a clear answer: %s\n\nSecret names are not unique, so a secret named %q may exist. Look in the Kimchi console before applying again. Terraform did not send the create request again.", detail, name),
	)
}

func addSecretChangeError(diags *diag.Diagnostics, value string, err error) {
	if unclearAPIWrite(err) {
		detail := secretErrorDetail(err.Error(), value)
		diags.AddError(
			"Secret change may have been applied",
			fmt.Sprintf("The change did not receive a clear answer: %s\n\nRunning Terraform again checks first. Terraform did not repeat the write.", detail),
		)
		return
	}
	addSecretAPIError(diags, "change", value, err)
}

func addSecretAPIError(diags *diag.Diagnostics, action, value string, err error) {
	var apiErr *kimchiapi.APIError
	if !errors.As(err, &apiErr) {
		diags.AddError(fmt.Sprintf("Unable to %s secret", action), secretErrorDetail(err.Error(), value))
		return
	}

	switch apiErr.StatusCode {
	case http.StatusBadRequest:
		diags.AddError("Kimchi API rejected the secret", secretErrorDetail(apiBadRequestDetail(apiErr), value))
	case http.StatusUnauthorized:
		addAPIUnauthorized(diags)
	case http.StatusForbidden:
		summary := "Not allowed to " + action + " this secret"
		if action == "create" {
			summary = "Not allowed to create a secret"
		}
		diags.AddError(summary, secretForbiddenDetail(action))
	case http.StatusNotFound:
		diags.AddError("Secret not found", "The secret no longer exists. It may have been deleted outside Terraform. Run Terraform again.")
	default:
		diags.AddError(fmt.Sprintf("Kimchi API error (status %d)", apiErr.StatusCode), secretErrorDetail(apiErr.Message, value))
	}
}

func secretForbiddenDetail(action string) string {
	switch action {
	case "create":
		return forbiddenCreateDetail("secrets")
	case "read":
		return "The API key may belong to another organization, or its role may not allow reading secrets."
	default:
		return fmt.Sprintf("Only the person or service account that created the secret can %s it; an organization owner cannot. Run Terraform with the API key of its creator. A service account also needs a role that allows it: a new one is a Viewer, and Member is enough.", action)
	}
}

func secretErrorDetail(text, value string) string {
	if secretTextRepeatsValue(text, value) {
		return secretWithheldValueDetail
	}
	return text
}

func secretTextRepeatsValue(text, value string) bool {
	if value == "" {
		return false
	}
	parts := []string{value}
	runes := []rune(value)
	if len(runes) > 8 {
		parts = append(parts, string(runes[:8]))
	}
	for _, part := range parts {
		if strings.Contains(text, part) {
			return true
		}
		encoded, _ := json.Marshal(part)
		if strings.Contains(text, string(encoded[1:len(encoded)-1])) {
			return true
		}
	}
	return false
}
