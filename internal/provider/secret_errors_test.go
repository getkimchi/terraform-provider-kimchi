package provider

import (
	"errors"
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestSecretErrorsWithholdValue(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name        string
		err         error
		wantSummary string
	}{
		{
			name: "field violation",
			err: &kimchiapi.APIError{
				StatusCode: http.StatusBadRequest,
				Message:    "The request is invalid.",
				FieldViolations: []kimchiapi.FieldViolation{{
					Field: "secret.value", Description: "The value recognizable-value was rejected.",
				}},
			},
			wantSummary: "Kimchi API rejected the secret",
		},
		{
			name:        "error without API response",
			err:         errors.New("request failed with recognizable-value"),
			wantSummary: "Unable to change secret",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			var diags diag.Diagnostics
			addSecretAPIError(&diags, "change", "recognizable-value", test.err)
			if len(diags) != 1 || diags[0].Summary() != test.wantSummary || diags[0].Detail() != secretWithheldValueDetail {
				t.Fatalf("diagnostics = %#v", diags)
			}
		})
	}
}

func TestSecretForbiddenErrors(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		action      string
		wantSummary string
		wantDetail  string
	}{
		{
			action:      "create",
			wantSummary: "Not allowed to create a secret",
			wantDetail:  forbiddenCreateDetail("secrets"),
		},
		{
			action:      "read",
			wantSummary: "Not allowed to read this secret",
			wantDetail:  "The API key may belong to another organization, or its role may not allow reading secrets.",
		},
		{
			action:      "change",
			wantSummary: "Not allowed to change this secret",
			wantDetail:  "Only the person or service account that created the secret can change it; an organization owner cannot. Run Terraform with the API key of its creator. A service account also needs a role that allows it: a new one is a Viewer, and Member is enough.",
		},
		{
			action:      "delete",
			wantSummary: "Not allowed to delete this secret",
			wantDetail:  "Only the person or service account that created the secret can delete it; an organization owner cannot. Run Terraform with the API key of its creator. A service account also needs a role that allows it: a new one is a Viewer, and Member is enough.",
		},
	} {
		t.Run(test.action, func(t *testing.T) {
			var diags diag.Diagnostics
			addSecretAPIError(&diags, test.action, "", &kimchiapi.APIError{StatusCode: http.StatusForbidden})
			if len(diags) != 1 || diags[0].Summary() != test.wantSummary || diags[0].Detail() != test.wantDetail {
				t.Fatalf("diagnostics = %#v", diags)
			}
		})
	}
}

func TestSecretErrorsShowAnswerWithoutValue(t *testing.T) {
	t.Parallel()
	apiErr := &kimchiapi.APIError{
		StatusCode: http.StatusBadRequest,
		Message:    "The request is invalid.",
		FieldViolations: []kimchiapi.FieldViolation{
			{Field: "secret.host", Description: "The host is invalid."},
			{Description: "Choose a supported injection kind."},
		},
	}
	var diags diag.Diagnostics
	addSecretAPIError(&diags, "change", "recognizable-value", apiErr)
	wantDetail := "The request is invalid.\nField violations:\n- secret.host: The host is invalid.\n- Choose a supported injection kind."
	if len(diags) != 1 || diags[0].Summary() != "Kimchi API rejected the secret" || diags[0].Detail() != wantDetail {
		t.Fatalf("API diagnostics = %#v", diags)
	}

	diags = nil
	plainErr := errors.New("the connection failed")
	addSecretAPIError(&diags, "change", "recognizable-value", plainErr)
	if len(diags) != 1 || diags[0].Summary() != "Unable to change secret" || diags[0].Detail() != plainErr.Error() {
		t.Fatalf("plain error diagnostics = %#v", diags)
	}
}
