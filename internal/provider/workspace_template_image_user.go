package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

type imageUserModel struct {
	UID        types.Int64  `tfsdk:"uid"`
	GID        types.Int64  `tfsdk:"gid"`
	Username   types.String `tfsdk:"username"`
	Home       types.String `tfsdk:"home"`
	WorkingDir types.String `tfsdk:"working_dir"`
	Shell      types.String `tfsdk:"shell"`
}

var imageUserAttrTypes = map[string]attr.Type{
	"uid":         types.Int64Type,
	"gid":         types.Int64Type,
	"username":    types.StringType,
	"home":        types.StringType,
	"working_dir": types.StringType,
	"shell":       types.StringType,
}

func templateImageUserSchema() schema.SingleNestedAttribute {
	return schema.SingleNestedAttribute{
		Description: "User that workspaces run as in the container image. Unset fields are read from the image.",
		Optional:    true,
		Attributes: map[string]schema.Attribute{
			"uid": schema.Int64Attribute{
				Description: "Numeric user ID, from 1 to 2147483647.",
				Optional:    true,
				Validators:  []validator.Int64{int64validator.Between(1, 2147483647)},
			},
			"gid": schema.Int64Attribute{
				Description: "Numeric group ID, from 1 to 2147483647.",
				Optional:    true,
				Validators:  []validator.Int64{int64validator.Between(1, 2147483647)},
			},
			"username": schema.StringAttribute{
				Description: "Name of the user in the image.",
				Optional:    true,
				Validators:  []validator.String{stringValidator{summary: "Invalid image_user.username", validate: validateImageUserString}},
			},
			"home": schema.StringAttribute{
				Description: "Absolute home directory of the user.",
				Optional:    true,
				Validators:  []validator.String{stringValidator{summary: "Invalid image_user.home", validate: validateImageUserString}},
			},
			"working_dir": schema.StringAttribute{
				Description: "Initial working directory. Must be inside home.",
				Optional:    true,
				Validators:  []validator.String{stringValidator{summary: "Invalid image_user.working_dir", validate: validateImageUserString}},
			},
			"shell": schema.StringAttribute{
				Description: "Absolute path of the user's shell.",
				Optional:    true,
				Validators:  []validator.String{stringValidator{summary: "Invalid image_user.shell", validate: validateImageUserString}},
			},
		},
	}
}

func templateImageUserToAPI(ctx context.Context, object types.Object) (*kimchiapi.ImageUser, diag.Diagnostics) {
	var diags diag.Diagnostics
	if object.IsNull() || object.IsUnknown() {
		return nil, diags
	}
	var user imageUserModel
	diags.Append(object.As(ctx, &user, basetypes.ObjectAsOptions{})...)
	if diags.HasError() {
		return nil, diags
	}

	apiUser := &kimchiapi.ImageUser{}
	if !user.UID.IsNull() && !user.UID.IsUnknown() {
		value := int32(user.UID.ValueInt64())
		apiUser.Uid = &value
	}
	if !user.GID.IsNull() && !user.GID.IsUnknown() {
		value := int32(user.GID.ValueInt64())
		apiUser.Gid = &value
	}
	apiUser.Username = user.Username.ValueStringPointer()
	apiUser.Home = user.Home.ValueStringPointer()
	apiUser.WorkingDir = user.WorkingDir.ValueStringPointer()
	apiUser.Shell = user.Shell.ValueStringPointer()
	return apiUser, diags
}

func templateImageUserFromAPI(user *kimchiapi.ImageUser) types.Object {
	if user == nil {
		return types.ObjectNull(imageUserAttrTypes)
	}
	values := map[string]attr.Value{
		"uid":         templateImageUserIntFromAPI(user.Uid),
		"gid":         templateImageUserIntFromAPI(user.Gid),
		"username":    templateImageUserStringFromAPI(user.Username),
		"home":        templateImageUserStringFromAPI(user.Home),
		"working_dir": templateImageUserStringFromAPI(user.WorkingDir),
		"shell":       templateImageUserStringFromAPI(user.Shell),
	}
	for _, value := range values {
		if !value.IsNull() {
			return types.ObjectValueMust(imageUserAttrTypes, values)
		}
	}
	return types.ObjectNull(imageUserAttrTypes)
}

func templateImageUserIntFromAPI(value *int32) types.Int64 {
	if value == nil {
		return types.Int64Null()
	}
	return types.Int64Value(int64(*value))
}

func templateImageUserStringFromAPI(value *string) types.String {
	if value == nil || *value == "" {
		return types.StringNull()
	}
	return types.StringValue(*value)
}

func validateTemplateImageUser(config workspaceTemplateModel, diags *diag.Diagnostics) {
	if config.ImageUser.IsNull() || config.ImageUser.IsUnknown() {
		return
	}
	attributePath := path.Root("image_user")
	if config.Image.IsNull() {
		diags.AddAttributeError(attributePath, "Invalid image_user", "image_user only works with a custom image. Set image, or remove image_user.")
	}
	for _, value := range config.ImageUser.Attributes() {
		if !value.IsNull() {
			return
		}
	}
	diags.AddAttributeError(attributePath, "Invalid image_user", "Set at least one field, or remove image_user.")
}

func validateImageUserString(value string) error {
	if value == "" {
		return errors.New("must not be empty; leave it out instead")
	}
	return nil
}
