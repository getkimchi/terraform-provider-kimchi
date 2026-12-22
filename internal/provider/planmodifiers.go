package provider

import (
	"context"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// The empty-value modifiers preserve canonical empty values returned during
// import when configuration omits them. Non-empty omitted values still clear.
type emptyStringAsNull struct{}

func (m emptyStringAsNull) Description(context.Context) string {
	return "preserves an omitted empty string and clears a non-empty one"
}

func (m emptyStringAsNull) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m emptyStringAsNull) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if !req.ConfigValue.IsNull() {
		return
	}
	if req.State.Raw.IsNull() {
		resp.PlanValue = types.StringNull()
		return
	}
	if req.StateValue.IsUnknown() {
		return
	}
	if req.StateValue.IsNull() || req.StateValue.ValueString() == "" {
		resp.PlanValue = req.StateValue
	} else {
		resp.PlanValue = types.StringNull()
	}
}

type emptySetAsNull struct{}

func (m emptySetAsNull) Description(context.Context) string {
	return "preserves an omitted empty set and clears a non-empty one"
}

func (m emptySetAsNull) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m emptySetAsNull) PlanModifySet(_ context.Context, req planmodifier.SetRequest, resp *planmodifier.SetResponse) {
	if !req.ConfigValue.IsNull() {
		return
	}
	if req.State.Raw.IsNull() {
		resp.PlanValue = types.SetNull(types.StringType)
		return
	}
	if req.StateValue.IsUnknown() {
		return
	}
	if req.StateValue.IsNull() || len(req.StateValue.Elements()) == 0 {
		resp.PlanValue = req.StateValue
	} else {
		resp.PlanValue = types.SetNull(types.StringType)
	}
}

type emptyMapAsNull struct{}

func (m emptyMapAsNull) Description(context.Context) string {
	return "preserves an omitted empty map and clears a non-empty one"
}

func (m emptyMapAsNull) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m emptyMapAsNull) PlanModifyMap(_ context.Context, req planmodifier.MapRequest, resp *planmodifier.MapResponse) {
	if !req.ConfigValue.IsNull() {
		return
	}
	if req.State.Raw.IsNull() {
		resp.PlanValue = types.MapNull(types.StringType)
		return
	}
	if req.StateValue.IsUnknown() {
		return
	}
	if req.StateValue.IsNull() || len(req.StateValue.Elements()) == 0 {
		resp.PlanValue = req.StateValue
	} else {
		resp.PlanValue = types.MapNull(types.StringType)
	}
}

type sameQuantityAsState struct{}

func (m sameQuantityAsState) Description(context.Context) string {
	return "keeps the state spelling when the configured quantity has the same value"
}

func (m sameQuantityAsState) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m sameQuantityAsState) PlanModifyString(ctx context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() ||
		req.StateValue.IsNull() || req.StateValue.IsUnknown() {
		return
	}

	equal, diags := quantityStringValue(req.ConfigValue.ValueString()).StringSemanticEquals(ctx, quantityStringValue(req.StateValue.ValueString()))
	resp.Diagnostics.Append(diags...)
	if equal {
		resp.PlanValue = req.StateValue
	}
}

// sameDurationAsState keeps the spelling already in state when the configured
// duration is the same length of time. This lets an imported "168h" match a
// configuration written as "168h0m0s", and keeps the user's spelling in state.
type sameDurationAsState struct{}

func (m sameDurationAsState) Description(context.Context) string {
	return "keeps the state spelling when the configured duration is the same length of time"
}

func (m sameDurationAsState) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (m sameDurationAsState) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.ConfigValue.IsUnknown() || req.StateValue.IsUnknown() {
		return
	}

	if req.ConfigValue.IsNull() {
		resp.PlanValue = types.StringNull()
		return
	}

	if req.StateValue.IsNull() || req.ConfigValue.ValueString() == req.StateValue.ValueString() {
		return
	}

	configDuration, err := time.ParseDuration(req.ConfigValue.ValueString())
	if err != nil {
		return
	}
	stateDuration, err := time.ParseDuration(req.StateValue.ValueString())
	if err != nil {
		return
	}
	if configDuration == stateDuration {
		resp.PlanValue = req.StateValue
	}
}
