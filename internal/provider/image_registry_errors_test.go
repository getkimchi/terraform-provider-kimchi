package provider

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestImageRegistryBadRequestFiltersErrorCode(t *testing.T) {
	t.Parallel()
	var diags diag.Diagnostics
	addImageRegistryAPIError(&diags, "change", "secret-token", &kimchiapi.APIError{
		StatusCode: http.StatusBadRequest,
		Message:    "The registry rejected the credentials.",
		FieldViolations: []kimchiapi.FieldViolation{
			{Field: "error_code", Description: "IMAGE_ERROR_CODE_CREDENTIALS_REJECTED"},
			{Field: "username", Description: "Check the username."},
		},
	})
	want := "The registry rejected the credentials.\nField violations:\n- username: Check the username."
	if len(diags) != 1 || diags[0].Summary() != "Kimchi API rejected the registry" || diags[0].Detail() != want {
		t.Fatalf("diagnostics = %#v", diags)
	}
	if strings.Contains(diags[0].Detail(), "IMAGE_ERROR_CODE") {
		t.Fatalf("error code was shown: %#v", diags[0])
	}

	diags = nil
	addImageRegistryAPIError(&diags, "change", "", &kimchiapi.APIError{
		StatusCode: http.StatusBadRequest, Message: "Credentials rejected.",
		FieldViolations: []kimchiapi.FieldViolation{{Field: "error_code", Description: "hidden"}},
	})
	if strings.Contains(diags[0].Detail(), "Field violations") {
		t.Fatalf("empty violation section was shown: %#v", diags[0])
	}
}

func TestImageRegistryErrorsWithholdToken(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		call func(*diag.Diagnostics)
	}{
		{name: "400", call: func(diags *diag.Diagnostics) {
			addImageRegistryAPIError(diags, "create", "recognizable-token", &kimchiapi.APIError{StatusCode: 400, Message: "rejected recognizable-token"})
		}},
		{name: "429", call: func(diags *diag.Diagnostics) {
			addImageRegistryAPIError(diags, "create", "recognizable-token", &kimchiapi.APIError{StatusCode: 429, Message: "too many for recognizable-token"})
		}},
		{name: "unclear create", call: func(diags *diag.Diagnostics) {
			addImageRegistryUnclearCreateError(diags, "recognizable-token", errors.New("failed for recognizable-token"))
		}},
		{name: "unclear update", call: func(diags *diag.Diagnostics) {
			addImageRegistryUpdateError(diags, "recognizable-token", errors.New("failed for recognizable-token"))
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var diags diag.Diagnostics
			test.call(&diags)
			if len(diags) != 1 || strings.Contains(diags[0].Detail(), "recognizable-token") || diags[0].Detail() != "" && !strings.Contains(diags[0].Detail(), secretWithheldValueDetail) {
				t.Fatalf("diagnostics = %#v", diags)
			}
		})
	}
}

func TestImageRegistrySpecificErrors(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name        string
		action      string
		status      int
		message     string
		wantSummary string
		wantDetail  string
		exclude     string
	}{
		{name: "unauthorized", action: "read", status: 401, wantSummary: "Kimchi API key was not accepted", wantDetail: "KIMCHI_API_KEY"},
		{name: "forbidden", action: "delete", status: 403, wantSummary: "Not allowed to delete this registry", wantDetail: imageRegistryForbiddenDetail, exclude: "service account"},
		{name: "create conflict", action: "create", status: 409, message: "untrusted body", wantSummary: "Registry is already connected", wantDetail: "`terraform import kimchi_image_registry.<name> <id>`"},
		{name: "update conflict", action: "change", status: 409, message: "untrusted body", wantSummary: "Registry update conflicted", wantDetail: "Run Terraform again."},
		{name: "rate limit", action: "create", status: 429, message: "Too many calls at the moment. Wait and try again.", wantSummary: "Too many registry requests", wantDetail: "Too many calls at the moment."},
	} {
		t.Run(test.name, func(t *testing.T) {
			var diags diag.Diagnostics
			addImageRegistryAPIError(&diags, test.action, "", &kimchiapi.APIError{StatusCode: test.status, Message: test.message})
			if len(diags) != 1 || diags[0].Summary() != test.wantSummary || !strings.Contains(diags[0].Detail(), test.wantDetail) {
				t.Fatalf("diagnostics = %#v", diags)
			}
			if test.message == "untrusted body" && strings.Contains(diags[0].Detail(), test.message) {
				t.Fatalf("conflict depended on response body: %#v", diags[0])
			}
			if test.exclude != "" && strings.Contains(diags[0].Detail(), test.exclude) {
				t.Fatalf("forbidden explanation includes %q: %#v", test.exclude, diags[0])
			}
		})
	}
}

func TestImageRegistryUnclearWriteErrors(t *testing.T) {
	t.Parallel()
	var diags diag.Diagnostics
	addImageRegistryCreateError(&diags, "", &kimchiapi.TransportError{Method: "POST", URL: "https://example.com"})
	if len(diags) != 1 || diags[0].Summary() != "Registry may have been created" || !strings.Contains(diags[0].Detail(), "did not send the create request again") {
		t.Fatalf("create diagnostics = %#v", diags)
	}
	diags = nil
	addImageRegistryUpdateError(&diags, "", &kimchiapi.APIError{StatusCode: 503, Message: "unavailable"})
	if len(diags) != 1 || diags[0].Summary() != "Registry change may have been applied" || !strings.Contains(diags[0].Detail(), "Running Terraform again checks first") {
		t.Fatalf("update diagnostics = %#v", diags)
	}
}
