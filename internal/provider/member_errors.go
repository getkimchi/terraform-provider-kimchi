package provider

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const memberForbiddenDetail = "Only an organization owner can manage people. The API key belongs to someone with a lower role or to another organization."

func addMemberAPIError(diags *diag.Diagnostics, action string, err error) {
	summary := "Unable to " + action + " member"
	forbiddenSummary := "Not allowed to " + action + " member"
	switch action {
	case "read members":
		summary = "Unable to read members"
	case "give a role to", "change a role binding for", "remove a role binding for":
		summary = "Unable to change this member's role"
		forbiddenSummary = "Not allowed to change this member's role"
	case "cancel invitation for":
		summary = "Unable to cancel this member's invitation"
		forbiddenSummary = "Not allowed to cancel this member's invitation"
	case "remove":
		summary = "Unable to remove this member"
		forbiddenSummary = "Not allowed to remove this member"
	}
	switch apiErrorStatus(err) {
	case http.StatusUnauthorized:
		addAPIUnauthorized(diags)
	case http.StatusForbidden:
		diags.AddError(forbiddenSummary, memberForbiddenDetail)
	case http.StatusBadRequest:
		var apiErr *kimchiapi.APIError
		if errors.As(err, &apiErr) {
			addAPIBadRequest(diags, "Kimchi API rejected the member change", apiErr)
			return
		}
		fallthrough
	default:
		diags.AddError(summary, safeMemberError(err))
	}
}

func safeMemberError(err error) string {
	var apiErr *kimchiapi.APIError
	if errors.As(err, &apiErr) && looksLikeHTML(apiErr.Message) {
		return fmt.Sprintf("kimchi API error (status %d): %s", apiErr.StatusCode, http.StatusText(apiErr.StatusCode))
	}
	return err.Error()
}

func looksLikeHTML(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	return strings.HasPrefix(value, "<!doctype html") || strings.HasPrefix(value, "<html")
}

func addMemberUnclearWrite(diags *diag.Diagnostics, err error) {
	diags.AddError("Member change may have been applied", fmt.Sprintf("The write did not receive a clear answer: %v\n\nThe change may have been made. Running Terraform again reads the current state before trying anything else. Terraform did not repeat the write.", safeMemberError(err)))
}
