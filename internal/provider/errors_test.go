package provider

import (
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestAddAPIError(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name            string
		action          string
		resourceName    string
		err             error
		wantSummary     string
		wantDetailParts []string
	}{
		{
			name:         "bad request with violations",
			action:       "create",
			resourceName: "backend",
			err: &kimchiapi.APIError{
				StatusCode: 400,
				Message:    "invalid template",
				FieldViolations: []kimchiapi.FieldViolation{
					{Field: "spec.resources.cpu", Description: "must be positive"},
					{Field: "spec.files", Description: "too many entries"},
				},
			},
			wantSummary:     "Kimchi API rejected",
			wantDetailParts: []string{"invalid template", "spec.resources.cpu", "must be positive", "spec.files", "too many entries"},
		},
		{
			name:            "unauthorized",
			action:          "read",
			resourceName:    "backend",
			err:             &kimchiapi.APIError{StatusCode: 401, Message: "unauthenticated"},
			wantSummary:     "API key was not accepted",
			wantDetailParts: []string{"api_key", "KIMCHI_API_KEY"},
		},
		{
			name:            "forbidden create",
			action:          "create",
			resourceName:    "backend",
			err:             &kimchiapi.APIError{StatusCode: 403, Message: "Forbidden"},
			wantSummary:     "Not allowed to create",
			wantDetailParts: []string{"role of the API key", "create workspace templates", "Access control > Service accounts", "a new one is a Viewer", "Member is enough."},
		},
		{
			name:            "forbidden update",
			action:          "update",
			resourceName:    "backend",
			err:             &kimchiapi.APIError{StatusCode: 403, Message: "Forbidden"},
			wantSummary:     "Not allowed to change",
			wantDetailParts: []string{"person or service account", "organization owner", "can change it", "someone else with a lower role", "another organization", "Access control > Service accounts", "a new one is a Viewer", "Member is enough for what it creates itself", "Owner also covers what others created"},
		},
		{
			name:            "forbidden delete",
			action:          "delete",
			resourceName:    "backend",
			err:             &kimchiapi.APIError{StatusCode: 403, Message: "Forbidden"},
			wantSummary:     "Not allowed to delete",
			wantDetailParts: []string{"person or service account", "organization owner", "can delete it", "someone else with a lower role", "another organization", "Access control > Service accounts", "a new one is a Viewer", "Member is enough for what it creates itself", "Owner also covers what others created"},
		},
		{
			name:            "conflict on create",
			action:          "create",
			resourceName:    "backend",
			err:             &kimchiapi.APIError{StatusCode: 409, Message: "name already used"},
			wantSummary:     "name already exists",
			wantDetailParts: []string{"backend", "terraform import", "different name"},
		},
		{
			name:            "transport error",
			action:          "read",
			resourceName:    "backend",
			err:             &kimchiapi.TransportError{Method: "GET", URL: "https://api.kimchi.dev", Err: errTest},
			wantSummary:     "Unable to read",
			wantDetailParts: []string{"GET", "api.kimchi.dev"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var diags diag.Diagnostics
			addAPIError(&diags, tc.action, tc.resourceName, tc.err)
			if !diags.HasError() {
				t.Fatal("expected an error diagnostic")
			}
			got := diags.Errors()[0]
			if !strings.Contains(got.Summary(), tc.wantSummary) {
				t.Errorf("summary %q does not contain %q", got.Summary(), tc.wantSummary)
			}
			for _, part := range tc.wantDetailParts {
				if !strings.Contains(got.Detail(), part) {
					t.Errorf("detail %q does not contain %q", got.Detail(), part)
				}
			}
		})
	}
}

type testError struct{}

func (testError) Error() string { return "boom" }

var errTest error = testError{}
