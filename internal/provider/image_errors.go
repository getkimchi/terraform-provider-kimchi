package provider

import "github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"

func withoutImageErrorCode(apiErr *kimchiapi.APIError) *kimchiapi.APIError {
	filtered := *apiErr
	filtered.FieldViolations = make([]kimchiapi.FieldViolation, 0, len(apiErr.FieldViolations))
	for _, violation := range apiErr.FieldViolations {
		if violation.Field != "error_code" {
			filtered.FieldViolations = append(filtered.FieldViolations, violation)
		}
	}
	return &filtered
}
