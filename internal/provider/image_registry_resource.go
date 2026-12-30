package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

type imageRegistryResource struct {
	client         *kimchiapi.Client
	organizationID string
}

func NewImageRegistryResource() resource.Resource {
	return &imageRegistryResource{}
}

func (r *imageRegistryResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_image_registry"
}

func (r *imageRegistryResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A container registry that workspace templates can take their image from.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "Stable identifier of the registry connection.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "Unique name shown in the Kimchi console.",
				Required:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid name", validate: validateImageRegistryTrimmedString},
				},
			},
			"host": schema.StringAttribute{
				Description: "Registry host without a scheme or path, such as registry.example.com or docker.io. Another host replaces the connection.",
				Required:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid host", validate: validateImageRegistryHost},
				},
				PlanModifiers: []planmodifier.String{imageRegistryHostReplacement{}},
			},
			"username": schema.StringAttribute{
				Description: "User name used to log in to the registry.",
				Required:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid username", validate: validateImageRegistryTrimmedString},
				},
			},
			"token": schema.StringAttribute{
				Description: "Registry token. It is never stored in plans or state.",
				Required:    true,
				Sensitive:   true,
				WriteOnly:   true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid token", validate: validateImageRegistryToken},
				},
			},
			"token_updated_at": schema.StringAttribute{
				Description: "Time at which Terraform last sent the registry token.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
		},
	}
}

func (r *imageRegistryResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("Expected *providerData, got %T. This is a bug in the provider.", req.ProviderData))
		return
	}
	r.client = data.client
	r.organizationID = requireOrganization(data, resp)
}

func (r *imageRegistryResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config imageRegistryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	config.Token = trimImageRegistryToken(config.Token)
	if config.Token.IsNull() || config.Token.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("token"), "Registry token is not known", "The token must be known when the registry is created. Terraform did not send a request.")
		return
	}
	value := config.Token.ValueString()
	fingerprint, err := newSecretFingerprint(value)
	if err != nil {
		resp.Diagnostics.AddError("Cannot prepare registry metadata", "Terraform could not fingerprint the token. Terraform did not send a request.")
		return
	}
	registryType := kimchiapi.TYPEGENERICOCI
	created, err := r.client.CreateImageRegistry(ctx, r.organizationID, kimchiapi.ImageRegistry{
		Name:     plan.Name.ValueStringPointer(),
		Host:     plan.Host.ValueStringPointer(),
		Type:     &registryType,
		Username: plan.Username.ValueStringPointer(),
		Token:    &value,
	})
	if err != nil {
		addImageRegistryCreateError(&resp.Diagnostics, value, err)
		return
	}
	if created.Id == nil || *created.Id == "" {
		addImageRegistryUnclearCreateError(&resp.Diagnostics, value, errors.New("the create response did not contain a registry id"))
		return
	}

	plan.ID = types.StringValue(*created.Id)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), plan.ID)...)
	if resp.Diagnostics.HasError() {
		return
	}
	current := imageRegistryModelFromAPI(created, plan)
	updatedAt := imageRegistryUpdateTime(created)
	current.TokenUpdatedAt = updatedAt
	private := secretPrivateState{Fingerprint: fingerprint, UpdateTime: updatedAt.ValueString()}
	resp.Diagnostics.Append(setSecretPrivate(ctx, resp.Private, private)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &current)...)
}

func (r *imageRegistryResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state imageRegistryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	private := getSecretPrivate(ctx, req.Private)

	registry, err := r.client.GetImageRegistry(ctx, r.organizationID, state.ID.ValueString())
	if err != nil {
		if apiErrorStatus(err) == http.StatusNotFound {
			resp.State.RemoveResource(ctx)
			return
		}
		addImageRegistryAPIError(&resp.Diagnostics, "read", "", err)
		return
	}
	if registry.Status != nil && *registry.Status == kimchiapi.ImageRegistryStatusSTATUSFAILED {
		detail := "Check the username, set a new token and run Terraform again."
		if registry.ErrorMessage != nil && *registry.ErrorMessage != "" {
			detail = *registry.ErrorMessage + "\n\n" + detail
		}
		resp.Diagnostics.AddWarning("The registry login does not work", detail)
	}

	currentTime := imageRegistryUpdateTime(registry)
	if !sameImageRegistryUpdateTime(currentTime.ValueString(), private.UpdateTime) {
		private.ChangedElsewhere = true
		resp.Diagnostics.Append(setSecretPrivate(ctx, resp.Private, private)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	importing := state.Name.IsNull()
	current := imageRegistryModelFromAPI(registry, state)
	if importing {
		current.TokenUpdatedAt = types.StringNull()
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &current)...)
}

func (r *imageRegistryResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config imageRegistryModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	config.Token = trimImageRegistryToken(config.Token)
	private := getSecretPrivate(ctx, req.Private)
	fullChange := imageRegistryFullChange(plan, state, config.Token, private)
	if !fullChange && plan.Name.Equal(state.Name) {
		current := plan
		current.ID = state.ID
		current.TokenUpdatedAt = state.TokenUpdatedAt
		resp.Diagnostics.Append(resp.State.Set(ctx, &current)...)
		return
	}

	remote, err := r.client.GetImageRegistry(ctx, r.organizationID, state.ID.ValueString())
	if err != nil {
		if apiErrorStatus(err) == http.StatusNotFound {
			resp.Diagnostics.AddError("Registry was deleted outside Terraform", "The registry no longer exists. Run Terraform again so it can create a new registry.")
		} else {
			addImageRegistryAPIError(&resp.Diagnostics, "read", "", err)
		}
		return
	}
	currentTime := imageRegistryUpdateTime(remote)
	if !sameImageRegistryUpdateTime(currentTime.ValueString(), private.UpdateTime) {
		if !private.ChangedElsewhere {
			resp.Diagnostics.AddAttributeWarning(path.Root("token"), imageRegistryChangedElsewhereSummary, imageRegistryChangedElsewhereDetail)
		}
		private.ChangedElsewhere = true
	}
	fullChange = imageRegistryFullChange(plan, state, config.Token, private)

	update := kimchiapi.ImageRegistry{Name: plan.Name.ValueStringPointer()}
	var nextFingerprint secretFingerprint
	var value string
	if fullChange {
		if config.Token.IsUnknown() || config.Token.IsNull() {
			resp.Diagnostics.AddAttributeError(path.Root("token"), "Registry token is not known", "The token must be known when the registry is updated. Terraform did not send a request.")
			return
		}
		value = config.Token.ValueString()
		nextFingerprint, err = newSecretFingerprint(value)
		if err != nil {
			resp.Diagnostics.AddError("Cannot prepare registry metadata", "Terraform could not fingerprint the token. Terraform did not send a request.")
			return
		}
		update.Username = plan.Username.ValueStringPointer()
		update.Token = &value
	}

	updated, err := r.client.UpdateImageRegistry(ctx, r.organizationID, state.ID.ValueString(), update)
	if err != nil {
		addImageRegistryUpdateError(&resp.Diagnostics, value, err)
		return
	}

	updatedAt := imageRegistryUpdateTime(updated)
	current := imageRegistryModelFromAPI(updated, plan)
	current.ID = state.ID
	if fullChange {
		current.TokenUpdatedAt = updatedAt
		private.Fingerprint = nextFingerprint
	} else {
		current.TokenUpdatedAt = state.TokenUpdatedAt
	}
	private.UpdateTime = updatedAt.ValueString()
	private.ChangedElsewhere = false
	resp.Diagnostics.Append(setSecretPrivate(ctx, resp.Private, private)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &current)...)
}

func (r *imageRegistryResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state imageRegistryModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteImageRegistry(ctx, r.organizationID, state.ID.ValueString())
	if err == nil || apiErrorStatus(err) == http.StatusNotFound {
		return
	}
	if !unclearAPIWrite(err) || ctx.Err() != nil {
		addImageRegistryAPIError(&resp.Diagnostics, "delete", "", err)
		return
	}
	_, readErr := r.client.GetImageRegistry(ctx, r.organizationID, state.ID.ValueString())
	if apiErrorStatus(readErr) == http.StatusNotFound {
		return
	}
	resp.Diagnostics.AddError("Registry deletion was not confirmed", fmt.Sprintf("%v\n\nThe delete request may or may not have been made. Running Terraform again checks the registry before trying anything else. Only one delete request was sent.", err))
}

func (r *imageRegistryResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if err := kimchiapi.ValidateID("image registry id", req.ID); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
