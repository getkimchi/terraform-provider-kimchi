package provider

import (
	"context"
	"fmt"
	"math/big"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-timeouts/resource/timeouts"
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

// Budget family resources: kimchi_api_key_budget, kimchi_user_budget,
// kimchi_team_budget, kimchi_organization_budget.
// All share a common config schema (limit, budget_type, limit_type,
// provider_budgets) with computed monthly spend status.

var budgetUUIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// --- Shared models ---

type budgetCommonModel struct {
	ID              types.String          `tfsdk:"id"`
	OrganizationID  types.String          `tfsdk:"organization_id"`
	BudgetLimitUSD  types.String          `tfsdk:"budget_limit_usd"`
	ProviderBudgets []providerBudgetModel `tfsdk:"provider_budgets"`
	TotalSpendUSD   types.String          `tfsdk:"total_spend_usd"`
	UsagePct        types.String          `tfsdk:"usage_pct"`
	Exhausted       types.Bool            `tfsdk:"exhausted"`
	Timeouts        timeouts.Value        `tfsdk:"timeouts"`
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
	// budget_limit_usd: config-managed. The API echoes as fixed6
	// ("500.000000"); keep the configured representation when numerically
	// equal, adopt the trimmed remote on drift, keep null for zero-storage.
	if m.BudgetLimitUSD.IsNull() {
		if v, ok := new(big.Rat).SetString(cfg.BudgetLimitUSD); !ok || v.Sign() != 0 {
			m.BudgetLimitUSD = stringOrNull(normalizeLimit(cfg.BudgetLimitUSD))
		}
	} else if !numericEqual(m.BudgetLimitUSD.ValueString(), cfg.BudgetLimitUSD) {
		m.BudgetLimitUSD = stringOrNull(normalizeLimit(cfg.BudgetLimitUSD))
	}

	m.TotalSpendUSD = stringOrNull(status.TotalSpendUSD)
	m.UsagePct = stringOrNull(status.UsagePct)
	m.Exhausted = types.BoolValue(status.Exhausted)

	// provider_budgets: preserve the plan's null-vs-empty distinction.
	// A remote list that became empty while entries were configured is
	// drift and surfaces (the remote is authoritative).
	if len(cfg.ProviderBudgets) == 0 {
		if len(m.ProviderBudgets) > 0 {
			m.ProviderBudgets = nil
		}
		return
	}
	merged := make([]providerBudgetModel, 0, len(cfg.ProviderBudgets))
	for _, p := range cfg.ProviderBudgets {
		entry := providerBudgetModel{
			Provider:       stringOrNull(p.Provider),
			ProviderID:     stringOrNull(p.ProviderID),
			LimitType:      types.StringValue(string(p.LimitType)),
			BudgetLimitUSD: providerLimitOrNull(p.BudgetLimitUSD),
			UsageUSD:       stringOrNull(p.UsageUSD),
			ProviderName:   stringOrNull(p.ProviderName),
		}
		// Keep the configured entry's representation when the remote is
		// numerically equal (the fixed6 echo).
		for _, c := range m.ProviderBudgets {
			if sameFakeProviderEntry(c, entry) {
				if numericEqual(c.BudgetLimitUSD.ValueString(), p.BudgetLimitUSD) {
					entry.BudgetLimitUSD = c.BudgetLimitUSD
				}
				break
			}
		}
		merged = append(merged, entry)
	}
	m.ProviderBudgets = merged
}

// providerLimitOrNull treats a zero remote limit as no limit: unlimited and
// disabled provider entries carry no budget_limit_usd, but the API echoes
// them as "0.000000".
func providerLimitOrNull(s string) types.String {
	if v, ok := new(big.Rat).SetString(s); ok && v.Sign() == 0 {
		return types.StringNull()
	}
	return stringOrNull(s)
}

// numericEqual compares two decimal strings numerically ("500.00" equals
// "500.000000"). Unparseable values compare by string.
func numericEqual(a, b string) bool {
	if a == b {
		return true
	}
	ra, okA := new(big.Rat).SetString(a)
	rb, okB := new(big.Rat).SetString(b)
	return okA && okB && ra.Cmp(rb) == 0
}

// trimLimit strips trailing fractional zeros ("500.000000" -> "500").
func trimLimit(s string) string {
	if !strings.Contains(s, ".") {
		return s
	}
	return strings.TrimRight(strings.TrimRight(s, "0"), ".")
}

// normalizeLimit renders the fixed6 echo as a canonical 2-decimal string
// ("750.000000" -> "750.00"). Used when no configured representation exists
// to preserve (e.g. import) and on drift, so the state always carries a
// canonical 2-decimal limit.
func normalizeLimit(s string) string {
	if r, ok := new(big.Rat).SetString(s); ok {
		return r.FloatString(2)
	}
	return trimLimit(s)
}

// sameFakeProviderEntry reports whether two entries identify the same provider.
func sameFakeProviderEntry(a, b providerBudgetModel) bool {
	ap, bp := a.Provider.ValueString(), b.Provider.ValueString()
	aid, bid := a.ProviderID.ValueString(), b.ProviderID.ValueString()
	if ap != "" || bp != "" {
		return ap == bp
	}
	return aid != "" && aid == bid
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

// budgetSetIdentity populates the resource identity (organization plus the
// owner attribute) on the given response identity. It is a no-op when the
// framework did not supply an identity object (e.g. Terraform < 1.17).
func budgetSetIdentity(ctx context.Context, diags diag.Diagnostics, identity *tfsdk.ResourceIdentity, orgID, ownerAttr, ownerID string) {
	if identity == nil {
		return
	}
	diags.Append(identity.SetAttribute(ctx, path.Root("organization_id"), orgID)...)
	diags.Append(identity.SetAttribute(ctx, path.Root(ownerAttr), ownerID)...)
}

// --- API Key Budget Resource ---

func NewAPIKeyBudgetResource() resource.Resource {
	return &apiKeyBudgetResource{}
}

type apiKeyBudgetResource struct {
	data *providerData
}

var _ resource.ResourceWithIdentity = (*apiKeyBudgetResource)(nil)

func (r *apiKeyBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_api_key_budget"
}

func (r *apiKeyBudgetResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"organization_id": identityschema.StringAttribute{
				Description:       "Organization ID.",
				RequiredForImport: true,
			},
			"api_key_id": identityschema.StringAttribute{
				Description:       "ID of the API key.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *apiKeyBudgetResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := commonBudgetAttributes()
	attrs["api_key_id"] = schema.StringAttribute{
		Description:   "ID of the API key whose spend this budget limits. Changing it forces replacement.",
		Required:      true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	resp.Schema = schema.Schema{
		Description: "Manages the spend budget of one API key: the total limit in USD and optional per-provider limits.",
		Attributes:  attrs,
		Blocks:      map[string]schema.Block{"timeouts": timeouts.BlockAll(ctx)},
	}
}

func (r *apiKeyBudgetResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{providerDuplicatesValidator{}}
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
	budgetSetIdentity(ctx, resp.Diagnostics, resp.Identity, orgID, "api_key_id", apiKeyID)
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
	budgetSetIdentity(ctx, resp.Diagnostics, resp.Identity, orgID, "api_key_id", apiKeyID)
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
	budgetSetIdentity(ctx, resp.Diagnostics, resp.Identity, orgID, "api_key_id", apiKeyID)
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
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("id"), path.Root("api_key_id"), req, resp)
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

var _ resource.ResourceWithIdentity = (*userBudgetResource)(nil)

func (r *userBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_user_budget"
}

func (r *userBudgetResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"organization_id": identityschema.StringAttribute{
				Description:       "Organization ID.",
				RequiredForImport: true,
			},
			"user_id": identityschema.StringAttribute{
				Description:       "ID of the user.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *userBudgetResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := commonBudgetAttributes()
	attrs["budget_limit_usd"] = schema.StringAttribute{
		Description: "Maximum allowed spend in USD across all providers. Required when limit_type is \"capped\"; must not be set for \"unlimited\" or \"inherit\".",
		Optional:    true,
		Validators:  []validator.String{budgetLimitValidator{}},
	}
	attrs["user_id"] = schema.StringAttribute{
		Description:   "ID of the user whose spend this budget limits. Changing it forces replacement.",
		Required:      true,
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
		Description: "How an inherited limit was resolved.",
		Computed:    true,
	}
	resp.Schema = schema.Schema{
		Description: "Manages the spend budget of one user.",
		Attributes:  attrs,
		Blocks:      map[string]schema.Block{"timeouts": timeouts.BlockAll(ctx)},
	}
}

func (r *userBudgetResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{
		userZeroLimitValidator{},
		userLimitForbidValidator{},
		userLimitRequireValidator{},
		providerDuplicatesValidator{},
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
	budgetSetIdentity(ctx, resp.Diagnostics, resp.Identity, orgID, "user_id", userID)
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
	budgetSetIdentity(ctx, resp.Diagnostics, resp.Identity, orgID, "user_id", userID)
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
	budgetSetIdentity(ctx, resp.Diagnostics, resp.Identity, orgID, "user_id", userID)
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
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("id"), path.Root("user_id"), req, resp)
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

var _ resource.ResourceWithIdentity = (*teamBudgetResource)(nil)

func (r *teamBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_team_budget"
}

func (r *teamBudgetResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"organization_id": identityschema.StringAttribute{
				Description:       "Organization ID.",
				RequiredForImport: true,
			},
			"team_id": identityschema.StringAttribute{
				Description:       "ID of the team.",
				RequiredForImport: true,
			},
		},
	}
}

func (r *teamBudgetResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := commonBudgetAttributes()
	attrs["team_id"] = schema.StringAttribute{
		Description:   "ID of the team whose spend this budget limits. Changing it forces replacement.",
		Required:      true,
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
		Validators:    []validator.String{uuidValidator{}},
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
		Blocks:      map[string]schema.Block{"timeouts": timeouts.BlockAll(ctx)},
	}
}

func (r *teamBudgetResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{providerDuplicatesValidator{}}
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
	budgetSetIdentity(ctx, resp.Diagnostics, resp.Identity, orgID, "team_id", teamID)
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
	budgetSetIdentity(ctx, resp.Diagnostics, resp.Identity, orgID, "team_id", teamID)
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
	budgetSetIdentity(ctx, resp.Diagnostics, resp.Identity, orgID, "team_id", teamID)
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
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("id"), path.Root("team_id"), req, resp)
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

var _ resource.ResourceWithIdentity = (*organizationBudgetResource)(nil)

func (r *organizationBudgetResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_organization_budget"
}

func (r *organizationBudgetResource) IdentitySchema(_ context.Context, _ resource.IdentitySchemaRequest, resp *resource.IdentitySchemaResponse) {
	resp.IdentitySchema = identityschema.Schema{
		Attributes: map[string]identityschema.Attribute{
			"organization_id": identityschema.StringAttribute{
				Description:       "Organization ID.",
				RequiredForImport: true,
			},
			"budget_type": identityschema.StringAttribute{
				Description:       "Budget type (per_user or pooled).",
				RequiredForImport: true,
			},
		},
	}
}

func (r *organizationBudgetResource) Schema(ctx context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	attrs := commonBudgetAttributes()
	attrs["budget_type"] = schema.StringAttribute{
		Description:   "How budget spend is tracked. Also identifies the budget: an organization holds one budget per type. Changing it forces replacement.",
		Required:      true,
		Validators:    []validator.String{budgetTypeValidator{}},
		PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
	}
	resp.Schema = schema.Schema{
		Description: "Manages one organization spend budget (per budget type).",
		Attributes:  attrs,
		Blocks:      map[string]schema.Block{"timeouts": timeouts.BlockAll(ctx)},
	}
}

func (r *organizationBudgetResource) ConfigValidators(_ context.Context) []resource.ConfigValidator {
	return []resource.ConfigValidator{providerDuplicatesValidator{}}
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
	budgetSetIdentity(ctx, resp.Diagnostics, resp.Identity, orgID, "budget_type", plan.BudgetType.ValueString())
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
	budgetSetIdentity(ctx, resp.Diagnostics, resp.Identity, orgID, "budget_type", state.BudgetType.ValueString())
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
	budgetSetIdentity(ctx, resp.Diagnostics, resp.Identity, orgID, "budget_type", plan.BudgetType.ValueString())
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
	resource.ImportStatePassthroughWithIdentity(ctx, path.Root("id"), path.Root("budget_type"), req, resp)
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
			Description:   "Budget identifier: the owner key.",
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
			Description: "Maximum allowed spend in USD across all providers (decimal string).",
			Required:    true,
			Validators:  []validator.String{budgetLimitValidator{}},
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

// --- Additional validators (ported from the original implementation) ---

// userZeroLimitValidator rejects budget_limit_usd "0" with limit_type
// "capped": the API converts a zero cap to unlimited, causing an
// inconsistent apply.
type userZeroLimitValidator struct{}

func (userZeroLimitValidator) Description(_ context.Context) string {
	return "budget_limit_usd \"0\" means unlimited for user budgets: set limit_type = \"unlimited\" instead"
}

func (userZeroLimitValidator) MarkdownDescription(ctx context.Context) string {
	return userZeroLimitValidator{}.Description(ctx)
}

func (userZeroLimitValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var limit, limitType types.String
	if diags := req.Config.GetAttribute(ctx, path.Root("budget_limit_usd"), &limit); diags.HasError() {
		return
	}
	if diags := req.Config.GetAttribute(ctx, path.Root("limit_type"), &limitType); diags.HasError() {
		return
	}
	lt := limitType.ValueString()
	if limitType.IsNull() {
		lt = "capped"
	}
	if limitType.IsUnknown() {
		return
	}
	if lt != "capped" || limit.IsNull() || limit.IsUnknown() {
		return
	}
	if v, ok := new(big.Rat).SetString(limit.ValueString()); ok && v.Sign() == 0 {
		resp.Diagnostics.AddError("Invalid budget_limit_usd",
			"A zero cap is not representable for user budgets: the API converts it to unlimited. "+
				"Set limit_type = \"unlimited\" and remove budget_limit_usd instead.")
	}
}

// userLimitForbidValidator rejects budget_limit_usd alongside limit_type
// "unlimited" or "inherit": the API ignores and stores zero, causing an
// inconsistent apply.
type userLimitForbidValidator struct{}

type userLimitRequireValidator struct{}

func (userLimitRequireValidator) Description(_ context.Context) string {
	return "budget_limit_usd is required when limit_type is \"capped\""
}

func (userLimitRequireValidator) MarkdownDescription(ctx context.Context) string {
	return userLimitRequireValidator{}.Description(ctx)
}

func (userLimitRequireValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var limit, limitType types.String
	if diags := req.Config.GetAttribute(ctx, path.Root("budget_limit_usd"), &limit); diags.HasError() {
		return
	}
	if diags := req.Config.GetAttribute(ctx, path.Root("limit_type"), &limitType); diags.HasError() {
		return
	}
	if limitType.IsUnknown() {
		return
	}
	lt := limitType.ValueString()
	if limitType.IsNull() {
		lt = "capped"
	}
	if lt != "capped" || !limit.IsNull() {
		return
	}
	resp.Diagnostics.AddError("Missing budget_limit_usd",
		"budget_limit_usd is required when limit_type is capped")
}

func (userLimitForbidValidator) Description(_ context.Context) string {
	return "budget_limit_usd must not be set when limit_type is \"unlimited\" or \"inherit\""
}

func (userLimitForbidValidator) MarkdownDescription(ctx context.Context) string {
	return userLimitForbidValidator{}.Description(ctx)
}

func (userLimitForbidValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var limit, limitType types.String
	if diags := req.Config.GetAttribute(ctx, path.Root("budget_limit_usd"), &limit); diags.HasError() {
		return
	}
	if diags := req.Config.GetAttribute(ctx, path.Root("limit_type"), &limitType); diags.HasError() {
		return
	}
	if limitType.IsUnknown() {
		return
	}
	lt := limitType.ValueString()
	if limitType.IsNull() {
		lt = "capped"
	}
	if lt == "capped" || limit.IsNull() || limit.IsUnknown() {
		return
	}
	resp.Diagnostics.AddError("Invalid budget_limit_usd",
		"budget_limit_usd is ignored when limit_type is "+lt+": the API stores no cap. "+
			"Remove budget_limit_usd, or set limit_type = \"capped\".")
}

// providerEntryValidator validates one provider_budgets entry: provider
// XOR provider_id, provider_id must be a UUID, capped entries need a
// budget_limit_usd, and provider_id entries accept only capped or unlimited.
type providerEntryValidator struct{}

func (providerEntryValidator) Description(_ context.Context) string {
	return "exactly one of provider or provider_id must be set; provider_id entries accept only capped or unlimited limits; capped entries require budget_limit_usd"
}

func (providerEntryValidator) MarkdownDescription(ctx context.Context) string {
	return providerEntryValidator{}.Description(ctx)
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

	hasProvider := !provider.IsNull() && !provider.IsUnknown() && provider.ValueString() != ""
	hasProviderID := !providerID.IsNull() && !providerID.IsUnknown() && providerID.ValueString() != ""

	switch {
	case hasProvider && hasProviderID:
		resp.Diagnostics.AddError("Invalid provider_budgets entry", "sets both provider and provider_id: set exactly one")
		return
	case !hasProvider && !hasProviderID:
		resp.Diagnostics.AddError("Invalid provider_budgets entry", "either provider or provider_id must be set")
		return
	}

	if hasProviderID {
		if !budgetUUIDPattern.MatchString(providerID.ValueString()) {
			resp.Diagnostics.AddError("Invalid provider_budgets entry", fmt.Sprintf("provider_id %q is not a UUID", providerID.ValueString()))
			return
		}
		if !limitType.IsUnknown() {
			if lt := limitType.ValueString(); lt != "capped" && lt != "unlimited" {
				resp.Diagnostics.AddError("Invalid provider_budgets entry", "entries with a provider_id must be capped or unlimited")
				return
			}
		}
	}

	if !limitType.IsUnknown() && limitType.ValueString() == "capped" &&
		(limit.IsNull() || limit.IsUnknown() || limit.ValueString() == "") {
		resp.Diagnostics.AddError("Invalid provider_budgets entry", "budget_limit_usd is required when limit_type is capped")
	}
}

// providerDuplicatesValidator rejects duplicate provider slugs/IDs within
// one budget's provider_budgets (the API enforces uniqueness).
type providerDuplicatesValidator struct{}

func (providerDuplicatesValidator) Description(_ context.Context) string {
	return "each provider may appear in only one provider_budgets entry"
}

func (providerDuplicatesValidator) MarkdownDescription(ctx context.Context) string {
	return providerDuplicatesValidator{}.Description(ctx)
}

func (providerDuplicatesValidator) ValidateResource(ctx context.Context, req resource.ValidateConfigRequest, resp *resource.ValidateConfigResponse) {
	var entries []struct {
		Provider       types.String `tfsdk:"provider"`
		ProviderID     types.String `tfsdk:"provider_id"`
		LimitType      types.String `tfsdk:"limit_type"`
		BudgetLimitUSD types.String `tfsdk:"budget_limit_usd"`
		UsageUSD       types.String `tfsdk:"usage_usd"`
		ProviderName   types.String `tfsdk:"provider_name"`
	}
	if diags := req.Config.GetAttribute(ctx, path.Root("provider_budgets"), &entries); diags.HasError() {
		return
	}
	seenSlug := map[string]bool{}
	seenID := map[string]bool{}
	for _, e := range entries {
		if !e.Provider.IsNull() && !e.Provider.IsUnknown() && e.Provider.ValueString() != "" {
			if seenSlug[e.Provider.ValueString()] {
				resp.Diagnostics.AddError("Invalid provider_budgets entry",
					fmt.Sprintf("provider %q is listed more than once: each provider may appear in only one entry", e.Provider.ValueString()))
				return
			}
			seenSlug[e.Provider.ValueString()] = true
		}
		if !e.ProviderID.IsNull() && !e.ProviderID.IsUnknown() && e.ProviderID.ValueString() != "" {
			if seenID[e.ProviderID.ValueString()] {
				resp.Diagnostics.AddError("Invalid provider_budgets entry",
					fmt.Sprintf("provider_id %s is listed more than once: each provider may appear in only one entry", e.ProviderID.ValueString()))
				return
			}
			seenID[e.ProviderID.ValueString()] = true
		}
	}
}
