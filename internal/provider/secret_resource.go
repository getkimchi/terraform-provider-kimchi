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
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

type secretResource struct {
	client         *kimchiapi.Client
	organizationID string
}

func NewSecretResource() resource.Resource {
	return &secretResource{}
}

func (r *secretResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_secret"
}

func (r *secretResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A value Kimchi adds to outgoing requests to one host. Workspaces only see a placeholder.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "Stable identifier of the secret.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "Name shown in the Kimchi console. It is stored exactly as written and need not be unique.",
				Required:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid name", validate: validateSecretName},
				},
			},
			"host": schema.StringAttribute{
				Description: "Host name that receives the secret, such as api.example.com or *.example.com.",
				Required:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid host", validate: validateSecretHost},
				},
			},
			"value": schema.StringAttribute{
				Description: "Secret value. It is never stored in plans or state.",
				Required:    true,
				Sensitive:   true,
				WriteOnly:   true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid value", validate: validateSecretValue},
				},
			},
			"available_to": schema.StringAttribute{
				Description: "Who may use the secret: organization or me.",
				Required:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid available_to", validate: validateSecretAvailableTo},
				},
			},
			"header": schema.SingleNestedAttribute{
				Description: "Add the value to a request header. Set exactly one of header, basic_auth or query_parameter.",
				Optional:    true,
				Attributes: map[string]schema.Attribute{
					"name": schema.StringAttribute{
						Description: "Name of the request header.",
						Required:    true,
						Validators: []validator.String{
							stringValidator{summary: "Invalid header.name", validate: validateSecretRequiredName},
						},
					},
					"format": schema.StringAttribute{
						Description: "Header value pattern containing {} exactly once. Defaults to Bearer {}.",
						Optional:    true,
						Computed:    true,
						Default:     stringdefault.StaticString(defaultSecretHeaderFormat),
						Validators: []validator.String{
							stringValidator{summary: "Invalid header.format", validate: validateSecretHeaderFormat},
						},
					},
				},
			},
			"basic_auth": schema.SingleNestedAttribute{
				Description: "Use the value as the basic-auth password. Set exactly one of header, basic_auth or query_parameter.",
				Optional:    true,
				Attributes: map[string]schema.Attribute{
					"username": schema.StringAttribute{
						Description: "Basic-auth user name.",
						Required:    true,
						Validators: []validator.String{
							stringValidator{summary: "Invalid basic_auth.username", validate: validateSecretRequiredName},
						},
					},
				},
			},
			"query_parameter": schema.SingleNestedAttribute{
				Description: "Add the value as a query parameter. Set exactly one of header, basic_auth or query_parameter.",
				Optional:    true,
				Attributes: map[string]schema.Attribute{
					"name": schema.StringAttribute{
						Description: "Name of the query parameter.",
						Required:    true,
						Validators: []validator.String{
							stringValidator{summary: "Invalid query_parameter.name", validate: validateSecretRequiredName},
						},
					},
				},
			},
			"value_updated_at": schema.StringAttribute{
				Description: "Time at which Terraform last sent the secret value.",
				Computed:    true,
			},
		},
	}
}

func (r *secretResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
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

func (r *secretResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan, config secretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if config.Value.IsNull() || config.Value.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("value"), "Secret value is not known", "The value must be known when the secret is created. Terraform did not send a request.")
		return
	}
	injection, diags := secretToAPI(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	value := config.Value.ValueString()
	fingerprint, err := newSecretFingerprint(value)
	if err != nil {
		resp.Diagnostics.AddError("Cannot prepare secret metadata", "Terraform could not fingerprint the value. Terraform did not send a request.")
		return
	}
	create := kimchiapi.Secret{
		Name:        plan.Name.ValueStringPointer(),
		HostPattern: plan.Host.ValueStringPointer(),
		Injection:   injection,
		Value:       &value,
	}
	if plan.AvailableTo.ValueString() == "organization" {
		create.Mappings = secretMappings(r.organizationID, "organization", "")
	}
	created, err := r.client.CreateSecret(ctx, r.organizationID, create)
	if err != nil {
		addSecretCreateError(&resp.Diagnostics, plan.Name.ValueString(), value, err)
		return
	}
	if created.Id == nil || *created.Id == "" {
		addSecretUnclearCreateError(&resp.Diagnostics, plan.Name.ValueString(), value, errors.New("the create response did not contain a secret id"))
		return
	}

	plan.ID = types.StringValue(*created.Id)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), plan.ID)...)
	if resp.Diagnostics.HasError() {
		return
	}
	updatedAt := secretUpdateTime(created)
	current := secretModelFromAPI(created, plan)
	current.ValueUpdatedAt = updatedAt
	private := secretPrivateState{Fingerprint: fingerprint, UpdateTime: updatedAt.ValueString()}
	resp.Diagnostics.Append(setSecretPrivate(ctx, resp.Private, private)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &current)...)
}

func (r *secretResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state secretModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	private := getSecretPrivate(ctx, req.Private)

	secret, err := r.client.GetSecret(ctx, r.organizationID, state.ID.ValueString())
	if err != nil {
		if apiErrorStatus(err) == http.StatusNotFound {
			resp.State.RemoveResource(ctx)
			return
		}
		addSecretAPIError(&resp.Diagnostics, "read", "", err)
		return
	}
	importing := state.Name.IsNull()
	if importing && !secretSupportsInjection(secret) {
		resp.Diagnostics.AddError("This kind of secret cannot be managed with Terraform", "Import a header, basic-auth or query-parameter secret instead.")
		return
	}

	currentTime := secretUpdateTime(secret)
	if private.UpdateTime != "" && currentTime.ValueString() != private.UpdateTime {
		private.ChangedElsewhere = true
		resp.Diagnostics.Append(setSecretPrivate(ctx, resp.Private, private)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	current := secretModelFromAPI(secret, state)
	if importing {
		current.ValueUpdatedAt = types.StringNull()
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &current)...)
}

func (r *secretResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state, config secretModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	private := getSecretPrivate(ctx, req.Private)

	remote, err := r.client.GetSecret(ctx, r.organizationID, state.ID.ValueString())
	if err != nil {
		if apiErrorStatus(err) == http.StatusNotFound {
			resp.Diagnostics.AddError("Secret was deleted outside Terraform", "The secret no longer exists. Run Terraform again so it can create a new secret.")
		} else {
			addSecretAPIError(&resp.Diagnostics, "read", "", err)
		}
		return
	}

	currentTime := secretUpdateTime(remote)
	if private.UpdateTime != "" && currentTime.ValueString() != private.UpdateTime {
		if !private.ChangedElsewhere {
			resp.Diagnostics.AddAttributeWarning(path.Root("value"), secretChangedElsewhereSummary, secretChangedElsewhereDetail)
		}
		private.ChangedElsewhere = true
	}

	mainChange := secretMainChange(plan, state, config.Value, private)
	value := config.Value.ValueString()
	if mainChange && (config.Value.IsUnknown() || config.Value.IsNull()) {
		resp.Diagnostics.AddAttributeError(path.Root("value"), "Secret value is not known", "The value must be known when the secret is updated. Terraform did not send a request.")
		return
	}
	var nextFingerprint secretFingerprint
	if mainChange {
		nextFingerprint, err = newSecretFingerprint(value)
		if err != nil {
			resp.Diagnostics.AddError("Cannot prepare secret metadata", "Terraform could not fingerprint the value. Terraform did not send a request.")
			return
		}
	}
	injection, diags := secretToAPI(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	id := state.ID.ValueString()
	current := secretModelFromAPI(remote, state)
	// Narrow access first and widen it last so a new value never reaches more people than either configuration allows.
	scopeChange := !plan.AvailableTo.Equal(current.AvailableTo)
	narrowing := scopeChange && current.AvailableTo.ValueString() == "organization" && plan.AvailableTo.ValueString() == "me"
	if narrowing {
		current, remote, err = r.updateSecretMappings(ctx, resp, current, remote, private, plan.AvailableTo.ValueString())
		if err != nil {
			return
		}
	}

	if mainChange {
		update := kimchiapi.Secret{
			Name:        plan.Name.ValueStringPointer(),
			HostPattern: plan.Host.ValueStringPointer(),
			Injection:   injection,
			Value:       &value,
		}
		remote, err = r.client.UpdateSecret(ctx, r.organizationID, id, update)
		if err != nil {
			addSecretChangeError(&resp.Diagnostics, value, err)
			return
		}
		updatedAt := secretUpdateTime(remote)
		current = secretModelFromAPI(remote, plan)
		current.ValueUpdatedAt = updatedAt
		private.Fingerprint = nextFingerprint
		private.UpdateTime = updatedAt.ValueString()
		private.ChangedElsewhere = false
		if !r.saveSecretUpdate(ctx, resp, current, private) {
			return
		}
	}

	if scopeChange && !narrowing {
		current, _, err = r.updateSecretMappings(ctx, resp, current, remote, private, plan.AvailableTo.ValueString())
		if err != nil {
			return
		}
	}
	if !mainChange && !scopeChange {
		current = plan
		current.ValueUpdatedAt = state.ValueUpdatedAt
	}
	r.saveSecretUpdate(ctx, resp, current, private)
}

func (r *secretResource) updateSecretMappings(ctx context.Context, resp *resource.UpdateResponse, current secretModel, remote *kimchiapi.Secret, private secretPrivateState, availableTo string) (secretModel, *kimchiapi.Secret, error) {
	creatorID := ""
	if remote.CreatorId != nil {
		creatorID = *remote.CreatorId
	}
	if availableTo == "me" && creatorID == "" {
		resp.Diagnostics.AddError("Cannot change who may use this secret", "The API did not return the secret creator. Terraform did not send a request.")
		return current, remote, errors.New("secret creator is missing")
	}
	id := current.ID.ValueString()
	updated, err := r.client.SetSecretMappings(ctx, r.organizationID, id, kimchiapi.SetSecretMappingsRequest{
		OrganizationId: r.organizationID,
		Id:             id,
		Mappings:       secretMappings(r.organizationID, availableTo, creatorID),
	})
	if err != nil {
		addSecretChangeError(&resp.Diagnostics, "", err)
		return current, remote, err
	}
	current.AvailableTo = types.StringValue(availableTo)
	if !r.saveSecretUpdate(ctx, resp, current, private) {
		return current, updated, errors.New("cannot save secret state")
	}
	return current, updated, nil
}

func (r *secretResource) saveSecretUpdate(ctx context.Context, resp *resource.UpdateResponse, state secretModel, private secretPrivateState) bool {
	resp.Diagnostics.Append(setSecretPrivate(ctx, resp.Private, private)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	return !resp.Diagnostics.HasError()
}

func (r *secretResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state secretModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteSecret(ctx, r.organizationID, state.ID.ValueString())
	if err == nil || apiErrorStatus(err) == http.StatusNotFound {
		return
	}
	if !unclearAPIWrite(err) || ctx.Err() != nil {
		addSecretAPIError(&resp.Diagnostics, "delete", "", err)
		return
	}
	_, readErr := r.client.GetSecret(ctx, r.organizationID, state.ID.ValueString())
	if apiErrorStatus(readErr) == http.StatusNotFound {
		return
	}
	resp.Diagnostics.AddError("Secret deletion was not confirmed", fmt.Sprintf("%v\n\nThe delete request may or may not have been made. Running Terraform again checks the secret before trying anything else. Only one delete request was sent.", err))
}

func (r *secretResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if err := kimchiapi.ValidateID("secret id", req.ID); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}
