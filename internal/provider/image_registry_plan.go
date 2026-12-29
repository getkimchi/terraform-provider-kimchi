package provider

import (
	"context"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

const (
	imageRegistryChangedElsewhereSummary = "Registry was changed outside Terraform"
	imageRegistryChangedElsewhereDetail  = "Terraform cannot see whether the token changed, so it sends the configured token again."
)

func (r *imageRegistryResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() || req.State.Raw.IsNull() {
		return
	}

	var plan, state, config imageRegistryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	config.Token = trimImageRegistryToken(config.Token)
	private := getSecretPrivate(ctx, req.Private)
	if private.ChangedElsewhere {
		resp.Diagnostics.AddAttributeWarning(path.Root("token"), imageRegistryChangedElsewhereSummary, imageRegistryChangedElsewhereDetail)
	}
	if imageRegistryFullChange(plan, state, config.Token, private) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("token_updated_at"), types.StringUnknown())...)
	}
}
