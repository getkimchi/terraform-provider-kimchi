package provider

import (
	"net/http"
	"reflect"
	"testing"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestWithoutImageErrorCode(t *testing.T) {
	t.Parallel()
	apiErr := &kimchiapi.APIError{
		StatusCode: http.StatusBadRequest,
		Message:    "The registry rejected the credentials.",
		FieldViolations: []kimchiapi.FieldViolation{
			{Field: "error_code", Description: "IMAGE_ERROR_CODE_CREDENTIALS_REJECTED"},
			{Field: "username", Description: "Check the username."},
		},
	}
	original := &kimchiapi.APIError{
		StatusCode: http.StatusBadRequest,
		Message:    "The registry rejected the credentials.",
		FieldViolations: []kimchiapi.FieldViolation{
			{Field: "error_code", Description: "IMAGE_ERROR_CODE_CREDENTIALS_REJECTED"},
			{Field: "username", Description: "Check the username."},
		},
	}

	filtered := withoutImageErrorCode(apiErr)
	want := &kimchiapi.APIError{
		StatusCode: http.StatusBadRequest,
		Message:    "The registry rejected the credentials.",
		FieldViolations: []kimchiapi.FieldViolation{
			{Field: "username", Description: "Check the username."},
		},
	}
	if filtered == apiErr || !reflect.DeepEqual(filtered, want) {
		t.Fatalf("filtered error = %#v, want %#v", filtered, want)
	}
	if !reflect.DeepEqual(apiErr, original) {
		t.Fatalf("input was changed: got %#v, want %#v", apiErr, original)
	}
}
