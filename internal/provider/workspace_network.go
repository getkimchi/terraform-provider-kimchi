package provider

import (
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// workspaceNetworkSchema is shared by templates and workspaces so the same
// configuration has the same defaults, validation and conversion in both.
func workspaceNetworkSchema() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Description: "Outbound network rules. When omitted, workspaces have no internet access.",
		Optional:    true,
		Attributes: map[string]schema.Attribute{
			"default": schema.StringAttribute{
				Description: "Default action: deny (only allowed destinations pass) or allow.",
				Optional:    true,
				Computed:    true,
				Default:     stringdefault.StaticString("deny"),
				Validators: []validator.String{
					stringvalidator.OneOf("deny", "allow"),
				},
			},
			"allowed": schema.SetAttribute{
				Description: "Destinations to allow. Sent to the API sorted.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Validators: []validator.Set{
					setvalidator.SizeAtMost(100),
					setvalidator.ValueStringsAre(stringValidator{summary: "Invalid allowed destination", validate: validateLowercase}),
				},
				PlanModifiers: []planmodifier.Set{emptySetAsNull{}},
			},
			"denied": schema.SetAttribute{
				Description: "Destinations to deny. Sent to the API sorted.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Validators: []validator.Set{
					setvalidator.SizeAtMost(100),
					setvalidator.ValueStringsAre(stringValidator{summary: "Invalid denied destination", validate: validateLowercase}),
				},
				PlanModifiers: []planmodifier.Set{emptySetAsNull{}},
			},
		},
	}
}
