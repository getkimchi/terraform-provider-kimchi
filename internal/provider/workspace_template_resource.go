package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/mapvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/setvalidator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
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

type workspaceTemplateResource struct {
	client         *kimchiapi.Client
	organizationID string
}

func NewWorkspaceTemplateResource() resource.Resource {
	return &workspaceTemplateResource{}
}

func (r *workspaceTemplateResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_workspace_template"
}

func (r *workspaceTemplateResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A saved recipe (size, tools, network rules) from which developers create cloud workspaces.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Description: "Stable identifier of the workspace template.",
				Computed:    true,
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.UseStateForUnknown(),
				},
			},
			"name": schema.StringAttribute{
				Description: "Unique name of the template. Changing it replaces the template.",
				Required:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid name", validate: validateName},
				},
				PlanModifiers: []planmodifier.String{
					stringplanmodifier.RequiresReplace(),
				},
			},
			"description": schema.StringAttribute{
				Description: "Free-form description of the template.",
				Optional:    true,
				Computed:    true,
				Validators: []validator.String{
					stringvalidator.UTF8LengthAtMost(1024),
				},
				PlanModifiers: []planmodifier.String{
					emptyStringAsNull{},
				},
			},
			"cpu": schema.StringAttribute{
				Description: "CPU request as a Kubernetes quantity, for example \"500m\" or \"4\".",
				Optional:    true,
				CustomType:  quantityType{},
				Validators: []validator.String{
					stringValidator{summary: "Invalid cpu", validate: validateCPU},
				},
				PlanModifiers: []planmodifier.String{
					sameQuantityAsState{},
				},
			},
			"memory": schema.StringAttribute{
				Description: "Memory request as a Kubernetes quantity, at least 1Mi.",
				Optional:    true,
				CustomType:  quantityType{},
				Validators: []validator.String{
					stringValidator{summary: "Invalid memory", validate: validateMemory},
				},
				PlanModifiers: []planmodifier.String{
					sameQuantityAsState{},
				},
			},
			"storage": schema.StringAttribute{
				Description: "Workspace storage as a Kubernetes quantity, at least 4Gi.",
				Optional:    true,
				CustomType:  quantityType{},
				Validators: []validator.String{
					stringValidator{summary: "Invalid storage", validate: validateStorage},
				},
				PlanModifiers: []planmodifier.String{
					sameQuantityAsState{},
				},
			},
			"packages": schema.SetAttribute{
				Description: "CLI tools to install, in [registry:]tool[@version] form. Sent to the API sorted.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Validators: []validator.Set{
					setvalidator.SizeAtMost(50),
					setvalidator.ValueStringsAre(stringValidator{summary: "Invalid package", validate: validatePackage}),
				},
				PlanModifiers: []planmodifier.Set{
					emptySetAsNull{},
				},
			},
			"network": schema.SingleNestedAttribute{
				Description: "Outbound network policy. When omitted, workspaces use the organization's network policy.",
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
						PlanModifiers: []planmodifier.Set{
							emptySetAsNull{},
						},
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
						PlanModifiers: []planmodifier.Set{
							emptySetAsNull{},
						},
					},
				},
			},
			"startup_script": schema.StringAttribute{
				Description: "Shell script executed at workspace boot. Stored byte for byte.",
				Optional:    true,
				Computed:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid startup_script", validate: validateMaxBytes(65536)},
				},
				PlanModifiers: []planmodifier.String{
					emptyStringAsNull{},
				},
			},
			"files": schema.MapAttribute{
				Description: "Files to write into the workspace, keyed by home-relative path. Stored byte for byte.",
				Optional:    true,
				Computed:    true,
				ElementType: types.StringType,
				Validators: []validator.Map{
					mapvalidator.SizeAtMost(32),
				},
				PlanModifiers: []planmodifier.Map{
					emptyMapAsNull{},
				},
			},
			"keep_deleted_for": schema.StringAttribute{
				Description: "How long deleted workspaces are kept: \"0s\" or whole hours from 1h to 2160h.",
				Optional:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid keep_deleted_for", validate: validateKeepDeletedFor},
				},
				PlanModifiers: []planmodifier.String{
					sameDurationAsState{},
				},
			},
		},
	}
}

func (r *workspaceTemplateResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}

	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected provider data",
			fmt.Sprintf("Expected *providerData, got %T. This is a bug in the provider.", req.ProviderData),
		)
		return
	}

	r.client = data.client
	r.organizationID = data.organizationID
}

func (r *workspaceTemplateResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan workspaceTemplateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	template, diags := apiTemplateFromModel(ctx, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	created, err := r.client.CreateWorkspaceTemplate(ctx, r.organizationID, template)
	if err != nil {
		addAPIError(&resp.Diagnostics, "create", plan.Name.ValueString(), err)
		return
	}
	if created.Id == nil || *created.Id == "" {
		resp.Diagnostics.AddError("Create failed", "The Kimchi API did not return a template id.")
		return
	}

	plan.ID = types.StringValue(*created.Id)

	model, diags := modelFromAPI(ctx, created, plan, false)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *workspaceTemplateResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state workspaceTemplateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	template, err := r.client.GetWorkspaceTemplate(ctx, r.organizationID, state.ID.ValueString())
	if err != nil {
		var apiErr *kimchiapi.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == 404 {
			resp.State.RemoveResource(ctx)
			return
		}
		addAPIError(&resp.Diagnostics, "read", state.Name.ValueString(), err)
		return
	}

	// On import only the id is present, so empty API values need a canonical
	// representation. On a normal read the prior state tells us whether an
	// empty value was written by the user or left unset.
	canonicalEmpty := state.Name.IsNull()
	model, diags := modelFromAPI(ctx, template, state, canonicalEmpty)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	clearExternallyRemovedAllowNetwork(&model, template, state)

	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *workspaceTemplateResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan workspaceTemplateModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	var state workspaceTemplateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	template, diags := apiTemplateFromModel(ctx, &plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	updated, err := r.client.UpdateWorkspaceTemplate(ctx, r.organizationID, state.ID.ValueString(), template)
	if err != nil {
		addAPIError(&resp.Diagnostics, "update", plan.Name.ValueString(), err)
		return
	}

	plan.ID = state.ID
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), plan.ID)...)
	if resp.Diagnostics.HasError() {
		return
	}

	model, diags := modelFromAPI(ctx, updated, plan, false)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &model)...)
}

func (r *workspaceTemplateResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state workspaceTemplateModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	err := r.client.DeleteWorkspaceTemplate(ctx, r.organizationID, state.ID.ValueString())
	if err != nil {
		var apiErr *kimchiapi.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == 404 {
			return
		}
		addAPIError(&resp.Diagnostics, "delete", state.Name.ValueString(), err)
		return
	}
}

func (r *workspaceTemplateResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	if err := kimchiapi.ValidateID("template id", req.ID); err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

func addAPIError(diags *diag.Diagnostics, action, name string, err error) {
	var apiErr *kimchiapi.APIError
	if !errors.As(err, &apiErr) {
		diags.AddError(
			fmt.Sprintf("Unable to %s workspace template", action),
			err.Error(),
		)
		return
	}

	switch apiErr.StatusCode {
	case 400:
		detail := apiErr.Message
		if len(apiErr.FieldViolations) > 0 {
			lines := []string{detail, "Field violations:"}
			for _, violation := range apiErr.FieldViolations {
				if violation.Field != "" {
					lines = append(lines, fmt.Sprintf("- %s: %s", violation.Field, violation.Description))
				} else {
					lines = append(lines, "- "+violation.Description)
				}
			}
			detail = strings.Join(lines, "\n")
		}
		diags.AddError("Kimchi API rejected the workspace template", detail)
	case 401:
		diags.AddError(
			"Kimchi API key was not accepted",
			"The API key was not accepted by the Kimchi API. Check the api_key provider attribute or KIMCHI_API_KEY environment variable.",
		)
	case 403:
		if action == "create" {
			diags.AddError(
				"Not allowed to create a workspace template",
				"The API key is not allowed to create workspace templates. Its role may only allow reading templates, or it may belong to another organization.",
			)
			return
		}
		if action == "update" || action == "delete" {
			diags.AddError(
				"Not allowed to "+action+" this workspace template",
				"Only the person or service account that created the template, or an organization owner, can change or delete it. The API key may also lack the required permission or belong to another organization.",
			)
			return
		}
		diags.AddError(
			"Kimchi API refused the request",
			"The API returned 403 Forbidden. The API key may lack the required permission or belong to another organization.",
		)
	case 404:
		diags.AddError(
			"Workspace template not found",
			"The workspace template no longer exists. It may have been deleted outside Terraform.",
		)
	case 409:
		if action == "create" {
			diags.AddError(
				"Workspace template name already exists",
				fmt.Sprintf("A workspace template named %q already exists in this organization. Import the existing template with `terraform import kimchi_workspace_template.<name> <id>` or choose a different name.", name),
			)
			return
		}
		diags.AddError("Kimchi API conflict", apiErr.Message)
	default:
		diags.AddError(
			fmt.Sprintf("Kimchi API error (status %d)", apiErr.StatusCode),
			apiErr.Message,
		)
	}
}
