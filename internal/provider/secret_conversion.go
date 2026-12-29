package provider

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const defaultSecretHeaderFormat = "Bearer {}"

var (
	secretHeaderAttrTypes = map[string]attr.Type{
		"name":   types.StringType,
		"format": types.StringType,
	}
	secretBasicAuthAttrTypes = map[string]attr.Type{
		"username": types.StringType,
	}
	secretQueryParameterAttrTypes = map[string]attr.Type{
		"name": types.StringType,
	}
)

type secretModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Host           types.String `tfsdk:"host"`
	Value          types.String `tfsdk:"value"`
	AvailableTo    types.String `tfsdk:"available_to"`
	Header         types.Object `tfsdk:"header"`
	BasicAuth      types.Object `tfsdk:"basic_auth"`
	QueryParameter types.Object `tfsdk:"query_parameter"`
	ValueUpdatedAt types.String `tfsdk:"value_updated_at"`
}

type secretHeaderModel struct {
	Name   types.String `tfsdk:"name"`
	Format types.String `tfsdk:"format"`
}

type secretBasicAuthModel struct {
	Username types.String `tfsdk:"username"`
}

type secretQueryParameterModel struct {
	Name types.String `tfsdk:"name"`
}

func validateSecretName(value string) error {
	if n := utf8.RuneCountInString(value); n < 1 || n > 255 {
		return fmt.Errorf("must be between 1 and 255 characters long")
	}
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("must contain at least one character that is not a space")
	}
	return nil
}

func validateSecretHost(value string) error {
	if n := utf8.RuneCountInString(value); n < 1 || n > 255 {
		return fmt.Errorf("must be between 1 and 255 characters long")
	}
	if value != strings.ToLower(value) {
		return fmt.Errorf("use lowercase letters because the API would lower-case them")
	}
	if strings.ContainsFunc(value, unicode.IsSpace) {
		return fmt.Errorf("remove spaces and enter only a host name, such as api.example.com")
	}
	if strings.Contains(value, "://") {
		return fmt.Errorf("remove the URL scheme and enter only a host name, such as api.example.com")
	}
	if strings.Contains(value, ":") {
		return fmt.Errorf("remove the port and enter only a host name, such as api.example.com")
	}
	if strings.Contains(value, "/") {
		return fmt.Errorf("remove the path and enter only a host name, such as api.example.com")
	}
	if strings.Contains(value, "*") && (!strings.HasPrefix(value, "*.") || strings.Count(value, "*") != 1 || len(value) == 2) {
		return fmt.Errorf("use * only at the beginning, followed by a dot, as in *.example.com")
	}
	return nil
}

func validateSecretValue(value string) error {
	if n := utf8.RuneCountInString(value); n < 1 || n > 4096 {
		return fmt.Errorf("must be between 1 and 4096 characters long")
	}
	return nil
}

func validateSecretAvailableTo(value string) error {
	if value != "organization" && value != "me" {
		return fmt.Errorf("must be either %q or %q", "organization", "me")
	}
	return nil
}

func validateSecretRequiredName(value string) error {
	if value == "" {
		return fmt.Errorf("must not be empty")
	}
	return nil
}

func validateSecretHeaderFormat(value string) error {
	if strings.Count(value, "{}") != 1 {
		return fmt.Errorf("must contain {} exactly once")
	}
	return nil
}

func secretToAPI(ctx context.Context, model secretModel) (kimchiapi.InjectionConfig, diag.Diagnostics) {
	var diags diag.Diagnostics
	injection := kimchiapi.InjectionConfig{}

	if !model.Header.IsNull() && !model.Header.IsUnknown() {
		var header secretHeaderModel
		diags.Append(model.Header.As(ctx, &header, basetypes.ObjectAsOptions{})...)
		name := header.Name.ValueString()
		format := defaultSecretHeaderFormat
		if !header.Format.IsNull() && !header.Format.IsUnknown() {
			format = header.Format.ValueString()
		}
		injection.Header = &kimchiapi.HeaderInjection{HeaderName: &name, Pattern: &format}
	}
	if !model.BasicAuth.IsNull() && !model.BasicAuth.IsUnknown() {
		var basicAuth secretBasicAuthModel
		diags.Append(model.BasicAuth.As(ctx, &basicAuth, basetypes.ObjectAsOptions{})...)
		username := basicAuth.Username.ValueString()
		injection.BasicAuth = &kimchiapi.BasicAuthInjection{Username: &username}
	}
	if !model.QueryParameter.IsNull() && !model.QueryParameter.IsUnknown() {
		var query secretQueryParameterModel
		diags.Append(model.QueryParameter.As(ctx, &query, basetypes.ObjectAsOptions{})...)
		name := query.Name.ValueString()
		injection.QueryParam = &kimchiapi.QueryParamInjection{QueryParam: &name}
	}
	return injection, diags
}

func secretMappings(organizationID, availableTo, creatorID string) *[]kimchiapi.ScopeMapping {
	scopeType := kimchiapi.SCOPETYPEUSER
	scopeID := creatorID
	if availableTo == "organization" {
		scopeType = kimchiapi.SCOPETYPEORGANIZATION
		scopeID = organizationID
	}
	mappings := []kimchiapi.ScopeMapping{{ScopeType: scopeType, ScopeId: scopeID}}
	return &mappings
}

func secretModelFromAPI(secret *kimchiapi.Secret, prior secretModel) secretModel {
	model := prior
	model.ID = secretStringValue(secret.Id)
	model.Name = secretStringValue(secret.Name)
	model.Host = secretStringValue(secret.HostPattern)
	model.Value = types.StringNull()
	model.ValueUpdatedAt = prior.ValueUpdatedAt
	model.AvailableTo = types.StringValue("me")
	if secret.Mappings != nil {
		for _, mapping := range *secret.Mappings {
			if mapping.ScopeType == kimchiapi.SCOPETYPEORGANIZATION {
				model.AvailableTo = types.StringValue("organization")
				break
			}
		}
	}

	model.Header = types.ObjectNull(secretHeaderAttrTypes)
	model.BasicAuth = types.ObjectNull(secretBasicAuthAttrTypes)
	model.QueryParameter = types.ObjectNull(secretQueryParameterAttrTypes)
	switch {
	case secret.Injection.Header != nil:
		format := secret.Injection.Header.Pattern
		if format == nil {
			defaultFormat := defaultSecretHeaderFormat
			format = &defaultFormat
		}
		model.Header = types.ObjectValueMust(secretHeaderAttrTypes, map[string]attr.Value{
			"name":   secretStringValue(secret.Injection.Header.HeaderName),
			"format": secretStringValue(format),
		})
	case secret.Injection.BasicAuth != nil:
		model.BasicAuth = types.ObjectValueMust(secretBasicAuthAttrTypes, map[string]attr.Value{
			"username": secretStringValue(secret.Injection.BasicAuth.Username),
		})
	case secret.Injection.QueryParam != nil:
		model.QueryParameter = types.ObjectValueMust(secretQueryParameterAttrTypes, map[string]attr.Value{
			"name": secretStringValue(secret.Injection.QueryParam.QueryParam),
		})
	}
	return model
}

func secretSupportsInjection(secret *kimchiapi.Secret) bool {
	return secret.Injection.Header != nil || secret.Injection.BasicAuth != nil || secret.Injection.QueryParam != nil
}

func secretUpdateTime(secret *kimchiapi.Secret) types.String {
	if secret.UpdateTime == nil {
		return types.StringNull()
	}
	return types.StringValue(secret.UpdateTime.Format(time.RFC3339Nano))
}

func secretStringValue(value *string) types.String {
	if value == nil {
		return types.StringNull()
	}
	return types.StringValue(*value)
}
