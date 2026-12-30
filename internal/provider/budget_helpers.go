package provider

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

type budgetCommonModel struct {
	ID              types.String          `tfsdk:"id"`
	OrganizationID  types.String          `tfsdk:"organization_id"`
	BudgetLimitUSD  types.String          `tfsdk:"budget_limit_usd"`
	ProviderBudgets []providerBudgetModel `tfsdk:"provider_budgets"`
	TotalSpendUSD   types.String          `tfsdk:"total_spend_usd"`
	UsagePct        types.String          `tfsdk:"usage_pct"`
	Exhausted       types.Bool            `tfsdk:"exhausted"`
}

type providerBudgetModel struct {
	Provider       types.String `tfsdk:"provider"`
	ProviderID     types.String `tfsdk:"provider_id"`
	LimitType      types.String `tfsdk:"limit_type"`
	BudgetLimitUSD types.String `tfsdk:"budget_limit_usd"`
	UsageUSD       types.String `tfsdk:"usage_usd"`
	ProviderName   types.String `tfsdk:"provider_name"`
}

type budgetSnapshot struct {
	Settings kimchiapi.BudgetSettings
	Status   kimchiapi.BudgetStatus

	ResolvedBudgetLimitUSD string
	ResolvedBudgetType     string
}

type budgetAPI struct {
	get    func(context.Context) (budgetSnapshot, error)
	update func(context.Context, kimchiapi.BudgetSettings) (budgetSnapshot, error)
	delete func(context.Context) error
}

type budgetOwner struct {
	resourceType string
	ownerAttr    string
	kind         string
	id           string
}

var budgetOwnerLocks sync.Map

func budgetLockKey(orgID string, owner budgetOwner) string {
	return orgID + "/" + owner.resourceType + "/" + owner.id
}

func lockBudgetOwner(orgID string, owner budgetOwner) func() {
	value, _ := budgetOwnerLocks.LoadOrStore(budgetLockKey(orgID, owner), &sync.Mutex{})
	lock := value.(*sync.Mutex)
	lock.Lock()
	return lock.Unlock
}

func expandBudgetConfig(m *budgetCommonModel) kimchiapi.BudgetSettings {
	cfg := kimchiapi.BudgetSettings{BudgetLimitUSD: m.BudgetLimitUSD.ValueString()}
	for _, p := range m.ProviderBudgets {
		cfg.ProviderBudgets = append(cfg.ProviderBudgets, kimchiapi.ProviderBudgetLimit{
			Provider:       p.Provider.ValueString(),
			ProviderID:     p.ProviderID.ValueString(),
			LimitType:      kimchiapi.ProviderLimitType(p.LimitType.ValueString()),
			BudgetLimitUSD: p.BudgetLimitUSD.ValueString(),
		})
	}
	return cfg
}

func flattenBudgetCommon(m *budgetCommonModel, cfg kimchiapi.BudgetSettings, status kimchiapi.BudgetStatus, configuredEmptyProviderBudgets bool) {
	if !m.BudgetLimitUSD.IsNull() && numericEqual(m.BudgetLimitUSD.ValueString(), cfg.BudgetLimitUSD) {
		// Keep the configured representation for equal numeric values.
	} else {
		m.BudgetLimitUSD = stringOrNull(normalizeLimit(cfg.BudgetLimitUSD))
	}
	m.TotalSpendUSD = stringOrNull(status.TotalSpendUSD)
	m.UsagePct = stringOrNull(status.UsagePct)
	m.Exhausted = types.BoolValue(status.Exhausted)

	if len(cfg.ProviderBudgets) == 0 {
		if !configuredEmptyProviderBudgets {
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
		for _, current := range m.ProviderBudgets {
			if sameProviderEntry(current, entry) && numericEqual(current.BudgetLimitUSD.ValueString(), p.BudgetLimitUSD) {
				entry.BudgetLimitUSD = current.BudgetLimitUSD
				break
			}
		}
		merged = append(merged, entry)
	}
	m.ProviderBudgets = merged
}

// providerLimitOrNull omits the zero amount echoed for unlimited and
// disabled provider entries and renders positive API amounts canonically.
func providerLimitOrNull(s string) types.String {
	if value, ok := new(big.Rat).SetString(s); ok && value.Sign() == 0 {
		return types.StringNull()
	}
	return stringOrNull(normalizeLimit(s))
}

func numericEqual(a, b string) bool {
	if a == b {
		return true
	}
	left, okLeft := new(big.Rat).SetString(a)
	right, okRight := new(big.Rat).SetString(b)
	return okLeft && okRight && left.Cmp(right) == 0
}

// normalizeLimit removes insignificant zeros without rounding and retains at
// least two fractional digits: 750.000000 -> 750.00, 12.345000 -> 12.345.
func normalizeLimit(s string) string {
	if s == "" {
		return s
	}
	integer, fraction, hasFraction := strings.Cut(s, ".")
	if !hasFraction {
		return s + ".00"
	}
	fraction = strings.TrimRight(fraction, "0")
	switch len(fraction) {
	case 0:
		fraction = "00"
	case 1:
		fraction += "0"
	}
	return integer + "." + fraction
}

// sameProviderEntry reports whether two entries identify the same provider.
func sameProviderEntry(a, b providerBudgetModel) bool {
	leftName, rightName := a.Provider.ValueString(), b.Provider.ValueString()
	leftID, rightID := a.ProviderID.ValueString(), b.ProviderID.ValueString()
	if leftName != "" || rightName != "" {
		return leftName == rightName
	}
	return leftID != "" && leftID == rightID
}

func stringOrNull(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

func budgetResolveOrganization(data *providerData, configured string, diags *diag.Diagnostics) (string, bool) {
	if configured != "" {
		return configured, true
	}
	if data != nil && data.organizationID != "" {
		return data.organizationID, true
	}
	help := ""
	if data != nil {
		help = data.organizationHelp
	}
	diags.AddError("Unable to determine Kimchi organization", help)
	return "", false
}

func budgetModelOrganization(m *budgetCommonModel) string {
	if m.OrganizationID.IsNull() || m.OrganizationID.IsUnknown() {
		return ""
	}
	return m.OrganizationID.ValueString()
}

func addBudgetAPIError(diags *diag.Diagnostics, action, kind string, err error) {
	summary := "Failed to " + action + " " + kind + " budget"
	switch apiErrorStatus(err) {
	case http.StatusUnauthorized:
		addAPIUnauthorized(diags)
	case http.StatusForbidden:
		diags.AddError(
			"Not allowed to "+action+" this budget",
			"The API key may not manage budgets in this organization. Use the API key of an organization owner. For a service account, check its role in the console under Access control > Service accounts.",
		)
	case http.StatusBadRequest:
		var apiErr *kimchiapi.APIError
		if errors.As(err, &apiErr) {
			addAPIBadRequest(diags, summary, apiErr)
			return
		}
		fallthrough
	default:
		diags.AddError(summary, err.Error())
	}
}

func deleteBudget(ctx context.Context, api budgetAPI) error {
	err := api.delete(ctx)
	if err == nil || apiErrorStatus(err) == http.StatusNotFound {
		return nil
	}
	if unclearAPIWrite(err) {
		if _, readErr := api.get(ctx); apiErrorStatus(readErr) == http.StatusNotFound {
			return nil
		}
	}
	return err
}

// budgetSetIdentity populates identity when supplied. It is a no-op on older
// Terraform versions that do not support resource identities.
func budgetSetIdentity(ctx context.Context, diags *diag.Diagnostics, identity *tfsdk.ResourceIdentity, orgID, ownerAttr, ownerID string) {
	if identity == nil {
		return
	}
	diags.Append(identity.SetAttribute(ctx, path.Root("organization_id"), orgID)...)
	diags.Append(identity.SetAttribute(ctx, path.Root(ownerAttr), ownerID)...)
}

func writeBudget(ctx context.Context, data *providerData, model *budgetCommonModel, owner budgetOwner, cfg kimchiapi.BudgetSettings, apiForOrganization func(string) budgetAPI, creating bool, diags *diag.Diagnostics) (budgetSnapshot, string, bool) {
	orgID, ok := budgetResolveOrganization(data, budgetModelOrganization(model), diags)
	if !ok {
		return budgetSnapshot{}, "", false
	}
	api := apiForOrganization(orgID)

	if creating {
		unlock := lockBudgetOwner(orgID, owner)
		defer unlock()
		if _, err := api.get(ctx); err == nil {
			addExistingBudgetError(diags, data, orgID, owner)
			return budgetSnapshot{}, orgID, false
		} else if apiErrorStatus(err) != http.StatusNotFound {
			addBudgetAPIError(diags, "create", owner.kind, err)
			return budgetSnapshot{}, orgID, false
		}
	}

	action := "update"
	if creating {
		action = "create"
	}
	result, err := api.update(ctx, cfg)
	if err != nil && unclearAPIWrite(err) {
		current, readErr := api.get(ctx)
		if readErr == nil && budgetSettingsEqual(current.Settings, cfg) {
			result = current
			err = nil
		}
	}
	if err != nil {
		addBudgetAPIError(diags, action, owner.kind, err)
		return budgetSnapshot{}, orgID, false
	}

	addProviderLimitErrors(diags, cfg.ProviderBudgets, result.Settings.ProviderBudgets)
	return result, orgID, true
}

func addExistingBudgetError(diags *diag.Diagnostics, data *providerData, orgID string, owner budgetOwner) {
	description := fmt.Sprintf("A budget for %s %q already exists", owner.kind, owner.id)
	if owner.resourceType == "organization" {
		description = fmt.Sprintf("The %q budget of this organization already exists", owner.id)
	}
	importID := owner.id
	providerOrg := ""
	if data != nil {
		providerOrg = data.organizationID
	}
	if orgID != providerOrg {
		importID = orgID + "/" + owner.id
	}
	diags.AddError(
		"This budget already exists",
		fmt.Sprintf("%s. Creating would replace its limits; it may have been created in the console or by another Terraform block. Import it with: terraform import kimchi_%s_budget.NAME %s", description, owner.resourceType, importID),
	)
}

func addProviderLimitErrors(diags *diag.Diagnostics, sent, returned []kimchiapi.ProviderBudgetLimit) {
	for _, expected := range sent {
		identity := expected.Provider
		if identity == "" {
			identity = expected.ProviderID
		}
		var actual *kimchiapi.ProviderBudgetLimit
		for i := range returned {
			if (expected.Provider != "" && returned[i].Provider == expected.Provider) || (expected.ProviderID != "" && returned[i].ProviderID == expected.ProviderID) {
				actual = &returned[i]
				break
			}
		}
		if actual == nil {
			diags.AddError("Provider limit was not saved", fmt.Sprintf("The API did not save the provider limit for %q because the organization has no connected provider with that name or registered provider ID. The rest of the budget is saved. Fix the name or ID, or connect the provider, and apply again.", identity))
			continue
		}
		if actual.LimitType != expected.LimitType {
			diags.AddError("Provider limit was not saved", fmt.Sprintf("The API returned limit_type %q for provider %q instead of %q. The API's returned budget is saved in state; fix the provider entry and apply again.", actual.LimitType, identity, expected.LimitType))
			continue
		}
		if !budgetAmountsEqual(actual.BudgetLimitUSD, expected.BudgetLimitUSD) {
			diags.AddError("Provider limit was not saved", fmt.Sprintf("The API returned budget_limit_usd %q for provider %q instead of %q. The API's returned budget is saved in state; fix the provider entry and apply again.", actual.BudgetLimitUSD, identity, expected.BudgetLimitUSD))
		}
	}
}

func budgetSettingsEqual(actual, expected kimchiapi.BudgetSettings) bool {
	if !budgetAmountsEqual(actual.BudgetLimitUSD, expected.BudgetLimitUSD) || actual.LimitType != expected.LimitType || !budgetTypesEqual(actual.BudgetType, expected.BudgetType) || len(actual.ProviderBudgets) != len(expected.ProviderBudgets) {
		return false
	}
	for _, sent := range expected.ProviderBudgets {
		found := false
		for _, current := range actual.ProviderBudgets {
			if sameProviderLimit(sent, current) && sent.LimitType == current.LimitType && budgetAmountsEqual(sent.BudgetLimitUSD, current.BudgetLimitUSD) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// budgetAmountsEqual also recognizes an omitted cap and its zero API echo.
func budgetAmountsEqual(a, b string) bool {
	if numericEqual(a, b) {
		return true
	}
	if a != "" && b != "" {
		return false
	}
	other := a
	if other == "" {
		other = b
	}
	value, ok := new(big.Rat).SetString(other)
	return ok && value.Sign() == 0
}

func budgetTypesEqual(a, b kimchiapi.BudgetType) bool {
	if a == "" {
		a = kimchiapi.BudgetTypePerUser
	}
	if b == "" {
		b = kimchiapi.BudgetTypePerUser
	}
	return a == b
}

func sameProviderLimit(a, b kimchiapi.ProviderBudgetLimit) bool {
	if a.Provider != "" || b.Provider != "" {
		return a.Provider == b.Provider
	}
	return a.ProviderID != "" && a.ProviderID == b.ProviderID
}

func apiKeyBudgetAPI(client *kimchiapi.Client, orgID, id string) budgetAPI {
	return budgetAPI{
		get: func(ctx context.Context) (budgetSnapshot, error) {
			result, err := client.GetAPIKeyBudget(ctx, orgID, id)
			return budgetSnapshot{Settings: result.BudgetSettings, Status: result.Status}, err
		},
		update: func(ctx context.Context, cfg kimchiapi.BudgetSettings) (budgetSnapshot, error) {
			result, err := client.UpdateAPIKeyBudget(ctx, orgID, id, cfg)
			return budgetSnapshot{Settings: result.BudgetSettings, Status: result.Status}, err
		},
		delete: func(ctx context.Context) error { return client.DeleteAPIKeyBudget(ctx, orgID, id) },
	}
}

func userBudgetAPI(client *kimchiapi.Client, orgID, id string) budgetAPI {
	return budgetAPI{
		get: func(ctx context.Context) (budgetSnapshot, error) {
			result, err := client.GetUserBudget(ctx, orgID, id)
			return budgetSnapshot{Settings: result.BudgetSettings, Status: result.Status, ResolvedBudgetLimitUSD: result.ResolvedBudgetLimitUSD, ResolvedBudgetType: result.ResolvedBudgetType}, err
		},
		update: func(ctx context.Context, cfg kimchiapi.BudgetSettings) (budgetSnapshot, error) {
			result, err := client.UpdateUserBudget(ctx, orgID, id, cfg)
			return budgetSnapshot{Settings: result.BudgetSettings, Status: result.Status, ResolvedBudgetLimitUSD: result.ResolvedBudgetLimitUSD, ResolvedBudgetType: result.ResolvedBudgetType}, err
		},
		delete: func(ctx context.Context) error { return client.DeleteUserBudget(ctx, orgID, id) },
	}
}

func teamBudgetAPI(client *kimchiapi.Client, orgID, id string) budgetAPI {
	return budgetAPI{
		get: func(ctx context.Context) (budgetSnapshot, error) {
			result, err := client.GetTeamBudget(ctx, orgID, id)
			return budgetSnapshot{Settings: result.BudgetSettings, Status: result.Status}, err
		},
		update: func(ctx context.Context, cfg kimchiapi.BudgetSettings) (budgetSnapshot, error) {
			result, err := client.UpdateTeamBudget(ctx, orgID, id, cfg)
			return budgetSnapshot{Settings: result.BudgetSettings, Status: result.Status}, err
		},
		delete: func(ctx context.Context) error { return client.DeleteTeamBudget(ctx, orgID, id) },
	}
}

func organizationBudgetAPI(client *kimchiapi.Client, orgID string, budgetType kimchiapi.BudgetType) budgetAPI {
	return budgetAPI{
		get: func(ctx context.Context) (budgetSnapshot, error) {
			result, err := client.GetOrganizationBudget(ctx, orgID, budgetType)
			return budgetSnapshot{Settings: result.BudgetSettings, Status: result.Status}, err
		},
		update: func(ctx context.Context, cfg kimchiapi.BudgetSettings) (budgetSnapshot, error) {
			result, err := client.UpdateOrganizationBudget(ctx, orgID, cfg)
			return budgetSnapshot{Settings: result.BudgetSettings, Status: result.Status}, err
		},
		delete: func(ctx context.Context) error { return client.DeleteOrganizationBudget(ctx, orgID, budgetType) },
	}
}

func importBudgetState(ctx context.Context, data *providerData, owner budgetOwner, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	id := req.ID
	configuredOrg := ""
	idImport := id != "" || req.Identity == nil
	if !idImport {
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root(owner.ownerAttr), &id)...)
		resp.Diagnostics.Append(req.Identity.GetAttribute(ctx, path.Root("organization_id"), &configuredOrg)...)
		if resp.Diagnostics.HasError() {
			return
		}
	}
	var err error
	if idImport {
		configuredOrg, id, err = parseBudgetImportID(owner, id)
	} else {
		err = validateBudgetOwnerImport(owner, id)
	}
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}

	orgID, ok := budgetResolveOrganization(data, configuredOrg, &resp.Diagnostics)
	if !ok {
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root(owner.ownerAttr), id)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("organization_id"), orgID)...)
	budgetSetIdentity(ctx, &resp.Diagnostics, resp.Identity, orgID, owner.ownerAttr, id)
}

func parseBudgetImportID(owner budgetOwner, importID string) (string, string, error) {
	configuredOrg := ""
	id := importID
	switch strings.Count(importID, "/") {
	case 0:
	case 1:
		configuredOrg, id, _ = strings.Cut(importID, "/")
		if err := kimchiapi.ValidateID("organization id", configuredOrg); err != nil {
			return "", "", fmt.Errorf("%w; import ID must be OWNER or ORGANIZATION_ID/OWNER", err)
		}
	default:
		return "", "", errors.New("import ID must contain exactly one slash when qualified; import ID must be OWNER or ORGANIZATION_ID/OWNER")
	}
	if err := validateBudgetOwnerImport(owner, id); err != nil {
		return "", "", fmt.Errorf("%w; import ID must be OWNER or ORGANIZATION_ID/OWNER", err)
	}
	return configuredOrg, id, nil
}

func validateBudgetOwnerImport(owner budgetOwner, id string) error {
	if owner.resourceType == "organization" {
		if id != string(kimchiapi.BudgetTypePerUser) && id != string(kimchiapi.BudgetTypePooled) {
			return fmt.Errorf("organization budget import ID must be %q or %q, got %q", kimchiapi.BudgetTypePerUser, kimchiapi.BudgetTypePooled, id)
		}
		return nil
	}
	return validateLowerUUID(owner.ownerAttr, id)
}

type numericStringPlanModifier struct{}

func (numericStringPlanModifier) Description(context.Context) string {
	return "Preserves state when configured and stored decimal values are numerically equal."
}

func (m numericStringPlanModifier) MarkdownDescription(ctx context.Context) string {
	return m.Description(ctx)
}

func (numericStringPlanModifier) PlanModifyString(_ context.Context, req planmodifier.StringRequest, resp *planmodifier.StringResponse) {
	if req.StateValue.IsNull() || req.StateValue.IsUnknown() || req.PlanValue.IsNull() || req.PlanValue.IsUnknown() {
		return
	}
	if numericEqual(req.StateValue.ValueString(), req.PlanValue.ValueString()) {
		resp.PlanValue = req.StateValue
	}
}

// modifyBudgetPlan restores computed values made unknown by a representation-
// only configuration change. If no actual change remains, it restores the
// complete prior state so Terraform emits an empty plan.
func modifyBudgetPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	workingPlan := resp.Plan
	planType, ok := req.Plan.Raw.Type().(tftypes.Object)
	if !ok {
		return
	}
	for _, name := range []string{"total_spend_usd", "usage_pct", "resolved_budget_limit_usd", "resolved_budget_type"} {
		if _, exists := planType.AttributeTypes[name]; !exists {
			continue
		}
		var planned, stored types.String
		resp.Diagnostics.Append(workingPlan.GetAttribute(ctx, path.Root(name), &planned)...)
		resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root(name), &stored)...)
		if planned.IsUnknown() {
			resp.Diagnostics.Append(workingPlan.SetAttribute(ctx, path.Root(name), stored)...)
		}
	}
	var exhausted, storedExhausted types.Bool
	resp.Diagnostics.Append(workingPlan.GetAttribute(ctx, path.Root("exhausted"), &exhausted)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("exhausted"), &storedExhausted)...)
	if exhausted.IsUnknown() {
		resp.Diagnostics.Append(workingPlan.SetAttribute(ctx, path.Root("exhausted"), storedExhausted)...)
	}
	if resp.Diagnostics.HasError() {
		return
	}

	var plannedProviders, storedProviders types.List
	resp.Diagnostics.Append(workingPlan.GetAttribute(ctx, path.Root("provider_budgets"), &plannedProviders)...)
	resp.Diagnostics.Append(req.State.GetAttribute(ctx, path.Root("provider_budgets"), &storedProviders)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plannedProviders.IsNull() && !plannedProviders.IsUnknown() && !storedProviders.IsNull() && !storedProviders.IsUnknown() && len(plannedProviders.Elements()) == len(storedProviders.Elements()) {
		plannedEntries := plannedProviders.Elements()
		storedEntries := storedProviders.Elements()
		changed := false
		for i, value := range plannedEntries {
			plannedEntry, plannedOK := value.(types.Object)
			storedEntry, storedOK := storedEntries[i].(types.Object)
			if !plannedOK || !storedOK || plannedEntry.IsNull() || plannedEntry.IsUnknown() || storedEntry.IsNull() || storedEntry.IsUnknown() {
				continue
			}
			attributes := plannedEntry.Attributes()
			storedAttributes := storedEntry.Attributes()
			entryChanged := false
			for _, name := range []string{"usage_usd", "provider_name"} {
				plannedValue, plannedOK := attributes[name].(types.String)
				storedValue, storedOK := storedAttributes[name].(types.String)
				if plannedOK && storedOK && plannedValue.IsUnknown() {
					attributes[name] = storedValue
					entryChanged = true
				}
			}
			if entryChanged {
				entries := make([]attr.Value, len(plannedEntries))
				copy(entries, plannedEntries)
				updated, diags := types.ObjectValue(plannedEntry.AttributeTypes(ctx), attributes)
				resp.Diagnostics.Append(diags...)
				entries[i] = updated
				plannedEntries = entries
				changed = true
			}
		}
		if changed {
			updated, diags := types.ListValue(plannedProviders.ElementType(ctx), plannedEntries)
			resp.Diagnostics.Append(diags...)
			resp.Diagnostics.Append(workingPlan.SetAttribute(ctx, path.Root("provider_budgets"), updated)...)
		}
	}
	if !resp.Diagnostics.HasError() && workingPlan.Raw.Equal(req.State.Raw) {
		resp.Plan.Raw = req.State.Raw
	}
}
