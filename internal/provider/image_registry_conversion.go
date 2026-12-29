package provider

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

type imageRegistryModel struct {
	ID             types.String `tfsdk:"id"`
	Name           types.String `tfsdk:"name"`
	Host           types.String `tfsdk:"host"`
	Username       types.String `tfsdk:"username"`
	Token          types.String `tfsdk:"token"`
	TokenUpdatedAt types.String `tfsdk:"token_updated_at"`
}

func validateImageRegistryTrimmedString(value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("must not be blank")
	}
	if value != strings.TrimSpace(value) {
		return fmt.Errorf("remove white space at the start or end and write the trimmed value")
	}
	if utf8.RuneCountInString(value) > 255 {
		return fmt.Errorf("must be at most 255 characters long")
	}
	return nil
}

func validateImageRegistryToken(value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("must not be blank")
	}
	if utf8.RuneCountInString(value) > 8192 {
		return fmt.Errorf("must be at most 8192 characters long")
	}
	return nil
}

func trimImageRegistryToken(value types.String) types.String {
	if value.IsNull() || value.IsUnknown() {
		return value
	}
	return types.StringValue(strings.TrimSpace(value.ValueString()))
}

func validateImageRegistryHost(value string) error {
	if value == "" {
		return fmt.Errorf("must not be empty")
	}
	if utf8.RuneCountInString(value) > 255 {
		return fmt.Errorf("must be at most 255 characters long")
	}
	if value != strings.ToLower(value) {
		return fmt.Errorf("write the host in lower case, for example registry.example.com")
	}
	if strings.ContainsFunc(value, unicode.IsSpace) {
		return fmt.Errorf("remove all white space and write only a host name, such as registry.example.com")
	}
	if strings.Contains(value, "://") {
		return fmt.Errorf("remove the scheme; write registry.example.com instead of https://registry.example.com")
	}
	if strings.Contains(value, "/") {
		return fmt.Errorf("remove the path and write only the host name, such as registry.example.com")
	}
	if strings.HasSuffix(value, ":443") {
		return fmt.Errorf("remove :443 and write the host without that port, such as registry.example.com")
	}
	if strings.HasSuffix(value, ".") {
		return fmt.Errorf("remove the final dot; write %q instead", "registry.example.com")
	}
	return nil
}

func canonicalImageRegistryHost(host string) string {
	if host == "docker.io" {
		return "index.docker.io"
	}
	return host
}

func sameImageRegistryHost(first, second string) bool {
	return canonicalImageRegistryHost(first) == canonicalImageRegistryHost(second)
}

type imageRegistryHostReplacement struct{}

func (imageRegistryHostReplacement) Description(context.Context) string {
	return "Changing to another registry host replaces the connection."
}

func (m imageRegistryHostReplacement) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (imageRegistryHostReplacement) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || req.StateValue.IsUnknown() || req.StateValue.IsNull() || req.PlanValue.IsNull() {
		return
	}
	if req.PlanValue.IsUnknown() {
		resp.RequiresReplace = true
		return
	}
	if sameImageRegistryHost(req.StateValue.ValueString(), req.PlanValue.ValueString()) {
		resp.PlanValue = req.StateValue
		return
	}
	resp.RequiresReplace = true
}

func imageRegistryModelFromAPI(registry *kimchiapi.ImageRegistry, prior imageRegistryModel) imageRegistryModel {
	model := prior
	model.ID = secretStringValue(registry.Id)
	model.Name = secretStringValue(registry.Name)
	model.Username = secretStringValue(registry.Username)
	model.Token = types.StringNull()
	model.Host = secretStringValue(registry.Host)
	if registry.Host != nil && !prior.Host.IsNull() && sameImageRegistryHost(*registry.Host, prior.Host.ValueString()) {
		model.Host = prior.Host
	}
	return model
}

func imageRegistryUpdateTime(registry *kimchiapi.ImageRegistry) types.String {
	if registry.UpdateTime == nil {
		return types.StringNull()
	}
	return types.StringValue(registry.UpdateTime.Format(time.RFC3339Nano))
}

// The answer to a create can have a finer time than later reads.
func sameImageRegistryUpdateTime(currentValue, privateValue string) bool {
	privateTime, err := time.Parse(time.RFC3339Nano, privateValue)
	if err != nil {
		return true
	}
	currentTime, err := time.Parse(time.RFC3339Nano, currentValue)
	if err != nil {
		return false
	}
	difference := currentTime.Sub(privateTime)
	return difference >= -time.Microsecond && difference <= time.Microsecond
}

func imageRegistryFullChange(plan, state imageRegistryModel, token types.String, private secretPrivateState) bool {
	return secretValueNeedsSending(token, private) || !plan.Username.Equal(state.Username)
}
