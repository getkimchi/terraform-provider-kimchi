package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	secretChangedElsewhereSummary = "Secret was changed outside Terraform"
	secretChangedElsewhereDetail  = "Terraform cannot see whether its value changed, so it sends the configured value again."
)

func (r *secretResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	var plan, state, config secretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	private := getSecretPrivate(ctx, req.Private)

	if private.ChangedElsewhere {
		resp.Diagnostics.AddAttributeWarning(path.Root("value"), secretChangedElsewhereSummary, secretChangedElsewhereDetail)
	}
	if secretMainChange(plan, state, config.Value, private) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("value_updated_at"), types.StringUnknown())...)
	}
}

func secretMainChange(plan, state secretModel, value types.String, private secretPrivateState) bool {
	return secretValueNeedsSending(value, private) || !plan.Name.Equal(state.Name) || !plan.Host.Equal(state.Host) ||
		!plan.Header.Equal(state.Header) || !plan.BasicAuth.Equal(state.BasicAuth) || !plan.QueryParameter.Equal(state.QueryParameter)
}

func (r *secretResource) ValidateConfig(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var config secretModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	kinds := 0
	unknownKind := false
	for _, kind := range []types.Object{config.Header, config.BasicAuth, config.QueryParameter} {
		if kind.IsUnknown() {
			unknownKind = true
		} else if !kind.IsNull() {
			kinds++
		}
	}
	if !unknownKind && kinds != 1 {
		resp.Diagnostics.AddError(
			"Choose exactly one secret injection kind",
			"Set exactly one of header, basic_auth or query_parameter. Terraform did not send a request.",
		)
	}

	if config.Value.IsNull() || config.Value.IsUnknown() {
		return
	}
	value := config.Value.ValueString()
	if !config.Header.IsNull() && !config.Header.IsUnknown() && (containsLineBreak(value)) {
		resp.Diagnostics.AddAttributeError(
			path.Root("value"),
			"A header secret cannot contain a line break",
			"Remove the line break from the value. For a value read from a file, use `trimspace(file(\"…\"))`. Terraform did not send a request.",
		)
		return
	}
	if !config.Header.IsUnknown() && config.Header.IsNull() && hasTrailingLineBreak(value) {
		resp.Diagnostics.AddAttributeWarning(
			path.Root("value"),
			"Secret value ends with a line break",
			"The line break is sent with the value and usually makes the login fail. Remove it from the value, for example with `trimspace(file(\"…\"))`.",
		)
	}
}

func containsLineBreak(value string) bool {
	for _, r := range value {
		if r == '\n' || r == '\r' {
			return true
		}
	}
	return false
}

func hasTrailingLineBreak(value string) bool {
	return len(value) > 0 && (value[len(value)-1] == '\n' || value[len(value)-1] == '\r')
}
