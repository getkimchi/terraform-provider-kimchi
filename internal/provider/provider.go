package provider

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	providerschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const defaultAPIURL = "https://api.kimchi.dev"

type kimchiProvider struct {
	version               string
	workspacePollInterval time.Duration
}

type providerData struct {
	client           *kimchiapi.Client
	organizationID   string
	organizationHelp string // why organizationID is empty; shown when a resource needs an organization
	members          *memberDirectoryStore
}

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &kimchiProvider{version: version, workspacePollInterval: defaultWorkspacePollInterval}
	}
}

func (p *kimchiProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "kimchi"
	resp.Version = p.version
}

func (p *kimchiProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = providerschema.Schema{
		Description: "Manage Kimchi workspace templates, workspaces, organization workspace settings, secrets, image registries and organization members.",
		Attributes: map[string]providerschema.Attribute{
			"api_key": providerschema.StringAttribute{
				Description: "Kimchi API key. May also be set with KIMCHI_API_KEY.",
				Optional:    true,
				Sensitive:   true,
				Validators: []validator.String{
					stringvalidator.LengthAtLeast(1),
				},
			},
			"organization_id": providerschema.StringAttribute{
				Description: "Kimchi organization ID. May also be set with KIMCHI_ORGANIZATION_ID. If omitted, the provider looks it up.",
				Optional:    true,
			},
			"api_url": providerschema.StringAttribute{
				Description: "Kimchi API base URL. May also be set with KIMCHI_API_URL. The EU address is https://api.eu.kimchi.dev. Defaults to https://api.kimchi.dev.",
				Optional:    true,
				Validators: []validator.String{
					stringValidator{summary: "Invalid api_url", validate: validateAPIURL},
				},
			},
		},
	}
}

func (p *kimchiProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var config struct {
		APIKey         types.String `tfsdk:"api_key"`
		OrganizationID types.String `tfsdk:"organization_id"`
		APIURL         types.String `tfsdk:"api_url"`
	}

	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}

	if config.APIKey.IsUnknown() || config.OrganizationID.IsUnknown() || config.APIURL.IsUnknown() {
		resp.Diagnostics.AddError(
			"Unknown provider configuration",
			"api_key, organization_id and api_url must be known at plan time. Set them explicitly in the provider block or through KIMCHI_API_KEY, KIMCHI_ORGANIZATION_ID and KIMCHI_API_URL.",
		)
		return
	}

	apiKey, ok := configOrEnv(config.APIKey, "KIMCHI_API_KEY")
	if !ok || apiKey == "" {
		resp.Diagnostics.AddError(
			"Missing Kimchi API key",
			"Set the api_key provider attribute or the KIMCHI_API_KEY environment variable.",
		)
		return
	}

	apiURL, ok := configOrEnv(config.APIURL, "KIMCHI_API_URL")
	if !ok {
		apiURL = defaultAPIURL
	}
	if err := validateAPIURL(apiURL); err != nil {
		resp.Diagnostics.AddError("Invalid api_url", err.Error())
		return
	}

	organizationID, _ := configOrEnv(config.OrganizationID, "KIMCHI_ORGANIZATION_ID")

	client, err := kimchiapi.New(apiURL, apiKey, p.version)
	if err != nil {
		resp.Diagnostics.AddError("Unable to create Kimchi API client", err.Error())
		return
	}

	organizationID, err = client.ResolveOrganization(ctx, organizationID)
	var organizationHelp string
	if err != nil {
		var apiErr *kimchiapi.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == 401 {
			resp.Diagnostics.AddError(
				"Kimchi API key was not accepted",
				"The API key was not accepted by the Kimchi API. Check the api_key provider attribute or KIMCHI_API_KEY environment variable.",
			)
			return
		}
		var selectionErr *kimchiapi.OrganizationSelectionError
		if errors.As(err, &selectionErr) {
			// The key sees none or several organizations and none was chosen.
			// The data source can still list them, so Configure succeeds with an
			// empty organization and keeps the explanation for resources.
			organizationHelp = selectionErr.Error()
		} else {
			resp.Diagnostics.AddError("Unable to determine Kimchi organization", err.Error())
			return
		}
	}

	data := &providerData{
		client:           client,
		organizationID:   organizationID,
		organizationHelp: organizationHelp,
		members:          newMemberDirectoryStore(client, organizationID),
	}
	resp.ResourceData = data
	resp.DataSourceData = data
}

// requireOrganization returns the provider organization ID for a resource
// Configure method. When the provider has none, it reports why and the
// resource never runs.
func requireOrganization(data *providerData, resp *resource.ConfigureResponse) string {
	if data.organizationID != "" {
		return data.organizationID
	}
	resp.Diagnostics.AddError("Unable to determine Kimchi organization", data.organizationHelp)
	return ""
}

func (p *kimchiProvider) Resources(context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		func() resource.Resource { return newWorkspaceTemplateResource(p.workspacePollInterval) },
		func() resource.Resource { return newWorkspaceResource(p.workspacePollInterval) },
		NewSecretResource,
		NewImageRegistryResource,
		NewWorkspaceSettingsResource,
		NewMemberResource,
		NewAPIKeyBudgetResource,
		NewUserBudgetResource,
		NewTeamBudgetResource,
		NewOrganizationBudgetResource,
	}
}

func (p *kimchiProvider) DataSources(context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewOrganizationsDataSource,
	}
}

func configOrEnv(value types.String, env string) (string, bool) {
	if !value.IsNull() {
		return value.ValueString(), true
	}
	if value := os.Getenv(env); value != "" {
		return value, true
	}
	return "", false
}
