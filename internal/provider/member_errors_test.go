package provider

import (
	"net/http"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestMemberErrorActionSummaries(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		action  string
		status  int
		summary string
	}{
		{name: "grant role", action: "give a role to", status: http.StatusInternalServerError, summary: "Unable to change this member's role"},
		{name: "change role binding", action: "change a role binding for", status: http.StatusInternalServerError, summary: "Unable to change this member's role"},
		{name: "remove role binding", action: "remove a role binding for", status: http.StatusInternalServerError, summary: "Unable to change this member's role"},
		{name: "cancel invitation", action: "cancel invitation for", status: http.StatusInternalServerError, summary: "Unable to cancel this member's invitation"},
		{name: "remove member", action: "remove", status: http.StatusInternalServerError, summary: "Unable to remove this member"},
		{name: "grant role forbidden", action: "give a role to", status: http.StatusForbidden, summary: "Not allowed to change this member's role"},
		{name: "change role binding forbidden", action: "change a role binding for", status: http.StatusForbidden, summary: "Not allowed to change this member's role"},
		{name: "remove role binding forbidden", action: "remove a role binding for", status: http.StatusForbidden, summary: "Not allowed to change this member's role"},
		{name: "cancel invitation forbidden", action: "cancel invitation for", status: http.StatusForbidden, summary: "Not allowed to cancel this member's invitation"},
		{name: "remove member forbidden", action: "remove", status: http.StatusForbidden, summary: "Not allowed to remove this member"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var diagnostics diag.Diagnostics
			addMemberAPIError(&diagnostics, test.action, &kimchiapi.APIError{StatusCode: test.status, Message: "test error"})
			if len(diagnostics) != 1 || diagnostics[0].Summary() != test.summary {
				t.Fatalf("diagnostics = %#v, want summary %q", diagnostics, test.summary)
			}
		})
	}
}
