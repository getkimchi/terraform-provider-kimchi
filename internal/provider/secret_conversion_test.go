package provider

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestSecretValidators(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		value   string
		valid   bool
		check   func(string) error
		message string
	}{
		{name: "name", value: " a name ", valid: true, check: validateSecretName},
		{name: "name spaces", value: " \t", check: validateSecretName, message: "not a space"},
		{name: "name empty", value: "", check: validateSecretName, message: "between 1 and 255"},
		{name: "name too long", value: strings.Repeat("é", 256), check: validateSecretName, message: "between 1 and 255"},
		{name: "host", value: "api.example.com", valid: true, check: validateSecretHost},
		{name: "wildcard", value: "*.example.com", valid: true, check: validateSecretHost},
		{name: "uppercase", value: "API.example.com", check: validateSecretHost, message: "lowercase"},
		{name: "scheme", value: "https://api.example.com", check: validateSecretHost, message: "scheme"},
		{name: "port", value: "api.example.com:443", check: validateSecretHost, message: "port"},
		{name: "path", value: "api.example.com/v1", check: validateSecretHost, message: "path"},
		{name: "space", value: "api .example.com", check: validateSecretHost, message: "spaces"},
		{name: "star", value: "*", check: validateSecretHost, message: "beginning"},
		{name: "middle star", value: "api.*.example.com", check: validateSecretHost, message: "beginning"},
		{name: "two stars", value: "*.example.*", check: validateSecretHost, message: "beginning"},
		{name: "other host punctuation left to API", value: "localhost", valid: true, check: validateSecretHost},
		{name: "value", value: strings.Repeat("é", 4096), valid: true, check: validateSecretValue},
		{name: "value empty", value: "", check: validateSecretValue, message: "between 1 and 4096"},
		{name: "value too long", value: strings.Repeat("é", 4097), check: validateSecretValue, message: "between 1 and 4096"},
		{name: "organization", value: "organization", valid: true, check: validateSecretAvailableTo},
		{name: "me", value: "me", valid: true, check: validateSecretAvailableTo},
		{name: "other scope", value: "everyone", check: validateSecretAvailableTo, message: "organization"},
		{name: "format", value: "Token {}", valid: true, check: validateSecretHeaderFormat},
		{name: "format missing", value: "Bearer", check: validateSecretHeaderFormat, message: "exactly once"},
		{name: "format repeated", value: "{} {}", check: validateSecretHeaderFormat, message: "exactly once"},
		{name: "required nested name", value: "Authorization", valid: true, check: validateSecretRequiredName},
		{name: "empty nested name", value: "", check: validateSecretRequiredName, message: "empty"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.check(test.value)
			if test.valid && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !test.valid && (err == nil || !strings.Contains(err.Error(), test.message)) {
				t.Fatalf("error = %v, want text %q", err, test.message)
			}
		})
	}
}

func TestSecretLineBreaks(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name     string
		value    string
		contains bool
		trailing bool
	}{
		{name: "empty"},
		{name: "plain", value: "plain"},
		{name: "line feed in middle", value: "one\ntwo", contains: true},
		{name: "carriage return in middle", value: "one\rtwo", contains: true},
		{name: "trailing line feed", value: "one\n", contains: true, trailing: true},
		{name: "trailing carriage return", value: "one\r", contains: true, trailing: true},
		{name: "only line feed", value: "\n", contains: true, trailing: true},
		{name: "only carriage return", value: "\r", contains: true, trailing: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := containsLineBreak(test.value); got != test.contains {
				t.Errorf("containsLineBreak(%q) = %t, want %t", test.value, got, test.contains)
			}
			if got := hasTrailingLineBreak(test.value); got != test.trailing {
				t.Errorf("hasTrailingLineBreak(%q) = %t, want %t", test.value, got, test.trailing)
			}
		})
	}
}

func TestSecretToAPI(t *testing.T) {
	t.Parallel()
	name := "Authorization"
	model := secretModel{
		Header: types.ObjectValueMust(secretHeaderAttrTypes, map[string]attr.Value{
			"name":   types.StringValue(name),
			"format": types.StringNull(),
		}),
		BasicAuth:      types.ObjectNull(secretBasicAuthAttrTypes),
		QueryParameter: types.ObjectNull(secretQueryParameterAttrTypes),
	}
	injection, diags := secretToAPI(context.Background(), model)
	if diags.HasError() || injection.Header == nil || injection.Header.HeaderName == nil || *injection.Header.HeaderName != name || injection.Header.Pattern == nil || *injection.Header.Pattern != defaultSecretHeaderFormat {
		t.Fatalf("injection = %#v, diagnostics = %#v", injection, diags)
	}

	mappings := secretMappings("org1", "organization", "user1")
	if mappings == nil || len(*mappings) != 1 || (*mappings)[0].ScopeType != kimchiapi.SCOPETYPEORGANIZATION || (*mappings)[0].ScopeId != "org1" {
		t.Fatalf("organization mappings = %#v", mappings)
	}
	mappings = secretMappings("org1", "me", "user1")
	if mappings == nil || len(*mappings) != 1 || (*mappings)[0].ScopeType != kimchiapi.SCOPETYPEUSER || (*mappings)[0].ScopeId != "user1" {
		t.Fatalf("user mappings = %#v", mappings)
	}
}

func TestSecretModelFromAPI(t *testing.T) {
	t.Parallel()
	id, name, host, username, parameter, headerName, pattern := "id1", "name", "api.example.com", "user", "token", "Authorization", "Token {}"
	patternMissing := ""
	for _, test := range []struct {
		name      string
		injection kimchiapi.InjectionConfig
		check     func(secretModel) bool
	}{
		{name: "header", injection: kimchiapi.InjectionConfig{Header: &kimchiapi.HeaderInjection{HeaderName: &headerName, Pattern: &pattern}}, check: func(m secretModel) bool {
			return !m.Header.IsNull() && m.Header.Attributes()["format"].Equal(types.StringValue(pattern))
		}},
		{name: "header default", injection: kimchiapi.InjectionConfig{Header: &kimchiapi.HeaderInjection{HeaderName: &headerName}}, check: func(m secretModel) bool {
			return m.Header.Attributes()["format"].Equal(types.StringValue(defaultSecretHeaderFormat))
		}},
		{name: "basic", injection: kimchiapi.InjectionConfig{BasicAuth: &kimchiapi.BasicAuthInjection{Username: &username}}, check: func(m secretModel) bool {
			return !m.BasicAuth.IsNull() && m.Header.IsNull() && m.QueryParameter.IsNull()
		}},
		{name: "query", injection: kimchiapi.InjectionConfig{QueryParam: &kimchiapi.QueryParamInjection{QueryParam: &parameter}}, check: func(m secretModel) bool {
			return !m.QueryParameter.IsNull() && m.Header.IsNull() && m.BasicAuth.IsNull()
		}},
		{name: "unsupported", injection: kimchiapi.InjectionConfig{EnvVar: &kimchiapi.EnvVarInjection{EnvVar: &patternMissing}}, check: func(m secretModel) bool {
			return m.Header.IsNull() && m.BasicAuth.IsNull() && m.QueryParameter.IsNull()
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			secret := &kimchiapi.Secret{
				Id: &id, Name: &name, HostPattern: &host, Injection: test.injection,
				Mappings: &[]kimchiapi.ScopeMapping{{ScopeType: kimchiapi.SCOPETYPEORGANIZATION, ScopeId: "org1"}},
			}
			model := secretModelFromAPI(secret, secretModel{})
			if model.ID.ValueString() != id || model.Name.ValueString() != name || model.Host.ValueString() != host || model.AvailableTo.ValueString() != "organization" || !model.Value.IsNull() || !test.check(model) {
				t.Fatalf("model = %#v", model)
			}
			if !secretSupportsInjection(secret) && test.name != "unsupported" {
				t.Fatal("supported injection was not recognised")
			}
		})
	}

	update := time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.UTC)
	if got := secretUpdateTime(&kimchiapi.Secret{UpdateTime: &update}); got.ValueString() != "2026-01-02T03:04:05.123456789Z" {
		t.Fatalf("update time = %q", got.ValueString())
	}
}
