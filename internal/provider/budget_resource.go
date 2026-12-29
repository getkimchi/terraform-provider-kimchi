package provider

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

// Budget family resources: kimchi_api_key_budget, kimchi_user_budget,
// kimchi_team_budget, kimchi_organization_budget.
// All share a common config schema (limit, budget_type, limit_type,
// provider_budgets) with computed monthly spend status.

var budgetUUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// --- Shared models ---

type budgetCommonModel struct {
	ID             types.String `tfsdk:"id"`
	OrganizationID types.String `tfsdk:"organization_id"`
	BudgetLimitUSD types.String `tfsdk:"budget_limit_usd"`
	ProviderBudgets []providerBudgetModel `tfsdk:"provider_budgets"`
	TotalSpendUSD  types.String `tfsdk:"total_spend_usd"`
	UsagePct        types.String `tfsdk:"usage_pct"`
	Exhausted       types.Bool   `tfsdk:"exhausted"`
	Timeouts       timeouts.Value `tfsdk:"timeouts"`
}

type providerBudgetModel struct {
	Provider       types.String `tfsdk:"provider"`
	ProviderID     types.String `tfsdk:"provider_id"`
	LimitType      types.String `tfsdk:"limit_type"`
	BudgetLimitUSD types.String `tfsdk:"budget_limit_usd"`
	UsageUSD       types.String `tfsdk:"usage_usd"`
	ProviderName   types.String `tfsdk:"provider_name"`
}

type apiKeyBudgetModel struct {
	budgetCommonModel
	APIKeyID types.String `tfsdk:"api_key_id"`
}

type userBudgetModel struct {
	budgetCommonModel
	UserID                   types.String `tfsdk:"user_id"`
	LimitType                types.String `tfsdk:"limit_type"`
	ResolvedBudgetLimitUSD   types.String `tfsdk:"resolved_budget_limit_usd"`
	ResolvedBudgetType       types.String `tfsdk:"resolved_budget_type"`
}

type teamBudgetModel struct {
	budgetCommonModel
	TeamID     types.String `tfsdk:"team_id"`
	BudgetType types.String `tfsdk:"budget_type"`
}

type organizationBudgetModel struct {
	budgetCommonModel
	BudgetType types.String `tfsdk:"budget_type"`
}

// --- Shared helpers ---

func expandBudgetConfig(m *budgetCommonModel) kimchiapi.BudgetConfig {
	cfg := kimchiapi.BudgetConfig{
		BudgetLimitUSD: m.BudgetLimitUSD.ValueString(),
	}
	for _, p := range m.ProviderBudgets {
		cfg.ProviderBudgets = append(cfg.ProviderBudgets, kimchiapi.ProviderBudgetEntry{
			Provider:       p.Provider.ValueString(),
			ProviderID:     p.ProviderID.ValueString(),
			LimitType:      kimchiapi.ProviderLimitType(p.LimitType.ValueString()),
			BudgetLimitUSD: p.BudgetLimitUSD.ValueString(),
		})
	}
	return cfg
}

func flattenBudgetCommon(m *budgetCommonModel, cfg kimchiapi.BudgetConfig, status kimchiapi.BudgetStatus) {
	m.BudgetLimitUSD = stringOrNull(cfg.BudgetLimitUSD)
	m.TotalSpendUSD = stringOrNull(status.TotalSpendUSD)
	m.UsagePct = stringOrNull(status.UsagePct)
	m.Exhausted = types.BoolValue(status.Exhausted)

	// Absent provider budgets stay null (never an empty list).
	var budgets []providerBudgetModel
	for _, p := range cfg.ProviderBudgets {
		budgets = append(budgets, providerBudgetModel{
			Provider:       stringOrNull(p.Provider),
			ProviderID:     stringOrNull(p.ProviderID),
			LimitType:      types.StringValue(string(p.LimitType)),
			BudgetLimitUSD: stringOrNull(p.BudgetLimitUSD),
			UsageUSD:       stringOrNull(p.UsageUSD),
			ProviderName:   stringOrNull(p.ProviderName),
		})
	}
	m.ProviderBudgets = budgets
}

func stringOrNull(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

func budgetOrgID(p *providerData, m *budgetCommonModel) string {
	if !m.OrganizationID.IsNull() && m.OrganizationID.ValueString() != "" {
		return m.OrganizationID.ValueString()
	}
	return p.organizationID
}

func budgetIsNotFound(err error) bool {
	return kimchiapi.IsBudgetNotFound(err)
}

// --- API Key Budget Resource ---

func NewAPIKeyBudgetResource() resource.Resource {
	return &apiKeyBudgetResource{}
}

type apiKeyBudgetResource struct {
	data *providerData
}

func (r *apiKeyBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_api_key_budget"
}

func (r *apiKeyBudgetResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := commonBudgetAttributes()
	attrs["api_key_id"] = schema.StringAttribute{
		Description:      "ID of the API key whose spend this budget limits. Changing it forces replacement.",
		Required:         true,
		PlanModifiers:    []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	resp.Schema = schema.Schema{
		Description: "Manages the spend budget of one API key: the total limit in USD and optional per-provider limits.",
		Attributes:  attrs,
		Blocks:      map[string]schema.Block{"timeouts": timeouts.BlockAll(ctx)},
	}
}

func (r *apiKeyBudgetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *providerData, got: %T", req.ProviderData))
		return
	}
	r.data = data
}

func (r *apiKeyBudgetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan apiKeyBudgetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &plan.budgetCommonModel)
	apiKeyID := plan.APIKeyID.ValueString()

	result, err := r.data.client.UpdateAPIKeyBudget(ctx, orgID, apiKeyID, expandBudgetConfig(&plan.budgetCommonModel))
	if err != nil {
		resp.Diagnostics.AddError("Failed to create API key budget", err.Error())
		return
	}

	flattenBudgetCommon(&plan.budgetCommonModel, result.BudgetConfig, result.Status)
	plan.ID = types.StringValue(apiKeyID)
	plan.OrganizationID = types.StringValue(orgID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *apiKeyBudgetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state apiKeyBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &state.budgetCommonModel)
	apiKeyID := state.APIKeyID.ValueString()

	result, err := r.data.client.GetAPIKeyBudget(ctx, orgID, apiKeyID)
	if err != nil {
		if budgetIsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read API key budget", err.Error())
		return
	}

	flattenBudgetCommon(&state.budgetCommonModel, result.BudgetConfig, result.Status)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *apiKeyBudgetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan apiKeyBudgetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &plan.budgetCommonModel)
	apiKeyID := plan.APIKeyID.ValueString()

	result, err := r.data.client.UpdateAPIKeyBudget(ctx, orgID, apiKeyID, expandBudgetConfig(&plan.budgetCommonModel))
	if err != nil {
		resp.Diagnostics.AddError("Failed to update API key budget", err.Error())
		return
	}

	flattenBudgetCommon(&plan.budgetCommonModel, result.BudgetConfig, result.Status)
	plan.ID = types.StringValue(apiKeyID)
	plan.OrganizationID = types.StringValue(orgID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *apiKeyBudgetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state apiKeyBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &state.budgetCommonModel)
	apiKeyID := state.APIKeyID.ValueString()

	if err := r.data.client.DeleteAPIKeyBudget(ctx, orgID, apiKeyID); err != nil {
		if budgetIsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Failed to delete API key budget", err.Error())
		return
	}
}

func (r *apiKeyBudgetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
	if err := resp.State.SetAttribute(ctx, path.Root("api_key_id"), req.ID); err != nil {
		resp.Diagnostics.Append(err...)
	}
	if orgID := r.data.organizationID; orgID != "" {
		if err := resp.State.SetAttribute(ctx, path.Root("organization_id"), orgID); err != nil {
			resp.Diagnostics.Append(err...)
		}
	}
}

// --- User Budget Resource ---

func NewUserBudgetResource() resource.Resource {
	return &userBudgetResource{}
}

type userBudgetResource struct {
	data *providerData
}

func (r *userBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user_budget"
}

func (r *userBudgetResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := commonBudgetAttributes()
	attrs["budget_limit_usd"] = schema.StringAttribute{
		Description: "Maximum allowed spend in USD across all providers. Required when limit_type is \"capped\"; must not be set for \"unlimited\" or \"inherit\".",
		Optional:    true,
		Validators:  []validator.String{budgetLimitValidator{}},
	}
	attrs["user_id"] = schema.StringAttribute{
		Description:      "ID of the user whose spend this budget limits. Changing it forces replacement.",
		Required:         true,
		PlanModifiers:    []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	attrs["limit_type"] = schema.StringAttribute{
		Description: "How the overall limit of this user is determined: \"capped\", \"unlimited\" or \"inherit\".",
		Optional:    true,
		Computed:    true,
		Default:     stringdefault.StaticString("capped"),
		Validators:  []validator.String{userLimitTypeValidator{}},
	}
	attrs["resolved_budget_limit_usd"] = schema.StringAttribute{
		Description: "The resolved effective overall limit in USD; populated only when limit_type is \"inherit\".",
		Computed:    true,
	}
	attrs["resolved_budget_type"] = schema.StringAttribute{
		Description: "How an inherited limit was resolved.",
		Computed:    true,
	}
	resp.Schema = schema.Schema{
		Description: "Manages the spend budget of one user.",
		Attributes:  attrs,
		Blocks:     map[string]schema.Block{"timeouts": timeouts.BlockAll(ctx)},
	}
}

func (r *userBudgetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *providerData, got: %T", req.ProviderData))
		return
	}
	r.data = data
}

func (r *userBudgetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.upsert(ctx, &req, resp)
}

func (r *userBudgetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state userBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &state.budgetCommonModel)
	userID := state.UserID.ValueString()

	result, err := r.data.client.GetUserBudget(ctx, orgID, userID)
	if err != nil {
		if budgetIsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read user budget", err.Error())
		return
	}

	flattenBudgetCommon(&state.budgetCommonModel, result.BudgetConfig, result.Status)
	state.LimitType = stringOrNull(string(result.LimitType))
	state.ResolvedBudgetLimitUSD = stringOrNull(result.ResolvedBudgetLimitUSD)
	state.ResolvedBudgetType = stringOrNull(result.ResolvedBudgetType)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *userBudgetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan userBudgetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &plan.budgetCommonModel)
	userID := plan.UserID.ValueString()
	cfg := expandBudgetConfig(&plan.budgetCommonModel)
	cfg.LimitType = kimchiapi.BudgetLimitType(plan.LimitType.ValueString())

	result, err := r.data.client.UpdateUserBudget(ctx, orgID, userID, cfg)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update user budget", err.Error())
		return
	}

	flattenBudgetCommon(&plan.budgetCommonModel, result.BudgetConfig, result.Status)
	plan.LimitType = stringOrNull(string(result.LimitType))
	plan.ResolvedBudgetLimitUSD = stringOrNull(result.ResolvedBudgetLimitUSD)
	plan.ResolvedBudgetType = stringOrNull(result.ResolvedBudgetType)
	plan.ID = types.StringValue(userID)
	plan.OrganizationID = types.StringValue(orgID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *userBudgetResource) upsert(ctx context.Context, req *resource.CreateRequest, resp *resource.CreateResponse) {
	var plan userBudgetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &plan.budgetCommonModel)
	userID := plan.UserID.ValueString()
	cfg := expandBudgetConfig(&plan.budgetCommonModel)
	cfg.LimitType = kimchiapi.BudgetLimitType(plan.LimitType.ValueString())

	result, err := r.data.client.UpdateUserBudget(ctx, orgID, userID, cfg)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create user budget", err.Error())
		return
	}

	flattenBudgetCommon(&plan.budgetCommonModel, result.BudgetConfig, result.Status)
	plan.LimitType = stringOrNull(string(result.LimitType))
	plan.ResolvedBudgetLimitUSD = stringOrNull(result.ResolvedBudgetLimitUSD)
	plan.ResolvedBudgetType = stringOrNull(result.ResolvedBudgetType)
	plan.ID = types.StringValue(userID)
	plan.OrganizationID = types.StringValue(orgID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *userBudgetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state userBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &state.budgetCommonModel)
	userID := state.UserID.ValueString()

	if err := r.data.client.DeleteUserBudget(ctx, orgID, userID); err != nil {
		if budgetIsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Failed to delete user budget", err.Error())
		return
	}
}

func (r *userBudgetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
	if err := resp.State.SetAttribute(ctx, path.Root("user_id"), req.ID); err != nil {
		resp.Diagnostics.Append(err...)
	}
	if orgID := r.data.organizationID; orgID != "" {
		if err := resp.State.SetAttribute(ctx, path.Root("organization_id"), orgID); err != nil {
			resp.Diagnostics.Append(err...)
		}
	}
}

// --- Team Budget Resource ---

func NewTeamBudgetResource() resource.Resource {
	return &teamBudgetResource{}
}

type teamBudgetResource struct {
	data *providerData
}

func (r *teamBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_team_budget"
}

func (r *teamBudgetResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := commonBudgetAttributes()
	attrs["team_id"] = schema.StringAttribute{
		Description:      "ID of the team whose spend this budget limits. Changing it forces replacement.",
		Required:         true,
		PlanModifiers:    []planmodifier.String{stringplanmodifier.RequiresReplace()},
		Validators:       []validator.String{uuidValidator{}},
	}
	attrs["budget_type"] = schema.StringAttribute{
		Description: "How budget spend is tracked: \"per_user\" or \"pooled\".",
		Optional:    true,
		Computed:    true,
		Validators:  []validator.String{budgetTypeValidator{}},
	}
	resp.Schema = schema.Schema{
		Description: "Manages the spend budget of one team.",
		Attributes:  attrs,
		Blocks:     map[string]schema.Block{"timeouts": timeouts.BlockAll(ctx)},
	}
}

func (r *teamBudgetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *providerData, got: %T", req.ProviderData))
		return
	}
	r.data = data
}

func (r *teamBudgetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan teamBudgetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &plan.budgetCommonModel)
	teamID := plan.TeamID.ValueString()
	cfg := expandBudgetConfig(&plan.budgetCommonModel)
	cfg.BudgetType = kimchiapi.BudgetType(plan.BudgetType.ValueString())

	result, err := r.data.client.UpdateTeamBudget(ctx, orgID, teamID, cfg)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create team budget", err.Error())
		return
	}

	flattenBudgetCommon(&plan.budgetCommonModel, result.BudgetConfig, result.Status)
	plan.ID = types.StringValue(teamID)
	plan.OrganizationID = types.StringValue(orgID)
	plan.BudgetType = stringOrNull(string(result.BudgetType))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *teamBudgetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state teamBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &state.budgetCommonModel)
	teamID := state.TeamID.ValueString()

	result, err := r.data.client.GetTeamBudget(ctx, orgID, teamID)
	if err != nil {
		if budgetIsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read team budget", err.Error())
		return
	}

	flattenBudgetCommon(&state.budgetCommonModel, result.BudgetConfig, result.Status)
	if state.BudgetType.IsNull() || state.BudgetType.IsUnknown() {
		state.BudgetType = stringOrNull(string(result.BudgetType))
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *teamBudgetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan teamBudgetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &plan.budgetCommonModel)
	teamID := plan.TeamID.ValueString()
	cfg := expandBudgetConfig(&plan.budgetCommonModel)
	cfg.BudgetType = kimchiapi.BudgetType(plan.BudgetType.ValueString())

	result, err := r.data.client.UpdateTeamBudget(ctx, orgID, teamID, cfg)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update team budget", err.Error())
		return
	}

	flattenBudgetCommon(&plan.budgetCommonModel, result.BudgetConfig, result.Status)
	plan.ID = types.StringValue(teamID)
	plan.OrganizationID = types.StringValue(orgID)
	plan.BudgetType = stringOrNull(string(result.BudgetType))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *teamBudgetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state teamBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &state.budgetCommonModel)
	teamID := state.TeamID.ValueString()

	if err := r.data.client.DeleteTeamBudget(ctx, orgID, teamID); err != nil {
		if budgetIsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Failed to delete team budget", err.Error())
		return
	}
}

func (r *teamBudgetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
	if err := resp.State.SetAttribute(ctx, path.Root("team_id"), req.ID); err != nil {
		resp.Diagnostics.Append(err...)
	}
	if orgID := r.data.organizationID; orgID != "" {
		if err := resp.State.SetAttribute(ctx, path.Root("organization_id"), orgID); err != nil {
			resp.Diagnostics.Append(err...)
		}
	}
}

// --- Organization Budget Resource ---

func NewOrganizationBudgetResource() resource.Resource {
	return &organizationBudgetResource{}
}

type organizationBudgetResource struct {
	data *providerData
}

func (r *organizationBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_organization_budget"
}

func (r *organizationBudgetResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := commonBudgetAttributes()
	attrs["budget_type"] = schema.StringAttribute{
		Description:      "How budget spend is tracked. Also identifies the budget: an organization holds one budget per type. Changing it forces replacement.",
		Required:         true,
		Validators:       []validator.String{budgetTypeValidator{}},
		PlanModifiers:    []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	resp.Schema = schema.Schema{
		Description: "Manages one organization spend budget (per budget type).",
		Attributes:  attrs,
		Blocks:     map[string]schema.Block{"timeouts": timeouts.BlockAll(ctx)},
	}
}

func (r *organizationBudgetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *providerData, got: %T", req.ProviderData))
		return
	}
	r.data = data
}

func (r *organizationBudgetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan organizationBudgetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &plan.budgetCommonModel)
	cfg := expandBudgetConfig(&plan.budgetCommonModel)
	cfg.BudgetType = kimchiapi.BudgetType(plan.BudgetType.ValueString())

	result, err := r.data.client.UpdateOrganizationBudget(ctx, orgID, cfg)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create organization budget", err.Error())
		return
	}

	flattenBudgetCommon(&plan.budgetCommonModel, result.BudgetConfig, result.Status)
	plan.ID = types.StringValue(plan.BudgetType.ValueString())
	plan.OrganizationID = types.StringValue(orgID)
	plan.BudgetType = stringOrNull(string(result.BudgetType))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *organizationBudgetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state organizationBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &state.budgetCommonModel)
	budgetType := kimchiapi.BudgetType(state.BudgetType.ValueString())

	result, err := r.data.client.GetOrganizationBudget(ctx, orgID, budgetType)
	if err != nil {
		if budgetIsNotFound(err) {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read organization budget", err.Error())
		return
	}

	flattenBudgetCommon(&state.budgetCommonModel, result.BudgetConfig, result.Status)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *organizationBudgetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan organizationBudgetModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &plan.budgetCommonModel)
	cfg := expandBudgetConfig(&plan.budgetCommonModel)
	cfg.BudgetType = kimchiapi.BudgetType(plan.BudgetType.ValueString())

	result, err := r.data.client.UpdateOrganizationBudget(ctx, orgID, cfg)
	if err != nil {
		resp.Diagnostics.AddError("Failed to update organization budget", err.Error())
		return
	}

	flattenBudgetCommon(&plan.budgetCommonModel, result.BudgetConfig, result.Status)
	plan.ID = types.StringValue(plan.BudgetType.ValueString())
	plan.OrganizationID = types.StringValue(orgID)
	plan.BudgetType = stringOrNull(string(result.BudgetType))
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *organizationBudgetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state organizationBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	orgID := budgetOrgID(r.data, &state.budgetCommonModel)
	budgetType := kimchiapi.BudgetType(state.BudgetType.ValueString())

	if err := r.data.client.DeleteOrganizationBudget(ctx, orgID, budgetType); err != nil {
		if budgetIsNotFound(err) {
			return
		}
		resp.Diagnostics.AddError("Failed to delete organization budget", err.Error())
		return
	}
}

func (r *organizationBudgetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
	if err := resp.State.SetAttribute(ctx, path.Root("budget_type"), req.ID); err != nil {
		resp.Diagnostics.Append(err...)
	}
	if orgID := r.data.organizationID; orgID != "" {
		if err := resp.State.SetAttribute(ctx, path.Root("organization_id"), orgID); err != nil {
			resp.Diagnostics.Append(err...)
		}
	}
}

// --- Shared schema helpers ---

func commonBudgetAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Description:    "Budget identifier: the owner key.",
			Computed:       true,
			PlanModifiers:  []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"organization_id": schema.StringAttribute{
			Description:      "Organization ID. Defaults to the provider-resolved organization. Changing it forces replacement.",
			Optional:          true,
			Computed:          true,
			PlanModifiers:    []planmodifier.String{stringplanmodifier.RequiresReplaceIfConfigured(), stringplanmodifier.UseStateForUnknown()},
		},
		"budget_limit_usd": schema.StringAttribute{
			Description: "Maximum allowed spend in USD across all providers (decimal string).",
			Required:    true,
			Validators:  []validator.String{budgetLimitValidator{}},
		},
		"provider_budgets": schema.ListNestedAttribute{
			Description: "Optional per-provider limits enforced in addition to the total budget.",
			Optional:    true,
			NestedObject: schema.NestedAttributeObject{
				Attributes: map[string]schema.Attribute{
					"provider": schema.StringAttribute{
						Description: "Canonical provider slug (e.g. \"openai\"). Set either this or provider_id.",
						Optional:    true,
					},
					"provider_id": schema.StringAttribute{
						Description: "Registered-provider UUID. Set either this or provider.",
						Optional:    true,
					},
					"limit_type": schema.StringAttribute{
						Description: "Provider limit: \"disabled\", \"unlimited\" or \"capped\".",
						Required:    true,
						Validators:  []validator.String{providerLimitTypeValidator{}},
					},
					"budget_limit_usd": schema.StringAttribute{
						Description: "Per-provider cap in USD; required when limit_type is \"capped\".",
						Optional:    true,
						Validators:  []validator.String{budgetLimitValidator{}},
					},
					"usage_usd": schema.StringAttribute{
						Description: "Cumulative monthly spend for this provider.",
						Computed:    true,
					},
					"provider_name": schema.StringAttribute{
						Description: "Name of the registered provider referenced by provider_id.",
						Computed:    true,
					},
				},
			},
		},
		"total_spend_usd": schema.StringAttribute{
			Description: "Cumulative spend against this budget in the current month (USD).",
			Computed:    true,
		},
		"usage_pct": schema.StringAttribute{
			Description: "Usage as a percentage of the budget limit.",
			Computed:    true,
		},
		"exhausted": schema.BoolAttribute{
			Description: "True when total_spend_usd >= the budget limit.",
			Computed:    true,
		},
	}
}

// --- Validators ---

type budgetLimitValidator struct{}

func (budgetLimitValidator) Description(_ context.Context) string {
	return "must be a non-negative decimal amount"
}

func (budgetLimitValidator) MarkdownDescription(ctx context.Context) string {
	return budgetLimitValidator{}.Description(ctx)
}

func (budgetLimitValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	v := req.ConfigValue.ValueString()
	if v == "" {
		return
	}
	intPart, frac, hasFrac := strings.Cut(v, ".")
	if intPart == "" {
		resp.Diagnostics.AddError("Invalid budget_limit_usd", "must be a non-negative decimal")
		return
	}
	for _, r := range intPart {
		if r < '0' || r > '9' {
			resp.Diagnostics.AddError("Invalid budget_limit_usd", "must be a non-negative decimal")
			return
		}
	}
	if hasFrac {
		if frac == "" {
			resp.Diagnostics.AddError("Invalid budget_limit_usd", "must be a non-negative decimal")
			return
		}
		for _, r := range frac {
			if r < '0' || r > '9' {
				resp.Diagnostics.AddError("Invalid budget_limit_usd", "must be a non-negative decimal")
				return
			}
		}
	}
}

type budgetTypeValidator struct{}

func (budgetTypeValidator) Description(_ context.Context) string {
	return `must be "per_user" or "pooled"`
}

func (budgetTypeValidator) MarkdownDescription(ctx context.Context) string {
	return budgetTypeValidator{}.Description(ctx)
}

func (budgetTypeValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	switch req.ConfigValue.ValueString() {
	case "per_user", "pooled":
	default:
		resp.Diagnostics.AddError("Invalid budget_type", `must be "per_user" or "pooled"`)
	}
}

type userLimitTypeValidator struct{}

func (userLimitTypeValidator) Description(_ context.Context) string {
	return `must be "capped", "unlimited" or "inherit"`
}

func (userLimitTypeValidator) MarkdownDescription(ctx context.Context) string {
	return userLimitTypeValidator{}.Description(ctx)
}

func (userLimitTypeValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	switch req.ConfigValue.ValueString() {
	case "capped", "unlimited", "inherit":
	default:
		resp.Diagnostics.AddError("Invalid limit_type", `must be "capped", "unlimited" or "inherit"`)
	}
}

type providerLimitTypeValidator struct{}

func (providerLimitTypeValidator) Description(_ context.Context) string {
	return `must be "disabled", "unlimited" or "capped"`
}

func (providerLimitTypeValidator) MarkdownDescription(ctx context.Context) string {
	return providerLimitTypeValidator{}.Description(ctx)
}

func (providerLimitTypeValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	switch req.ConfigValue.ValueString() {
	case "disabled", "unlimited", "capped":
	default:
		resp.Diagnostics.AddError("Invalid limit_type", `must be "disabled", "unlimited" or "capped"`)
	}
}

type uuidValidator struct{}

func (uuidValidator) Description(_ context.Context) string {
	return "must be a UUID"
}

func (uuidValidator) MarkdownDescription(ctx context.Context) string {
	return uuidValidator{}.Description(ctx)
}

func (uuidValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if !budgetUUIDPattern.MatchString(req.ConfigValue.ValueString()) {
		resp.Diagnostics.AddError("Invalid value", "must be a UUID")
	}
}
