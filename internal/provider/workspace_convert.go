package provider

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	k8sresource "k8s.io/apimachinery/pkg/api/resource"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

var workspaceTemplateAttrTypes = map[string]attr.Type{
	"id":      types.StringType,
	"cpu":     quantityType{},
	"memory":  quantityType{},
	"storage": quantityType{},
	"network": types.ObjectType{AttrTypes: networkAttrTypes},
}

type workspaceModel struct {
	ID                types.String   `tfsdk:"id"`
	Name              types.String   `tfsdk:"name"`
	Template          types.Object   `tfsdk:"template"`
	IdleTimeout       types.String   `tfsdk:"idle_timeout"`
	AllowRestart      types.Bool     `tfsdk:"allow_restart"`
	DeletePermanently types.Bool     `tfsdk:"delete_permanently"`
	Timeouts          timeouts.Value `tfsdk:"timeouts"`
	Status            types.String   `tfsdk:"status"`
	URI               types.String   `tfsdk:"uri"`
}

func validateWorkspaceName(value string) error {
	if strings.TrimSpace(value) == "" {
		return fmt.Errorf("must contain at least one non-space character; leading and trailing spaces are otherwise preserved")
	}
	return nil
}

func validateTemplateID(value string) error {
	if !uuidPattern.MatchString(value) {
		return fmt.Errorf("must be the template's ID (UUID), not its name; pass the whole template, for example template = kimchi_workspace_template.backend")
	}
	return nil
}

func validateWorkspaceIdleTimeout(value string) error {
	_, err := workspaceIdleTimeoutToAPI(value)
	return err
}

func workspaceIdleTimeoutToAPI(value string) (string, error) {
	duration, err := time.ParseDuration(value)
	if err != nil {
		return "", fmt.Errorf("must be a Go duration in whole seconds: \"0s\" or a value from 1h through 876000h, for example \"4h\" or \"90m\"")
	}
	if duration == 0 {
		if value != "0s" {
			return "", fmt.Errorf("zero must be written as \"0s\"; other values must be from 1h through 876000h in whole seconds")
		}
		return "0s", nil
	}
	if duration < time.Hour || duration > 876000*time.Hour || duration%time.Second != 0 {
		return "", fmt.Errorf("must be \"0s\" or from 1h through 876000h in whole seconds; values such as \"90m\" are accepted, but fractions of a second are not")
	}
	return fmt.Sprintf("%ds", int64(duration/time.Second)), nil
}

func equalWorkspaceDurations(left, right string) bool {
	leftDuration, leftErr := time.ParseDuration(left)
	rightDuration, rightErr := time.ParseDuration(right)
	return leftErr == nil && rightErr == nil && leftDuration == rightDuration
}

type workspaceTemplateValues struct {
	ID      types.String  `tfsdk:"id"`
	CPU     quantityValue `tfsdk:"cpu"`
	Memory  quantityValue `tfsdk:"memory"`
	Storage quantityValue `tfsdk:"storage"`
	Network types.Object  `tfsdk:"network"`
}

func workspaceTemplateFromObject(object types.Object) (workspaceTemplateValues, bool) {
	var template workspaceTemplateValues
	if object.IsNull() || object.IsUnknown() {
		return template, false
	}
	diags := object.As(context.Background(), &template, basetypes.ObjectAsOptions{})
	return template, !diags.HasError()
}

func (template workspaceTemplateValues) object() types.Object {
	return types.ObjectValueMust(workspaceTemplateAttrTypes, map[string]attr.Value{
		"id":      template.ID,
		"cpu":     template.CPU,
		"memory":  template.Memory,
		"storage": template.Storage,
		"network": template.Network,
	})
}

func workspaceResources(workspace *kimchiapi.Workspace) (cpu, memory, storage *string) {
	if workspace != nil && workspace.Spec != nil && workspace.Spec.Resources != nil {
		return workspace.Spec.Resources.Cpu, workspace.Spec.Resources.Memory, workspace.Spec.Resources.PvcSize
	}
	return nil, nil, nil
}

func quantityLess(left, right quantityValue) bool {
	if left.IsNull() || left.IsUnknown() || right.IsNull() || right.IsUnknown() {
		return false
	}
	leftQuantity, leftErr := k8sresource.ParseQuantity(left.ValueString())
	rightQuantity, rightErr := k8sresource.ParseQuantity(right.ValueString())
	return leftErr == nil && rightErr == nil && leftQuantity.Cmp(rightQuantity) < 0
}

// workspaceModelFromAPI refreshes observable values without replacing the
// followed template ID or network rules with data the API does not provide.
func workspaceModelFromAPI(workspace *kimchiapi.Workspace, prior workspaceModel) workspaceModel {
	model := prior
	importing := prior.Name.IsNull()
	if workspace.Id != nil && *workspace.Id != "" {
		model.ID = types.StringValue(*workspace.Id)
	}
	if workspace.Description != nil {
		model.Name = types.StringValue(*workspace.Description)
	}
	model.IdleTimeout = workspaceIdleTimeoutFromAPI(workspace.IdleTimeout, prior.IdleTimeout)
	if workspace.Status != nil {
		model.Status = types.StringValue(string(*workspace.Status))
	} else {
		model.Status = types.StringNull()
	}
	if workspace.Uri != nil {
		model.URI = types.StringValue(*workspace.Uri)
	}
	model.AllowRestart = types.BoolValue(false)
	model.DeletePermanently = types.BoolValue(false)
	if !prior.AllowRestart.IsNull() && !prior.AllowRestart.IsUnknown() {
		model.AllowRestart = prior.AllowRestart
	}
	if !prior.DeletePermanently.IsNull() && !prior.DeletePermanently.IsUnknown() {
		model.DeletePermanently = prior.DeletePermanently
	}

	cpu, memory, storage := workspaceResources(workspace)
	template := workspaceTemplateValues{Network: types.ObjectNull(networkAttrTypes)}
	if importing {
		template.ID = types.StringNull()
		template.CPU = quantityFromAPI(cpu, quantityStringNull())
		template.Memory = quantityFromAPI(memory, quantityStringNull())
		template.Storage = quantityFromAPI(storage, quantityStringNull())
		if workspace.TemplateId != nil && *workspace.TemplateId != "" {
			template.ID = types.StringValue(*workspace.TemplateId)
		}
	} else {
		var known bool
		template, known = workspaceTemplateFromObject(prior.Template)
		if !known {
			return model
		}
		template.CPU = quantityFromAPI(cpu, template.CPU)
		template.Memory = quantityFromAPI(memory, template.Memory)
		template.Storage = quantityFromAPI(storage, template.Storage)
	}
	model.Template = template.object()
	return model
}

// workspaceFinalFromAPI fills only values proposed as unknown. Known planned
// values are promises to Terraform and must not be replaced by API spellings.
func workspaceFinalFromAPI(workspace *kimchiapi.Workspace, plan workspaceModel) workspaceModel {
	model := plan
	if plan.ID.IsUnknown() && workspace.Id != nil {
		model.ID = types.StringValue(*workspace.Id)
	}
	if plan.URI.IsUnknown() && workspace.Uri != nil {
		model.URI = types.StringValue(*workspace.Uri)
	}
	if plan.Status.IsUnknown() && workspace.Status != nil {
		model.Status = types.StringValue(string(*workspace.Status))
	}
	if plan.IdleTimeout.IsUnknown() {
		model.IdleTimeout = workspaceIdleTimeoutFromAPI(workspace.IdleTimeout, types.StringNull())
	}
	template, known := workspaceTemplateFromObject(plan.Template)
	if !known {
		return model
	}
	cpu, memory, storage := workspaceResources(workspace)
	if template.CPU.IsUnknown() {
		template.CPU = quantityFromAPI(cpu, quantityStringNull())
	}
	if template.Memory.IsUnknown() {
		template.Memory = quantityFromAPI(memory, quantityStringNull())
	}
	if template.Storage.IsUnknown() {
		template.Storage = quantityFromAPI(storage, quantityStringNull())
	}
	model.Template = template.object()
	return model
}

// workspaceStateWithoutUnknowns makes the early persisted state safe: any
// value that the API has not established yet is null rather than unknown.
func workspaceStateWithoutUnknowns(model workspaceModel) workspaceModel {
	model.ID = nullStringIfUnknown(model.ID)
	model.IdleTimeout = nullStringIfUnknown(model.IdleTimeout)
	model.Status = nullStringIfUnknown(model.Status)
	model.URI = nullStringIfUnknown(model.URI)
	if template, known := workspaceTemplateFromObject(model.Template); known {
		template.CPU = nullQuantityIfUnknown(template.CPU)
		template.Memory = nullQuantityIfUnknown(template.Memory)
		template.Storage = nullQuantityIfUnknown(template.Storage)
		if template.Network.IsUnknown() {
			template.Network = types.ObjectNull(networkAttrTypes)
		}
		model.Template = template.object()
	}
	return model
}

func nullStringIfUnknown(value types.String) types.String {
	if value.IsUnknown() {
		return types.StringNull()
	}
	return value
}

func nullQuantityIfUnknown(value quantityValue) quantityValue {
	if value.IsUnknown() {
		return quantityStringNull()
	}
	return value
}

func workspaceIdleTimeoutFromAPI(api *string, prior types.String) types.String {
	if api == nil || *api == "" {
		return types.StringNull()
	}
	if !prior.IsNull() && !prior.IsUnknown() && equalWorkspaceDurations(prior.ValueString(), *api) {
		return prior
	}
	duration, err := time.ParseDuration(*api)
	if err != nil {
		if !prior.IsNull() && !prior.IsUnknown() {
			return prior
		}
		return types.StringNull()
	}
	return types.StringValue(canonicalDuration(duration))
}

func workspaceStatusGone(workspace *kimchiapi.Workspace) bool {
	return workspace != nil && workspace.Status != nil && slices.Contains([]kimchiapi.WorkspaceStatus{kimchiapi.ARCHIVED, kimchiapi.DELETING}, *workspace.Status)
}

func workspaceNetworkEqual(ctx context.Context, left, right types.Object) bool {
	if !workspaceFullyKnown(ctx, left) || !workspaceFullyKnown(ctx, right) {
		return false
	}
	if left.IsNull() || right.IsNull() {
		return left.IsNull() && right.IsNull()
	}
	leftAPI, leftDiags := networkToAPI(ctx, left)
	rightAPI, rightDiags := networkToAPI(ctx, right)
	return !leftDiags.HasError() && !rightDiags.HasError() && egressPoliciesEqual(leftAPI, rightAPI)
}

func workspaceFullyKnown(ctx context.Context, value attr.Value) bool {
	terraformValue, err := value.ToTerraformValue(ctx)
	return err == nil && terraformValue.IsFullyKnown()
}

func egressPoliciesEqual(left, right *kimchiapi.EgressPolicy) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	leftDeny := left.DenyByDefault == nil || *left.DenyByDefault
	rightDeny := right.DenyByDefault == nil || *right.DenyByDefault
	return leftDeny == rightDeny && stringSetsEqual(left.Allowed, right.Allowed) && stringSetsEqual(left.Denied, right.Denied)
}

func stringSetsEqual(left, right *[]string) bool {
	asSet := func(input *[]string) map[string]struct{} {
		result := map[string]struct{}{}
		if input != nil {
			for _, value := range *input {
				result[value] = struct{}{}
			}
		}
		return result
	}
	return maps.Equal(asSet(left), asSet(right))
}

func quantityAttributesEqual(ctx context.Context, left, right quantityValue) bool {
	if left.IsUnknown() || right.IsUnknown() {
		return false
	}
	if left.IsNull() || right.IsNull() {
		return left.IsNull() && right.IsNull()
	}
	equal, diags := left.StringSemanticEquals(ctx, right)
	return !diags.HasError() && equal
}
