package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestNormalizeLimit(t *testing.T) {
	t.Parallel()
	for input, want := range map[string]string{
		"750.000000": "750.00",
		"12.345000":  "12.345",
		"0.004000":   "0.004",
		"1.200000":   "1.20",
		"1.234567":   "1.234567",
		"90000":      "90000.00",
	} {
		if got := normalizeLimit(input); got != want {
			t.Errorf("normalizeLimit(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestNumericStringPlanModifier(t *testing.T) {
	t.Parallel()
	resp := &planmodifier.StringResponse{PlanValue: types.StringValue("90000")}
	numericStringPlanModifier{}.PlanModifyString(context.Background(), planmodifier.StringRequest{
		StateValue: types.StringValue("90000.00"),
		PlanValue:  types.StringValue("90000"),
	}, resp)
	if resp.PlanValue.ValueString() != "90000.00" {
		t.Fatalf("plan value = %q, want state value", resp.PlanValue.ValueString())
	}

	resp = &planmodifier.StringResponse{PlanValue: types.StringValue("90001")}
	numericStringPlanModifier{}.PlanModifyString(context.Background(), planmodifier.StringRequest{
		StateValue: types.StringValue("90000.00"),
		PlanValue:  types.StringValue("90001"),
	}, resp)
	if resp.PlanValue.ValueString() != "90001" {
		t.Fatalf("different amount was changed to %q", resp.PlanValue.ValueString())
	}
}

func TestProviderEntryValidatorSkipsUnknownDependencies(t *testing.T) {
	t.Parallel()
	attributeTypes := map[string]attr.Type{
		"provider": types.StringType, "provider_id": types.StringType,
		"limit_type": types.StringType, "budget_limit_usd": types.StringType,
	}
	for _, attributes := range []map[string]attr.Value{
		{"provider": types.StringUnknown(), "provider_id": types.StringNull(), "limit_type": types.StringNull(), "budget_limit_usd": types.StringNull()},
		{"provider": types.StringValue("openai"), "provider_id": types.StringUnknown(), "limit_type": types.StringValue("disabled"), "budget_limit_usd": types.StringNull()},
		{"provider": types.StringValue("openai"), "provider_id": types.StringNull(), "limit_type": types.StringUnknown(), "budget_limit_usd": types.StringNull()},
		{"provider": types.StringValue("openai"), "provider_id": types.StringNull(), "limit_type": types.StringValue("capped"), "budget_limit_usd": types.StringUnknown()},
	} {
		resp := validator.ObjectResponse{}
		providerEntryValidator{}.ValidateObject(context.Background(), validator.ObjectRequest{
			ConfigValue: types.ObjectValueMust(attributeTypes, attributes),
		}, &resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("unknown-dependent validation reported %v", resp.Diagnostics.Errors())
		}
	}
}

func TestLowerUUIDValidation(t *testing.T) {
	t.Parallel()
	if err := validateLowerUUID("api_key_id", "44444444-4444-4444-4444-444444444444"); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{"user@example.com", "44444444-4444-4444-4444-44444444444A", "not-a-uuid"} {
		if err := validateLowerUUID("user_id", value); err == nil || !strings.Contains(err.Error(), "UUID in lower case") || !strings.Contains(err.Error(), "not an email address") {
			t.Errorf("validateLowerUUID(%q) = %v", value, err)
		}
	}
}

func TestProviderEntryRejectsZeroCap(t *testing.T) {
	t.Parallel()
	attributeTypes := map[string]attr.Type{
		"provider": types.StringType, "provider_id": types.StringType,
		"limit_type": types.StringType, "budget_limit_usd": types.StringType,
	}
	resp := validator.ObjectResponse{}
	providerEntryValidator{}.ValidateObject(context.Background(), validator.ObjectRequest{ConfigValue: types.ObjectValueMust(attributeTypes, map[string]attr.Value{
		"provider": types.StringValue("openai"), "provider_id": types.StringNull(),
		"limit_type": types.StringValue("capped"), "budget_limit_usd": types.StringValue("0.000000"),
	})}, &resp)
	if !resp.Diagnostics.HasError() || !strings.Contains(resp.Diagnostics.Errors()[0].Detail(), "disabled") {
		t.Fatalf("diagnostics = %v", resp.Diagnostics.Errors())
	}
}

func TestAddProviderLimitErrors(t *testing.T) {
	t.Parallel()
	base := kimchiapi.ProviderBudgetLimit{Provider: "openai", LimitType: kimchiapi.ProviderLimitTypeCapped, BudgetLimitUSD: "10.00"}
	for _, test := range []struct {
		name     string
		returned []kimchiapi.ProviderBudgetLimit
		contains string
	}{
		{name: "dropped", contains: "no connected provider"},
		{name: "amount changed", returned: []kimchiapi.ProviderBudgetLimit{{Provider: "openai", LimitType: kimchiapi.ProviderLimitTypeCapped, BudgetLimitUSD: "11.000000"}}, contains: "budget_limit_usd"},
		{name: "type changed", returned: []kimchiapi.ProviderBudgetLimit{{Provider: "openai", LimitType: kimchiapi.ProviderLimitTypeUnlimited, BudgetLimitUSD: "0.000000"}}, contains: "limit_type"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var diags diag.Diagnostics
			addProviderLimitErrors(&diags, []kimchiapi.ProviderBudgetLimit{base}, test.returned)
			if !diags.HasError() || diags.Errors()[0].Summary() != "Provider limit was not saved" || !strings.Contains(diags.Errors()[0].Detail(), test.contains) {
				t.Fatalf("diagnostics = %v", diags.Errors())
			}
		})
	}

	var diags diag.Diagnostics
	unlimited := kimchiapi.ProviderBudgetLimit{Provider: "openai", LimitType: kimchiapi.ProviderLimitTypeUnlimited}
	returned := unlimited
	returned.BudgetLimitUSD = "0.000000"
	addProviderLimitErrors(&diags, []kimchiapi.ProviderBudgetLimit{unlimited}, []kimchiapi.ProviderBudgetLimit{returned})
	if diags.HasError() {
		t.Fatalf("zero echo for unlimited entry reported an error: %v", diags.Errors())
	}
}

func TestWriteBudgetRejectsExistingWithoutWriting(t *testing.T) {
	t.Parallel()
	updates := 0
	api := budgetAPI{
		get: func(context.Context) (budgetSnapshot, error) { return budgetSnapshot{}, nil },
		update: func(context.Context, kimchiapi.BudgetSettings) (budgetSnapshot, error) {
			updates++
			return budgetSnapshot{}, nil
		},
	}
	model := &budgetCommonModel{}
	var diags diag.Diagnostics
	owner := userBudgetOwner("44444444-4444-4444-4444-444444444444")
	_, _, saved := writeBudget(context.Background(), &providerData{organizationID: "org1"}, model, owner, kimchiapi.BudgetSettings{BudgetLimitUSD: "10"}, func(string) budgetAPI { return api }, true, &diags)
	if saved || updates != 0 || !diags.HasError() {
		t.Fatalf("saved = %v, updates = %d, diagnostics = %v", saved, updates, diags.Errors())
	}
	if diags.Errors()[0].Summary() != "This budget already exists" || !strings.Contains(diags.Errors()[0].Detail(), "terraform import kimchi_user_budget.NAME 44444444-4444-4444-4444-444444444444") {
		t.Fatalf("diagnostics = %v", diags.Errors()[0])
	}
}

func TestWriteBudgetRecoversUnclearWriteOnce(t *testing.T) {
	t.Parallel()
	updates, reads := 0, 0
	cfg := kimchiapi.BudgetSettings{BudgetLimitUSD: "10.00", LimitType: kimchiapi.BudgetLimitTypeCapped}
	original := &kimchiapi.TransportError{Method: http.MethodPatch, URL: "https://example.invalid", Err: errors.New("connection lost")}
	api := budgetAPI{
		get: func(context.Context) (budgetSnapshot, error) {
			reads++
			if reads == 1 {
				return budgetSnapshot{}, &kimchiapi.APIError{StatusCode: http.StatusNotFound}
			}
			return budgetSnapshot{Settings: cfg}, nil
		},
		update: func(context.Context, kimchiapi.BudgetSettings) (budgetSnapshot, error) {
			updates++
			return budgetSnapshot{}, original
		},
	}
	var diags diag.Diagnostics
	result, _, saved := writeBudget(context.Background(), &providerData{organizationID: "org1"}, &budgetCommonModel{}, userBudgetOwner("owner"), cfg, func(string) budgetAPI { return api }, true, &diags)
	if !saved || diags.HasError() || updates != 1 || reads != 2 || result.Settings.BudgetLimitUSD != "10.00" {
		t.Fatalf("saved = %v, updates = %d, reads = %d, result = %+v, diagnostics = %v", saved, updates, reads, result, diags.Errors())
	}
}

func TestWriteBudgetDoesNotRepeatUnclearFailedWrite(t *testing.T) {
	t.Parallel()
	updates, reads := 0, 0
	original := &kimchiapi.TransportError{Method: http.MethodPatch, URL: "https://example.invalid", Err: errors.New("connection lost")}
	api := budgetAPI{
		get: func(context.Context) (budgetSnapshot, error) {
			reads++
			if reads == 1 {
				return budgetSnapshot{}, &kimchiapi.APIError{StatusCode: http.StatusNotFound}
			}
			return budgetSnapshot{Settings: kimchiapi.BudgetSettings{BudgetLimitUSD: "99.000000"}}, nil
		},
		update: func(context.Context, kimchiapi.BudgetSettings) (budgetSnapshot, error) {
			updates++
			return budgetSnapshot{}, original
		},
	}
	var diags diag.Diagnostics
	_, _, saved := writeBudget(context.Background(), &providerData{organizationID: "org1"}, &budgetCommonModel{}, userBudgetOwner("owner"), kimchiapi.BudgetSettings{BudgetLimitUSD: "10.00"}, func(string) budgetAPI { return api }, true, &diags)
	if saved || updates != 1 || reads != 2 || !diags.HasError() || !strings.Contains(diags.Errors()[0].Detail(), "connection lost") {
		t.Fatalf("saved = %v, updates = %d, reads = %d, diagnostics = %v", saved, updates, reads, diags.Errors())
	}
}

func TestBudgetCreateUsesPerOwnerLocks(t *testing.T) {
	const count = 60
	var entered sync.WaitGroup
	entered.Add(count)
	release := make(chan struct{})
	entries := make(chan string, count)
	var active atomic.Int32
	var maximum atomic.Int32
	var mu sync.Mutex
	created := map[string]bool{}

	factory := func(id string) budgetAPI {
		return budgetAPI{
			get: func(context.Context) (budgetSnapshot, error) {
				mu.Lock()
				exists := created[id]
				mu.Unlock()
				if exists {
					return budgetSnapshot{}, nil
				}
				return budgetSnapshot{}, &kimchiapi.APIError{StatusCode: http.StatusNotFound}
			},
			update: func(context.Context, kimchiapi.BudgetSettings) (budgetSnapshot, error) {
				current := active.Add(1)
				for old := maximum.Load(); current > old && !maximum.CompareAndSwap(old, current); old = maximum.Load() {
				}
				entries <- id
				entered.Done()
				<-release
				mu.Lock()
				created[id] = true
				mu.Unlock()
				active.Add(-1)
				return budgetSnapshot{Settings: kimchiapi.BudgetSettings{BudgetLimitUSD: "1.000000"}}, nil
			},
		}
	}

	var wg sync.WaitGroup
	wg.Add(count)
	for index := 0; index < count; index++ {
		go func(index int) {
			defer wg.Done()
			id := fmt.Sprintf("owner-%02d", index)
			var diags diag.Diagnostics
			_, _, saved := writeBudget(context.Background(), &providerData{organizationID: "org1"}, &budgetCommonModel{}, userBudgetOwner(id), kimchiapi.BudgetSettings{BudgetLimitUSD: "1"}, func(string) budgetAPI { return factory(id) }, true, &diags)
			if !saved || diags.HasError() {
				t.Errorf("owner %s: saved = %v, diagnostics = %v", id, saved, diags.Errors())
			}
		}(index)
	}

	allEntered := make(chan struct{})
	go func() {
		entered.Wait()
		close(allEntered)
	}()
	select {
	case <-allEntered:
	case <-time.After(5 * time.Second):
		close(release)
		wg.Wait()
		t.Fatal("budget creates were serialized instead of using per-owner locks")
	}
	close(release)
	wg.Wait()
	close(entries)
	seen := map[string]bool{}
	for id := range entries {
		seen[id] = true
	}
	if len(seen) != count || len(created) != count || maximum.Load() < 2 {
		t.Fatalf("writes = %d, budgets = %d, max active = %d", len(seen), len(created), maximum.Load())
	}
}

func TestWriteBudgetProviderMismatchReturnsAPISnapshot(t *testing.T) {
	t.Parallel()
	configured := kimchiapi.BudgetSettings{BudgetLimitUSD: "500", ProviderBudgets: []kimchiapi.ProviderBudgetLimit{{Provider: "openai", LimitType: kimchiapi.ProviderLimitTypeCapped, BudgetLimitUSD: "10"}}}
	returned := kimchiapi.BudgetSettings{BudgetLimitUSD: "500.000000", ProviderBudgets: []kimchiapi.ProviderBudgetLimit{{Provider: "openai", LimitType: kimchiapi.ProviderLimitTypeCapped, BudgetLimitUSD: "11.000000"}}}
	api := budgetAPI{update: func(context.Context, kimchiapi.BudgetSettings) (budgetSnapshot, error) {
		return budgetSnapshot{Settings: returned}, nil
	}}
	model := &budgetCommonModel{BudgetLimitUSD: types.StringValue("500")}
	var diags diag.Diagnostics
	result, _, saved := writeBudget(context.Background(), &providerData{organizationID: "org1"}, model, apiKeyBudgetOwner("owner"), configured, func(string) budgetAPI { return api }, false, &diags)
	if !saved || !diags.HasError() || diags.Errors()[0].Summary() != "Provider limit was not saved" {
		t.Fatalf("saved = %v, diagnostics = %v", saved, diags.Errors())
	}
	flattenBudgetCommon(model, result.Settings, result.Status, false)
	if model.ProviderBudgets[0].BudgetLimitUSD.ValueString() != "11.00" {
		t.Fatalf("state did not retain the API answer: %+v", model.ProviderBudgets[0])
	}
}

func TestWriteBudgetUsesResourceOrganization(t *testing.T) {
	t.Parallel()
	usedOrg := ""
	api := budgetAPI{
		get: func(context.Context) (budgetSnapshot, error) {
			return budgetSnapshot{}, &kimchiapi.APIError{StatusCode: http.StatusNotFound}
		},
		update: func(context.Context, kimchiapi.BudgetSettings) (budgetSnapshot, error) {
			return budgetSnapshot{Settings: kimchiapi.BudgetSettings{BudgetLimitUSD: "1.000000"}}, nil
		},
	}
	model := &budgetCommonModel{OrganizationID: types.StringValue("resource-org"), BudgetLimitUSD: types.StringValue("1")}
	var diags diag.Diagnostics
	_, orgID, saved := writeBudget(context.Background(), &providerData{organizationHelp: "provider organization unavailable"}, model, apiKeyBudgetOwner("owner"), expandBudgetConfig(model), func(org string) budgetAPI {
		usedOrg = org
		return api
	}, true, &diags)
	if !saved || diags.HasError() || orgID != "resource-org" || usedOrg != "resource-org" {
		t.Fatalf("saved = %v, orgID = %q, usedOrg = %q, diagnostics = %v", saved, orgID, usedOrg, diags.Errors())
	}
}

func TestBudgetResolveOrganization(t *testing.T) {
	t.Parallel()
	var diags diag.Diagnostics
	orgID, ok := budgetResolveOrganization(&providerData{organizationID: "provider-org", organizationHelp: "choose an organization"}, "resource-org", &diags)
	if !ok || orgID != "resource-org" || diags.HasError() {
		t.Fatalf("orgID = %q, diagnostics = %v", orgID, diags.Errors())
	}
	orgID, ok = budgetResolveOrganization(&providerData{organizationID: "provider-org"}, "", &diags)
	if !ok || orgID != "provider-org" {
		t.Fatalf("orgID = %q, ok = %v", orgID, ok)
	}
	orgID, ok = budgetResolveOrganization(&providerData{organizationHelp: "choose an organization"}, "", &diags)
	if ok || orgID != "" || !diags.HasError() {
		t.Fatalf("orgID = %q, ok = %v, diagnostics = %v", orgID, ok, diags.Errors())
	}
	last := diags.Errors()[len(diags.Errors())-1]
	if last.Summary() != "Unable to determine Kimchi organization" || last.Detail() != "choose an organization" {
		t.Fatalf("diagnostic = %v", last)
	}
}

func TestBudgetSchemasHaveNoTimeouts(t *testing.T) {
	t.Parallel()
	for _, subject := range []resource.Resource{NewAPIKeyBudgetResource(), NewUserBudgetResource(), NewTeamBudgetResource(), NewOrganizationBudgetResource()} {
		resp := resource.SchemaResponse{}
		subject.Schema(context.Background(), resource.SchemaRequest{}, &resp)
		if _, found := resp.Schema.Blocks["timeouts"]; found {
			t.Errorf("%T still has a timeouts block", subject)
		}
	}
}

func TestZeroLimitWarning(t *testing.T) {
	t.Parallel()
	resourceSchema := resource.SchemaResponse{}
	NewAPIKeyBudgetResource().Schema(context.Background(), resource.SchemaRequest{}, &resourceSchema)
	entryType := tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"provider": tftypes.String, "provider_id": tftypes.String, "limit_type": tftypes.String,
		"budget_limit_usd": tftypes.String, "usage_usd": tftypes.String, "provider_name": tftypes.String,
	}}
	listType := tftypes.List{ElementType: entryType}
	config := tfsdk.Config{Raw: tftypes.NewValue(tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"budget_limit_usd": tftypes.String, "provider_budgets": listType,
	}}, map[string]tftypes.Value{
		"budget_limit_usd": tftypes.NewValue(tftypes.String, "0.00"),
		"provider_budgets": tftypes.NewValue(listType, nil),
	}), Schema: resourceSchema.Schema}
	resp := resource.ValidateConfigResponse{}
	zeroLimitWarningValidator{}.ValidateResource(context.Background(), resource.ValidateConfigRequest{Config: config}, &resp)
	if len(resp.Diagnostics.Warnings()) != 1 || !strings.Contains(resp.Diagnostics.Warnings()[0].Detail(), "does not stop spending") {
		t.Fatalf("diagnostics = %v", resp.Diagnostics)
	}
}

func TestBudgetOwnerImportValidation(t *testing.T) {
	t.Parallel()
	for _, owner := range []budgetOwner{apiKeyBudgetOwner(""), userBudgetOwner(""), teamBudgetOwner("")} {
		if err := validateBudgetOwnerImport(owner, "44444444-4444-4444-4444-44444444444A"); err == nil {
			t.Errorf("%s accepted an upper-case UUID", owner.resourceType)
		}
	}
	if err := validateBudgetOwnerImport(organizationBudgetOwner(""), "pooled"); err != nil {
		t.Fatal(err)
	}
	if err := validateBudgetOwnerImport(organizationBudgetOwner(""), "team"); err == nil {
		t.Fatal("organization budget accepted an invalid type")
	}
}

func TestParseBudgetImportID(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		owner budgetOwner
		id    string
	}{
		{owner: apiKeyBudgetOwner(""), id: budgetTestAPIKeyID},
		{owner: userBudgetOwner(""), id: budgetTestUserID},
		{owner: teamBudgetOwner(""), id: budgetTestTeamID},
		{owner: organizationBudgetOwner(""), id: "pooled"},
	} {
		orgID, id, err := parseBudgetImportID(test.owner, test.id)
		if err != nil || orgID != "" || id != test.id {
			t.Errorf("short %s import = %q, %q, %v", test.owner.resourceType, orgID, id, err)
		}
		orgID, id, err = parseBudgetImportID(test.owner, "org2/"+test.id)
		if err != nil || orgID != "org2" || id != test.id {
			t.Errorf("qualified %s import = %q, %q, %v", test.owner.resourceType, orgID, id, err)
		}
	}

	for _, invalid := range []string{"a/b/c", "/x", "org/", ""} {
		resp := resource.ImportStateResponse{}
		importBudgetState(context.Background(), &providerData{organizationID: "org1"}, userBudgetOwner(""), resource.ImportStateRequest{ID: invalid}, &resp)
		errors := resp.Diagnostics.Errors()
		if len(errors) != 1 || errors[0].Summary() != "Invalid import ID" || !strings.Contains(errors[0].Detail(), "OWNER or ORGANIZATION_ID/OWNER") {
			t.Errorf("import ID %q diagnostics = %v", invalid, errors)
		}
	}
	if _, _, err := parseBudgetImportID(userBudgetOwner(""), "not a valid org/"+budgetTestUserID); err == nil || !strings.Contains(err.Error(), "organization id") {
		t.Errorf("invalid organization error = %v", err)
	}
}

func TestBudgetIdentityDiagnosticsAreAppended(t *testing.T) {
	t.Parallel()
	identity := &tfsdk.ResourceIdentity{Raw: tftypes.NewValue(tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"organization_id": tftypes.String, "user_id": tftypes.String,
	}}, map[string]tftypes.Value{
		"organization_id": tftypes.NewValue(tftypes.String, nil),
		"user_id":         tftypes.NewValue(tftypes.String, nil),
	}), Schema: budgetIdentitySchema("user_id", "User ID.")}
	var diags diag.Diagnostics
	budgetSetIdentity(context.Background(), &diags, identity, "org1", "missing", "bad id")
	if len(diags.Errors()) == 0 {
		t.Fatal("identity diagnostics were discarded")
	}
}

func TestBudgetSettingsEqualUsesCanonicalAmounts(t *testing.T) {
	t.Parallel()
	expected := kimchiapi.BudgetSettings{BudgetLimitUSD: "", ProviderBudgets: []kimchiapi.ProviderBudgetLimit{{Provider: "openai", LimitType: kimchiapi.ProviderLimitTypeUnlimited}}}
	actual := kimchiapi.BudgetSettings{BudgetLimitUSD: "0.000000", ProviderBudgets: []kimchiapi.ProviderBudgetLimit{{Provider: "openai", LimitType: kimchiapi.ProviderLimitTypeUnlimited, BudgetLimitUSD: "0.000000"}}}
	if !budgetSettingsEqual(actual, expected) {
		t.Fatal("zero echoes should equal omitted caps")
	}
}

func TestBudgetAPIErrors(t *testing.T) {
	t.Parallel()
	const forbiddenDetail = "The API key may not manage budgets in this organization. Use the API key of an organization owner. For a service account, check its role in the console under Access control > Service accounts."
	for _, action := range []string{"read", "create", "update", "delete"} {
		t.Run("forbidden "+action, func(t *testing.T) {
			var diags diag.Diagnostics
			addBudgetAPIError(&diags, action, "team", &kimchiapi.APIError{StatusCode: http.StatusForbidden, Message: "denied"})
			if len(diags.Errors()) != 1 || diags.Errors()[0].Summary() != "Not allowed to "+action+" this budget" || diags.Errors()[0].Detail() != forbiddenDetail {
				t.Fatalf("diagnostics = %v", diags.Errors())
			}
		})
	}

	t.Run("unauthorized", func(t *testing.T) {
		var diags diag.Diagnostics
		addBudgetAPIError(&diags, "read", "user", &kimchiapi.APIError{StatusCode: http.StatusUnauthorized})
		if len(diags.Errors()) != 1 || diags.Errors()[0].Summary() != "Kimchi API key was not accepted" || diags.Errors()[0].Detail() != apiUnauthorizedDetail {
			t.Fatalf("diagnostics = %v", diags.Errors())
		}
	})

	t.Run("bad request field violations", func(t *testing.T) {
		var diags diag.Diagnostics
		addBudgetAPIError(&diags, "update", "API key", &kimchiapi.APIError{
			StatusCode: http.StatusBadRequest,
			Message:    "invalid budget",
			FieldViolations: []kimchiapi.FieldViolation{
				{Field: "budgetLimitUsd", Description: "must be positive"},
			},
		})
		if len(diags.Errors()) != 1 || diags.Errors()[0].Summary() != "Failed to update API key budget" || !strings.Contains(diags.Errors()[0].Detail(), "Field violations:") || !strings.Contains(diags.Errors()[0].Detail(), "budgetLimitUsd: must be positive") {
			t.Fatalf("diagnostics = %v", diags.Errors())
		}
	})

	t.Run("other error keeps summary and text", func(t *testing.T) {
		original := errors.New("write failed")
		var diags diag.Diagnostics
		addBudgetAPIError(&diags, "create", "organization", original)
		if len(diags.Errors()) != 1 || diags.Errors()[0].Summary() != "Failed to create organization budget" || diags.Errors()[0].Detail() != original.Error() {
			t.Fatalf("diagnostics = %v", diags.Errors())
		}
	})
}

func TestDeleteBudget(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name          string
		deleteErr     error
		readErr       error
		wantSuccess   bool
		wantOriginal  bool
		wantReadCalls int
	}{
		{name: "already absent", deleteErr: &kimchiapi.APIError{StatusCode: http.StatusNotFound}, wantSuccess: true},
		{name: "ordinary failure", deleteErr: errors.New("delete refused"), wantOriginal: true},
		{name: "unclear delete confirmed absent", deleteErr: &kimchiapi.TransportError{}, readErr: &kimchiapi.APIError{StatusCode: http.StatusNotFound}, wantSuccess: true, wantReadCalls: 1},
		{name: "unclear delete still present", deleteErr: &kimchiapi.TransportError{}, wantOriginal: true, wantReadCalls: 1},
		{name: "unclear delete read failed", deleteErr: &kimchiapi.TransportError{}, readErr: errors.New("read failed"), wantOriginal: true, wantReadCalls: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			readCalls := 0
			api := budgetAPI{
				delete: func(context.Context) error { return test.deleteErr },
				get: func(context.Context) (budgetSnapshot, error) {
					readCalls++
					return budgetSnapshot{}, test.readErr
				},
			}
			err := deleteBudget(context.Background(), api)
			if (err == nil) != test.wantSuccess || (test.wantOriginal && !errors.Is(err, test.deleteErr)) || readCalls != test.wantReadCalls {
				t.Fatalf("error = %v, read calls = %d", err, readCalls)
			}
		})
	}
}

func TestExistingOrganizationBudgetMessage(t *testing.T) {
	t.Parallel()
	var diags diag.Diagnostics
	addExistingBudgetError(&diags, &providerData{organizationID: "org1"}, "org1", organizationBudgetOwner("pooled"))
	if len(diags.Errors()) != 1 || !strings.HasPrefix(diags.Errors()[0].Detail(), `The "pooled" budget of this organization already exists.`) || strings.Contains(diags.Errors()[0].Detail(), `A budget for organization "pooled"`) {
		t.Fatalf("diagnostics = %v", diags.Errors())
	}
}
