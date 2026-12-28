package provider

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"k8s.io/apimachinery/pkg/api/resource"
)

var (
	namePattern                      = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	packagePattern                   = regexp.MustCompile(`^([a-z0-9]+:)?[a-zA-Z0-9@][a-zA-Z0-9._/-]*(@(latest|[0-9][0-9A-Za-z.*+_-]*))?$`)
	packageVersionWithoutToolPattern = regexp.MustCompile(`^([a-z0-9]+:)?@(latest|[0-9]).*$`)

	oneMi  = resource.MustParse("1Mi")
	fourGi = resource.MustParse("4Gi")
)

type stringValidator struct {
	summary  string
	validate func(string) error
}

func (v stringValidator) Description(context.Context) string {
	return v.summary
}

func (v stringValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v stringValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := v.validate(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, v.summary, err.Error())
	}
}

func validateName(value string) error {
	if len(value) < 1 || len(value) > 63 {
		return fmt.Errorf("must be between 1 and 63 characters long")
	}
	if !namePattern.MatchString(value) {
		return fmt.Errorf("must start and end with a lowercase letter or digit and contain only lowercase letters, digits, dots and dashes")
	}
	return nil
}

func validatePackage(value string) error {
	if n := utf8.RuneCountInString(value); n < 1 || n > 128 {
		return fmt.Errorf("must be between 1 and 128 characters long")
	}
	if packageVersionWithoutToolPattern.MatchString(value) || !packagePattern.MatchString(value) {
		return fmt.Errorf("must have the form [registry:]tool[@version], for example \"jq\", \"node@22\" or \"npm:typescript-language-server@0.12.0\"")
	}
	return nil
}

func validateLowercase(value string) error {
	if value == "" {
		return fmt.Errorf("must not be empty")
	}
	if value != strings.ToLower(value) {
		return fmt.Errorf("must be lowercase")
	}
	return nil
}

func validateCPU(value string) error {
	return validateQuantity(value, "cpu", "greater than 0", func(q resource.Quantity) bool {
		return q.Sign() > 0
	})
}

func validateMemory(value string) error {
	return validateQuantity(value, "memory", "at least 1Mi", func(q resource.Quantity) bool {
		return q.Cmp(oneMi) >= 0
	})
}

func validateStorage(value string) error {
	return validateQuantity(value, "storage", "at least 4Gi", func(q resource.Quantity) bool {
		return q.Cmp(fourGi) >= 0
	})
}

func validateQuantity(value, name, requirement string, ok func(resource.Quantity) bool) error {
	q, err := resource.ParseQuantity(value)
	if err != nil {
		return fmt.Errorf("must be a valid Kubernetes quantity such as \"500m\" or \"1Gi\"")
	}
	if !ok(q) {
		return fmt.Errorf("%s must be %s", name, requirement)
	}
	return nil
}

func validateKeepDeletedFor(value string) error {
	_, err := durationToAPI(value)
	return err
}

func validateMaxBytes(max int) func(string) error {
	return func(value string) error {
		if len(value) > max {
			return fmt.Errorf("must be at most %d bytes", max)
		}
		return nil
	}
}

func validateAPIURL(value string) error {
	u, err := url.Parse(value)
	if err != nil {
		return fmt.Errorf("must be a valid URL: %w", err)
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return fmt.Errorf("must use https (http is only allowed for localhost, 127.0.0.1 and [::1])")
	}
	if u.Host == "" {
		return fmt.Errorf("must include a host")
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return fmt.Errorf("must not include a query string or fragment")
	}
	if u.Scheme == "http" {
		switch strings.ToLower(u.Hostname()) {
		case "localhost", "127.0.0.1", "::1":
		default:
			return fmt.Errorf("plain http is only allowed for localhost, 127.0.0.1 and [::1]; use https for %s", u.Hostname())
		}
	}
	return nil
}
