package provider

import (
	"context"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/identityschema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

var budgetUUIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type apiKeyBudgetModel struct {
	budgetCommonModel
	APIKeyID types.String `tfsdk:"api_key_id"`
}

type userBudgetModel struct {
	budgetCommonModel
	UserID                 types.String `tfsdk:"user_id"`
	LimitType              types.String `tfsdk:"limit_type"`
	ResolvedBudgetLimitUSD types.String `tfsdk:"resolved_budget_limit_usd"`
	ResolvedBudgetType     types.String `tfsdk:"resolved_budget_type"`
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

func budgetResourceData(req resource.ConfigureRequest, resp *resource.ConfigureResponse) *providerData {
	if req.ProviderData == nil {
		return nil
	}
	data, ok := req.ProviderData.(*providerData)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *providerData, got: %T", req.ProviderData))
		return nil
	}
	return data
}

func budgetIdentitySchema(ownerAttr, description string) identityschema.Schema {
	return identityschema.Schema{Attributes: map[string]identityschema.Attribute{
		"organization_id": identityschema.StringAttribute{Description: "Organization ID.", RequiredForImport: true},
		ownerAttr:         identityschema.StringAttribute{Description: description, RequiredForImport: true},
	}}
}

// --- API Key Budget Resource ---

func NewAPIKeyBudgetResource() resource.Resource { return &apiKeyBudgetResource{} }

type apiKeyBudgetResource struct{ data *providerData }

var _ resource.ResourceWithIdentity = (*apiKeyBudgetResource)(nil)
var _ resource.ResourceWithModifyPlan = (*apiKeyBudgetResource)(nil)

func (r *apiKeyBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_api_key_budget"
}

func (r *apiKeyBudgetResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = budgetIdentitySchema("api_key_id", "ID of the API key.")
}

func (r *apiKeyBudgetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := commonBudgetAttributes()
	attrs["api_key_id"] = schema.StringAttribute{
		Description:   "Lower-case UUID of the API key whose spend this budget limits. Changing it forces replacement.",
		Required:      true,
		Validators:    []validator.String{lowerUUIDValidator{attribute: "api_key_id"}},
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	resp.Schema = schema.Schema{
		Description: "Manages the spend budget of one API key: the total limit in USD and optional per-provider limits.",
		Attributes:  attrs,
	}
}

func (r *apiKeyBudgetResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return commonBudgetConfigValidators()
}

func (r *apiKeyBudgetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = budgetResourceData(req, resp)
}

func apiKeyBudgetOwner(id string) budgetOwner {
	return budgetOwner{resourceType: "api_key", ownerAttr: "api_key_id", kind: "API key", id: id}
}

func (r *apiKeyBudgetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics, resp.Identity, true)
}

func (r *apiKeyBudgetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics, resp.Identity, false)
}

func (r *apiKeyBudgetResource) write(ctx context.Context, planned tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, identity *tfsdk.ResourceIdentity, creating bool) {
	var plan apiKeyBudgetModel
	diags.Append(planned.Get(ctx, &plan)...)
	if diags.HasError() {
		return
	}
	ownerID := plan.APIKeyID.ValueString()
	result, orgID, saved := writeBudget(ctx, r.data, &plan.budgetCommonModel, apiKeyBudgetOwner(ownerID), expandBudgetConfig(&plan.budgetCommonModel), func(orgID string) budgetAPI {
		return apiKeyBudgetAPI(r.data.client, orgID, ownerID)
	}, creating, diags)
	if !saved {
		return
	}
	flattenBudgetCommon(&plan.budgetCommonModel, result.Settings, result.Status, plan.ProviderBudgets != nil && len(plan.ProviderBudgets) == 0)
	plan.ID = types.StringValue(ownerID)
	plan.OrganizationID = types.StringValue(orgID)
	diags.Append(state.Set(ctx, &plan)...)
	budgetSetIdentity(ctx, diags, identity, orgID, "api_key_id", ownerID)
}

func (r *apiKeyBudgetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state apiKeyBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	orgID, ok := budgetResolveOrganization(r.data, budgetModelOrganization(&state.budgetCommonModel), &resp.Diagnostics)
	if !ok {
		return
	}
	ownerID := state.APIKeyID.ValueString()
	result, err := apiKeyBudgetAPI(r.data.client, orgID, ownerID).get(ctx)
	if err != nil {
		if apiErrorStatus(err) == http.StatusNotFound {
			resp.State.RemoveResource(ctx)
			return
		}
		addBudgetAPIError(&resp.Diagnostics, "read", "API key", err)
		return
	}
	flattenBudgetCommon(&state.budgetCommonModel, result.Settings, result.Status, state.ProviderBudgets != nil && len(state.ProviderBudgets) == 0)
	state.OrganizationID = types.StringValue(orgID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	budgetSetIdentity(ctx, &resp.Diagnostics, resp.Identity, orgID, "api_key_id", ownerID)
}

func (r *apiKeyBudgetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state apiKeyBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	orgID, ok := budgetResolveOrganization(r.data, budgetModelOrganization(&state.budgetCommonModel), &resp.Diagnostics)
	if !ok {
		return
	}
	if err := deleteBudget(ctx, apiKeyBudgetAPI(r.data.client, orgID, state.APIKeyID.ValueString())); err != nil {
		addBudgetAPIError(&resp.Diagnostics, "delete", "API key", err)
	}
}

func (r *apiKeyBudgetResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	modifyBudgetPlan(ctx, req, resp)
}

func (r *apiKeyBudgetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importBudgetState(ctx, r.data, apiKeyBudgetOwner(""), req, resp)
}

// --- User Budget Resource ---

func NewUserBudgetResource() resource.Resource { return &userBudgetResource{} }

type userBudgetResource struct{ data *providerData }

var _ resource.ResourceWithIdentity = (*userBudgetResource)(nil)
var _ resource.ResourceWithModifyPlan = (*userBudgetResource)(nil)

func (r *userBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user_budget"
}

func (r *userBudgetResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = budgetIdentitySchema("user_id", "ID of the user.")
}

func (r *userBudgetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := commonBudgetAttributes()
	attrs["budget_limit_usd"] = schema.StringAttribute{
		Description:   "Maximum allowed spend in USD across all providers. Required when limit_type is \"capped\"; must not be set for \"unlimited\" or \"inherit\".",
		Optional:      true,
		Validators:    []validator.String{budgetLimitValidator{}},
		PlanModifiers: []planmodifier.String{numericStringPlanModifier{}},
	}
	attrs["user_id"] = schema.StringAttribute{
		Description:   "Lower-case user UUID (not an email address) whose spend this budget limits. Changing it forces replacement.",
		Required:      true,
		Validators:    []validator.String{lowerUUIDValidator{attribute: "user_id", notEmail: true}},
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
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
		Description: "Where an inherited limit comes from: the user, a team budget or the organization.",
		Computed:    true,
	}
	resp.Schema = schema.Schema{Description: "Manages the spend budget of one user.", Attributes: attrs}
}

func (r *userBudgetResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{userZeroLimitValidator{}, userLimitForbidValidator{}, userLimitRequireValidator{}, providerDuplicatesValidator{}}
}

func (r *userBudgetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = budgetResourceData(req, resp)
}

func userBudgetOwner(id string) budgetOwner {
	return budgetOwner{resourceType: "user", ownerAttr: "user_id", kind: "user", id: id}
}

func flattenUserBudget(state *userBudgetModel, result budgetSnapshot) {
	flattenBudgetCommon(&state.budgetCommonModel, result.Settings, result.Status, state.ProviderBudgets != nil && len(state.ProviderBudgets) == 0)
	state.LimitType = stringOrNull(string(result.Settings.LimitType))
	if result.Settings.LimitType != kimchiapi.BudgetLimitTypeCapped {
		state.BudgetLimitUSD = types.StringNull()
	}
	state.ResolvedBudgetLimitUSD = stringOrNull(normalizeLimit(result.ResolvedBudgetLimitUSD))
	state.ResolvedBudgetType = stringOrNull(result.ResolvedBudgetType)
}

func (r *userBudgetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics, resp.Identity, true)
}

func (r *userBudgetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics, resp.Identity, false)
}

func (r *userBudgetResource) write(ctx context.Context, planned tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, identity *tfsdk.ResourceIdentity, creating bool) {
	var plan userBudgetModel
	diags.Append(planned.Get(ctx, &plan)...)
	if diags.HasError() {
		return
	}
	ownerID := plan.UserID.ValueString()
	cfg := expandBudgetConfig(&plan.budgetCommonModel)
	cfg.LimitType = kimchiapi.BudgetLimitType(plan.LimitType.ValueString())
	result, orgID, saved := writeBudget(ctx, r.data, &plan.budgetCommonModel, userBudgetOwner(ownerID), cfg, func(orgID string) budgetAPI {
		return userBudgetAPI(r.data.client, orgID, ownerID)
	}, creating, diags)
	if !saved {
		return
	}
	flattenUserBudget(&plan, result)
	plan.ID = types.StringValue(ownerID)
	plan.OrganizationID = types.StringValue(orgID)
	diags.Append(state.Set(ctx, &plan)...)
	budgetSetIdentity(ctx, diags, identity, orgID, "user_id", ownerID)
}

func (r *userBudgetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state userBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	orgID, ok := budgetResolveOrganization(r.data, budgetModelOrganization(&state.budgetCommonModel), &resp.Diagnostics)
	if !ok {
		return
	}
	ownerID := state.UserID.ValueString()
	result, err := userBudgetAPI(r.data.client, orgID, ownerID).get(ctx)
	if err != nil {
		if apiErrorStatus(err) == http.StatusNotFound {
			resp.State.RemoveResource(ctx)
			return
		}
		addBudgetAPIError(&resp.Diagnostics, "read", "user", err)
		return
	}
	flattenUserBudget(&state, result)
	state.OrganizationID = types.StringValue(orgID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	budgetSetIdentity(ctx, &resp.Diagnostics, resp.Identity, orgID, "user_id", ownerID)
}

func (r *userBudgetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state userBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	orgID, ok := budgetResolveOrganization(r.data, budgetModelOrganization(&state.budgetCommonModel), &resp.Diagnostics)
	if !ok {
		return
	}
	if err := deleteBudget(ctx, userBudgetAPI(r.data.client, orgID, state.UserID.ValueString())); err != nil {
		addBudgetAPIError(&resp.Diagnostics, "delete", "user", err)
	}
}

func (r *userBudgetResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	modifyBudgetPlan(ctx, req, resp)
}

func (r *userBudgetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importBudgetState(ctx, r.data, userBudgetOwner(""), req, resp)
}

// --- Team Budget Resource ---

func NewTeamBudgetResource() resource.Resource { return &teamBudgetResource{} }

type teamBudgetResource struct{ data *providerData }

var _ resource.ResourceWithIdentity = (*teamBudgetResource)(nil)
var _ resource.ResourceWithModifyPlan = (*teamBudgetResource)(nil)

func (r *teamBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_team_budget"
}

func (r *teamBudgetResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = budgetIdentitySchema("team_id", "ID of the team.")
}

func (r *teamBudgetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := commonBudgetAttributes()
	attrs["team_id"] = schema.StringAttribute{
		Description:   "Lower-case UUID of the team whose spend this budget limits. Changing it forces replacement.",
		Required:      true,
		Validators:    []validator.String{lowerUUIDValidator{attribute: "team_id"}},
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	attrs["budget_type"] = schema.StringAttribute{
		Description:   "How budget spend is tracked: \"per_user\" or \"pooled\". When not set, a new budget is per_user and an existing budget keeps its current type.",
		Optional:      true,
		Computed:      true,
		Validators:    []validator.String{budgetTypeValidator{}},
		PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
	}
	resp.Schema = schema.Schema{Description: "Manages the spend budget of one team.", Attributes: attrs}
}

func (r *teamBudgetResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return commonBudgetConfigValidators()
}

func (r *teamBudgetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = budgetResourceData(req, resp)
}

func teamBudgetOwner(id string) budgetOwner {
	return budgetOwner{resourceType: "team", ownerAttr: "team_id", kind: "team", id: id}
}

func (r *teamBudgetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics, resp.Identity, true)
}

func (r *teamBudgetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics, resp.Identity, false)
}

func (r *teamBudgetResource) write(ctx context.Context, planned tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, identity *tfsdk.ResourceIdentity, creating bool) {
	var plan teamBudgetModel
	diags.Append(planned.Get(ctx, &plan)...)
	if diags.HasError() {
		return
	}
	ownerID := plan.TeamID.ValueString()
	cfg := expandBudgetConfig(&plan.budgetCommonModel)
	cfg.BudgetType = kimchiapi.BudgetType(plan.BudgetType.ValueString())
	result, orgID, saved := writeBudget(ctx, r.data, &plan.budgetCommonModel, teamBudgetOwner(ownerID), cfg, func(orgID string) budgetAPI {
		return teamBudgetAPI(r.data.client, orgID, ownerID)
	}, creating, diags)
	if !saved {
		return
	}
	flattenBudgetCommon(&plan.budgetCommonModel, result.Settings, result.Status, plan.ProviderBudgets != nil && len(plan.ProviderBudgets) == 0)
	plan.ID = types.StringValue(ownerID)
	plan.OrganizationID = types.StringValue(orgID)
	plan.BudgetType = stringOrNull(string(result.Settings.BudgetType))
	diags.Append(state.Set(ctx, &plan)...)
	budgetSetIdentity(ctx, diags, identity, orgID, "team_id", ownerID)
}

func (r *teamBudgetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state teamBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	orgID, ok := budgetResolveOrganization(r.data, budgetModelOrganization(&state.budgetCommonModel), &resp.Diagnostics)
	if !ok {
		return
	}
	ownerID := state.TeamID.ValueString()
	result, err := teamBudgetAPI(r.data.client, orgID, ownerID).get(ctx)
	if err != nil {
		if apiErrorStatus(err) == http.StatusNotFound {
			resp.State.RemoveResource(ctx)
			return
		}
		addBudgetAPIError(&resp.Diagnostics, "read", "team", err)
		return
	}
	flattenBudgetCommon(&state.budgetCommonModel, result.Settings, result.Status, state.ProviderBudgets != nil && len(state.ProviderBudgets) == 0)
	state.OrganizationID = types.StringValue(orgID)
	state.BudgetType = stringOrNull(string(result.Settings.BudgetType))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	budgetSetIdentity(ctx, &resp.Diagnostics, resp.Identity, orgID, "team_id", ownerID)
}

func (r *teamBudgetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state teamBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	orgID, ok := budgetResolveOrganization(r.data, budgetModelOrganization(&state.budgetCommonModel), &resp.Diagnostics)
	if !ok {
		return
	}
	if err := deleteBudget(ctx, teamBudgetAPI(r.data.client, orgID, state.TeamID.ValueString())); err != nil {
		addBudgetAPIError(&resp.Diagnostics, "delete", "team", err)
	}
}

func (r *teamBudgetResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	modifyBudgetPlan(ctx, req, resp)
}

func (r *teamBudgetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importBudgetState(ctx, r.data, teamBudgetOwner(""), req, resp)
}

// --- Organization Budget Resource ---

func NewOrganizationBudgetResource() resource.Resource { return &organizationBudgetResource{} }

type organizationBudgetResource struct{ data *providerData }

var _ resource.ResourceWithIdentity = (*organizationBudgetResource)(nil)
var _ resource.ResourceWithModifyPlan = (*organizationBudgetResource)(nil)

func (r *organizationBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_organization_budget"
}

func (r *organizationBudgetResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = budgetIdentitySchema("budget_type", "Budget type (per_user or pooled).")
}

func (r *organizationBudgetResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := commonBudgetAttributes()
	attrs["budget_type"] = schema.StringAttribute{
		Description:   "How budget spend is tracked. Also identifies the budget: an organization holds one budget per type. Changing it forces replacement.",
		Required:      true,
		Validators:    []validator.String{budgetTypeValidator{}},
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	resp.Schema = schema.Schema{Description: "Manages one organization spend budget (per budget type).", Attributes: attrs}
}

func (r *organizationBudgetResource) ConfigValidators(context.Context) []resource.ConfigValidator {
	return commonBudgetConfigValidators()
}

func (r *organizationBudgetResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	r.data = budgetResourceData(req, resp)
}

func organizationBudgetOwner(id string) budgetOwner {
	return budgetOwner{resourceType: "organization", ownerAttr: "budget_type", kind: "organization", id: id}
}

func (r *organizationBudgetResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics, resp.Identity, true)
}

func (r *organizationBudgetResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	r.write(ctx, req.Plan, &resp.State, &resp.Diagnostics, resp.Identity, false)
}

func (r *organizationBudgetResource) write(ctx context.Context, planned tfsdk.Plan, state *tfsdk.State, diags *diag.Diagnostics, identity *tfsdk.ResourceIdentity, creating bool) {
	var plan organizationBudgetModel
	diags.Append(planned.Get(ctx, &plan)...)
	if diags.HasError() {
		return
	}
	budgetType := kimchiapi.BudgetType(plan.BudgetType.ValueString())
	cfg := expandBudgetConfig(&plan.budgetCommonModel)
	cfg.BudgetType = budgetType
	result, orgID, saved := writeBudget(ctx, r.data, &plan.budgetCommonModel, organizationBudgetOwner(string(budgetType)), cfg, func(orgID string) budgetAPI {
		return organizationBudgetAPI(r.data.client, orgID, budgetType)
	}, creating, diags)
	if !saved {
		return
	}
	flattenBudgetCommon(&plan.budgetCommonModel, result.Settings, result.Status, plan.ProviderBudgets != nil && len(plan.ProviderBudgets) == 0)
	plan.ID = types.StringValue(string(result.Settings.BudgetType))
	plan.OrganizationID = types.StringValue(orgID)
	plan.BudgetType = stringOrNull(string(result.Settings.BudgetType))
	diags.Append(state.Set(ctx, &plan)...)
	budgetSetIdentity(ctx, diags, identity, orgID, "budget_type", string(budgetType))
}

func (r *organizationBudgetResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state organizationBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	orgID, ok := budgetResolveOrganization(r.data, budgetModelOrganization(&state.budgetCommonModel), &resp.Diagnostics)
	if !ok {
		return
	}
	budgetType := kimchiapi.BudgetType(state.BudgetType.ValueString())
	result, err := organizationBudgetAPI(r.data.client, orgID, budgetType).get(ctx)
	if err != nil {
		if apiErrorStatus(err) == http.StatusNotFound {
			resp.State.RemoveResource(ctx)
			return
		}
		addBudgetAPIError(&resp.Diagnostics, "read", "organization", err)
		return
	}
	flattenBudgetCommon(&state.budgetCommonModel, result.Settings, result.Status, state.ProviderBudgets != nil && len(state.ProviderBudgets) == 0)
	state.OrganizationID = types.StringValue(orgID)
	state.BudgetType = stringOrNull(string(result.Settings.BudgetType))
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
	budgetSetIdentity(ctx, &resp.Diagnostics, resp.Identity, orgID, "budget_type", string(budgetType))
}

func (r *organizationBudgetResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state organizationBudgetModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	orgID, ok := budgetResolveOrganization(r.data, budgetModelOrganization(&state.budgetCommonModel), &resp.Diagnostics)
	if !ok {
		return
	}
	budgetType := kimchiapi.BudgetType(state.BudgetType.ValueString())
	if err := deleteBudget(ctx, organizationBudgetAPI(r.data.client, orgID, budgetType)); err != nil {
		addBudgetAPIError(&resp.Diagnostics, "delete", "organization", err)
	}
}

func (r *organizationBudgetResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	modifyBudgetPlan(ctx, req, resp)
}

func (r *organizationBudgetResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	importBudgetState(ctx, r.data, organizationBudgetOwner(""), req, resp)
}

// --- Shared schema and validators ---

func commonBudgetAttributes() map[string]schema.Attribute {
	return map[string]schema.Attribute{
		"id": schema.StringAttribute{
			Description:   "ID of the budget owner: the API key, user or team ID, or the budget type for the organization.",
			Computed:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
		},
		"organization_id": schema.StringAttribute{
			Description:   "Organization ID. Defaults to the provider-resolved organization. Changing it forces replacement.",
			Optional:      true,
			Computed:      true,
			PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplaceIfConfigured(), stringplanmodifier.UseStateForUnknown()},
		},
		"budget_limit_usd": schema.StringAttribute{
			Description:   "Maximum allowed spend in USD across all providers (decimal string). 0 means no limit.",
			Required:      true,
			Validators:    []validator.String{budgetLimitValidator{}},
			PlanModifiers: []planmodifier.String{numericStringPlanModifier{}},
		},
		"provider_budgets": schema.ListNestedAttribute{
			Description: "Optional per-provider limits enforced in addition to the total budget.",
			Optional:    true,
			NestedObject: schema.NestedAttributeObject{
				Validators: []validator.Object{providerEntryValidator{}},
				Attributes: map[string]schema.Attribute{
					"provider": schema.StringAttribute{
						Description: "Canonical provider slug (e.g. \"openai\"). Set either this or provider_id.",
						Optional:    true,
					},
					"provider_id": schema.StringAttribute{
						Description: "Lower-case registered-provider UUID. Set either this or provider.",
						Optional:    true,
						Validators:  []validator.String{lowerUUIDValidator{attribute: "provider_id"}},
					},
					"limit_type": schema.StringAttribute{
						Description: "Provider limit: \"disabled\", \"unlimited\" or \"capped\".",
						Required:    true,
						Validators:  []validator.String{providerLimitTypeValidator{}},
					},
					"budget_limit_usd": schema.StringAttribute{
						Description:   "Per-provider cap in USD; required and greater than 0 when limit_type is \"capped\".",
						Optional:      true,
						Validators:    []validator.String{budgetLimitValidator{}},
						PlanModifiers: []planmodifier.String{numericStringPlanModifier{}},
					},
					"usage_usd":     schema.StringAttribute{Description: "Cumulative monthly spend for this provider.", Computed: true},
					"provider_name": schema.StringAttribute{Description: "Name of the registered provider referenced by provider_id.", Computed: true},
				},
			},
		},
		"total_spend_usd": schema.StringAttribute{Description: "Cumulative spend against this budget in the current month (USD).", Computed: true},
		"usage_pct":       schema.StringAttribute{Description: "Usage as a percentage of the budget limit.", Computed: true},
		"exhausted":       schema.BoolAttribute{Description: "True when total_spend_usd >= the budget limit.", Computed: true},
	}
}

func commonBudgetConfigValidators() []resource.ConfigValidator {
	return []resource.ConfigValidator{providerDuplicatesValidator{}, zeroLimitWarningValidator{}}
}

type budgetLimitValidator struct{}

func (budgetLimitValidator) Description(context.Context) string {
	return "must be a non-negative decimal amount with at most 6 decimal places"
}

func (v budgetLimitValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (budgetLimitValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	value := req.ConfigValue.ValueString()
	invalid := func() {
		resp.Diagnostics.AddError("Invalid budget_limit_usd", "Must be a non-negative decimal with at least one integer digit, for example 100 or 100.25.")
	}
	if value == "" {
		resp.Diagnostics.AddError("Invalid budget_limit_usd", "Must not be empty. Use a non-negative decimal amount, for example format(\"%.2f\", ...).")
		return
	}
	integer, fraction, hasFraction := strings.Cut(value, ".")
	if integer == "" {
		invalid()
		return
	}
	for _, char := range integer {
		if char < '0' || char > '9' {
			invalid()
			return
		}
	}
	if !hasFraction {
		return
	}
	if fraction == "" {
		invalid()
		return
	}
	for _, char := range fraction {
		if char < '0' || char > '9' {
			invalid()
			return
		}
	}
	if len(fraction) > 6 {
		resp.Diagnostics.AddError("Invalid budget_limit_usd", "Must have at most 6 decimal places. Round the configured value explicitly, for example with format(\"%.2f\", ...).")
	}
}

type budgetTypeValidator struct{}

func (budgetTypeValidator) Description(context.Context) string {
	return `must be "per_user" or "pooled"`
}
func (v budgetTypeValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (budgetTypeValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if !req.ConfigValue.IsNull() && !req.ConfigValue.IsUnknown() && req.ConfigValue.ValueString() != "per_user" && req.ConfigValue.ValueString() != "pooled" {
		resp.Diagnostics.AddError("Invalid budget_type", `must be "per_user" or "pooled"`)
	}
}

type userLimitTypeValidator struct{}

func (userLimitTypeValidator) Description(context.Context) string {
	return `must be "capped", "unlimited" or "inherit"`
}
func (v userLimitTypeValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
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

func (providerLimitTypeValidator) Description(context.Context) string {
	return `must be "disabled", "unlimited" or "capped"`
}
func (v providerLimitTypeValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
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

type lowerUUIDValidator struct {
	attribute string
	notEmail  bool
}

func (lowerUUIDValidator) Description(context.Context) string { return "must be a UUID in lower case" }
func (v lowerUUIDValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (v lowerUUIDValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	if err := validateLowerUUID(v.attribute, req.ConfigValue.ValueString()); err != nil {
		detail := "Must be a UUID in lower case."
		if v.notEmail {
			detail = "Must be a UUID in lower case, not an email address."
		}
		resp.Diagnostics.AddError("Invalid "+v.attribute, detail)
	}
}

func validateLowerUUID(attribute, value string) error {
	if !budgetUUIDPattern.MatchString(value) {
		if attribute == "user_id" {
			return fmt.Errorf("%s %q must be a UUID in lower case, not an email address", attribute, value)
		}
		return fmt.Errorf("%s %q must be a UUID in lower case", attribute, value)
	}
	return nil
}

type userZeroLimitValidator struct{}

func (userZeroLimitValidator) Description(context.Context) string {
	return "budget_limit_usd \"0\" means unlimited for user budgets: set limit_type = \"unlimited\" instead"
}
func (v userZeroLimitValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (userZeroLimitValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var limit, limitType types.String
	if diags := req.Config.GetAttribute(ctx, path.Root("budget_limit_usd"), &limit); diags.HasError() {
		return
	}
	if diags := req.Config.GetAttribute(ctx, path.Root("limit_type"), &limitType); diags.HasError() {
		return
	}
	if limitType.IsUnknown() || limit.IsNull() || limit.IsUnknown() || effectiveUserLimitType(limitType) != "capped" {
		return
	}
	if value, ok := new(big.Rat).SetString(limit.ValueString()); ok && value.Sign() == 0 {
		resp.Diagnostics.AddError("Invalid budget_limit_usd", "A zero cap is not representable for user budgets: the API converts it to unlimited. Set limit_type = \"unlimited\" and remove budget_limit_usd instead.")
	}
}

func effectiveUserLimitType(limitType types.String) string {
	if limitType.IsNull() {
		return "capped"
	}
	return limitType.ValueString()
}

type userLimitForbidValidator struct{}

func (userLimitForbidValidator) Description(context.Context) string {
	return "budget_limit_usd must not be set when limit_type is \"unlimited\" or \"inherit\""
}
func (v userLimitForbidValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (v userLimitForbidValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var limit, limitType types.String
	if diags := req.Config.GetAttribute(ctx, path.Root("budget_limit_usd"), &limit); diags.HasError() {
		return
	}
	if diags := req.Config.GetAttribute(ctx, path.Root("limit_type"), &limitType); diags.HasError() {
		return
	}
	if limitType.IsUnknown() || limit.IsNull() || limit.IsUnknown() || effectiveUserLimitType(limitType) == "capped" {
		return
	}
	resp.Diagnostics.AddError("Invalid budget_limit_usd", "budget_limit_usd is ignored when limit_type is "+limitType.ValueString()+": the API stores no cap. Remove budget_limit_usd, or set limit_type = \"capped\".")
}

type userLimitRequireValidator struct{}

func (userLimitRequireValidator) Description(context.Context) string {
	return "budget_limit_usd is required when limit_type is \"capped\""
}
func (v userLimitRequireValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (userLimitRequireValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var limit, limitType types.String
	if diags := req.Config.GetAttribute(ctx, path.Root("budget_limit_usd"), &limit); diags.HasError() {
		return
	}
	if diags := req.Config.GetAttribute(ctx, path.Root("limit_type"), &limitType); diags.HasError() {
		return
	}
	if limitType.IsUnknown() || effectiveUserLimitType(limitType) != "capped" || !limit.IsNull() {
		return
	}
	resp.Diagnostics.AddError("Missing budget_limit_usd", "budget_limit_usd is required when limit_type is capped")
}

type providerEntryValidator struct{}

func (providerEntryValidator) Description(context.Context) string {
	return "exactly one of provider or provider_id must be set; provider_id entries accept only capped or unlimited limits; capped entries require a positive budget_limit_usd"
}
func (v providerEntryValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (providerEntryValidator) ValidateObject(_ context.Context, req validator.ObjectRequest, resp *validator.ObjectResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	attrs := req.ConfigValue.Attributes()
	provider, _ := attrs["provider"].(types.String)
	providerID, _ := attrs["provider_id"].(types.String)
	limitType, _ := attrs["limit_type"].(types.String)
	limit, _ := attrs["budget_limit_usd"].(types.String)
	if provider.IsUnknown() || providerID.IsUnknown() || limitType.IsUnknown() || limit.IsUnknown() {
		return
	}

	hasProvider := !provider.IsNull() && provider.ValueString() != ""
	hasProviderID := !providerID.IsNull() && providerID.ValueString() != ""
	switch {
	case hasProvider && hasProviderID:
		resp.Diagnostics.AddError("Invalid provider_budgets entry", "sets both provider and provider_id: set exactly one")
		return
	case !hasProvider && !hasProviderID:
		resp.Diagnostics.AddError("Invalid provider_budgets entry", "either provider or provider_id must be set")
		return
	}
	if hasProviderID {
		if err := validateLowerUUID("provider_id", providerID.ValueString()); err != nil {
			resp.Diagnostics.AddError("Invalid provider_budgets entry", err.Error())
			return
		}
		if limitType.ValueString() != "capped" && limitType.ValueString() != "unlimited" {
			resp.Diagnostics.AddError("Invalid provider_budgets entry", "entries with a provider_id must be capped or unlimited")
			return
		}
	}
	if limitType.ValueString() != "capped" {
		return
	}
	if limit.IsNull() || limit.ValueString() == "" {
		resp.Diagnostics.AddError("Invalid provider_budgets entry", "budget_limit_usd is required when limit_type is capped")
		return
	}
	if value, ok := new(big.Rat).SetString(limit.ValueString()); ok && value.Sign() == 0 {
		resp.Diagnostics.AddError("Invalid provider_budgets entry", "A capped provider entry with 0 limits nothing. Set a positive cap, or use limit_type \"disabled\" to block the provider or \"unlimited\".")
	}
}

type providerDuplicatesValidator struct{}

func (providerDuplicatesValidator) Description(context.Context) string {
	return "each provider may appear in only one provider_budgets entry"
}
func (v providerDuplicatesValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (providerDuplicatesValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var entries []providerBudgetModel
	if diags := req.Config.GetAttribute(ctx, path.Root("provider_budgets"), &entries); diags.HasError() {
		return
	}
	seenSlug, seenID := map[string]bool{}, map[string]bool{}
	for _, entry := range entries {
		if !entry.Provider.IsNull() && !entry.Provider.IsUnknown() && entry.Provider.ValueString() != "" {
			if seenSlug[entry.Provider.ValueString()] {
				resp.Diagnostics.AddError("Invalid provider_budgets entry", fmt.Sprintf("provider %q is listed more than once: each provider may appear in only one entry", entry.Provider.ValueString()))
				return
			}
			seenSlug[entry.Provider.ValueString()] = true
		}
		if !entry.ProviderID.IsNull() && !entry.ProviderID.IsUnknown() && entry.ProviderID.ValueString() != "" {
			if seenID[entry.ProviderID.ValueString()] {
				resp.Diagnostics.AddError("Invalid provider_budgets entry", fmt.Sprintf("provider_id %s is listed more than once: each provider may appear in only one entry", entry.ProviderID.ValueString()))
				return
			}
			seenID[entry.ProviderID.ValueString()] = true
		}
	}
}

type zeroLimitWarningValidator struct{}

func (zeroLimitWarningValidator) Description(context.Context) string {
	return "warns when a zero total limit and no provider entries make the budget ineffective"
}
func (v zeroLimitWarningValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}
func (zeroLimitWarningValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var limit types.String
	var entries types.List
	if diags := req.Config.GetAttribute(ctx, path.Root("budget_limit_usd"), &limit); diags.HasError() {
		return
	}
	if diags := req.Config.GetAttribute(ctx, path.Root("provider_budgets"), &entries); diags.HasError() {
		return
	}
	if limit.IsNull() || limit.IsUnknown() || entries.IsUnknown() || len(entries.Elements()) > 0 {
		return
	}
	if value, ok := new(big.Rat).SetString(limit.ValueString()); ok && value.Sign() == 0 {
		resp.Diagnostics.AddWarning("This budget limits nothing", "budget_limit_usd is 0 and provider_budgets is empty. For this budget, 0 means no limit and does not stop spending.")
	}
}
