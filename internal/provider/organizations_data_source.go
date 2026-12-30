package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"
)

// Ensure the data source satisfies the framework interfaces.
var _ datasource.DataSourceWithConfigure = (*organizationsDataSource)(nil)

// NewOrganizationsDataSource returns a new kimchi_organizations data source.
func NewOrganizationsDataSource() datasource.DataSource {
	return &organizationsDataSource{}
}

type organizationsDataSource struct {
	data *providerData
}

// organizationsModel is one organization entry.
type organizationsModel struct {
	ID   types.String `tfsdk:"id"`
	Name types.String `tfsdk:"name"`
}

// organizationsDataModel is the data source data model.
type organizationsDataModel struct {
	Organizations []organizationsModel `tfsdk:"organizations"`
}

func (d *organizationsDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_organizations"
}

func (d *organizationsDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Lists all organizations accessible with the configured API key. " +
			"Use the IDs to set `organization_id` on the provider or to reference budgets and other org-scoped resources. " +
			"The data source also works when the key can see several organizations and none is chosen. " +
			"When `organization_id` of the provider is set, it must be known at plan time.",
		Attributes: map[string]schema.Attribute{
			"organizations": schema.ListNestedAttribute{
				MarkdownDescription: "Accessible organizations, ordered by ID.",
				Computed:            true,
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"id": schema.StringAttribute{
							MarkdownDescription: "Organization ID (UUID).",
							Computed:            true,
						},
						"name": schema.StringAttribute{
							MarkdownDescription: "Organization display name.",
							Computed:            true,
						},
					},
				},
			},
		},
	}
}

func (d *organizationsDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError(
			"Unexpected provider data",
			fmt.Sprintf("expected *providerData, got: %T", req.ProviderData),
		)
		return
	}
	d.data = data
}

func (d *organizationsDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var data organizationsDataModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &data)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgs, err := d.data.client.ListOrganizations(ctx)
	if err != nil {
		// Data sources error on API failure; they never return empty results
		// to mask an error.
		resp.Diagnostics.AddError(
			"Failed to list organizations",
			err.Error(),
		)
		return
	}

	data.Organizations = make([]organizationsModel, 0, len(orgs))
	for _, org := range orgs {
		data.Organizations = append(data.Organizations, organizationsModel{
			ID:   types.StringValue(org.ID),
			Name: types.StringValue(org.Name),
		})
	}

	resp.Diagnostics.Append(resp.State.Set(ctx, &data)...)
}
