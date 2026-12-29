package provider

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/hashicorp/terraform-plugin-log/tflogtest"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

// --- Budget limit validator ---

func TestBudgetLimitValidator(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		value string
		valid bool
	}{
		{"should accept when the value has two fractional digits", "1234.56", true},
		{"should accept when the value is a whole number", "1000", true},
		{"should accept when the value is zero", "0", true},
		{"should accept when the value is zero with trailing zeros", "0.00", true},
		{"should accept when the value is empty (user unlimited/inherit)", "", true},
		{"should reject when the value is negative", "-1", false},
		{"should reject when the value has multiple decimal points", "1.2.3", false},
		{"should reject when the value is not numeric", "abc", false},
		{"should reject when the value has no integer part", ".5", false},
		{"should reject when the value ends with a decimal point", "1.", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var resp validator.StringResponse
			req := validator.StringRequest{ConfigValue: types.StringValue(tc.value)}
			budgetLimitValidator{}.ValidateString(context.Background(), req, &resp)
			if tc.valid && resp.Diagnostics.HasError() {
				t.Errorf("expected valid, got %v", resp.Diagnostics.Errors())
			}
			if !tc.valid && !resp.Diagnostics.HasError() {
				t.Error("expected invalid")
			}
		})
	}
}

// --- Budget type validator ---

func TestBudgetTypeValidator(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		value string
		valid bool
	}{
		{"should accept per_user", "per_user", true},
		{"should accept pooled", "pooled", true},
		{"should reject anything else", "sometimes", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var resp validator.StringResponse
			req := validator.StringRequest{ConfigValue: types.StringValue(tc.value)}
			budgetTypeValidator{}.ValidateString(context.Background(), req, &resp)
			if tc.valid && resp.Diagnostics.HasError() {
				t.Errorf("expected valid, got %v", resp.Diagnostics.Errors())
			}
			if !tc.valid && !resp.Diagnostics.HasError() {
				t.Error("expected invalid")
			}
		})
	}
}

// --- User limit type validator ---

func TestUserLimitTypeValidator(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name  string
		value string
		valid bool
	}{
		{"should accept capped", "capped", true},
		{"should accept unlimited", "unlimited", true},
		{"should accept inherit", "inherit", true},
		{"should reject anything else", "sometimes", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var resp validator.StringResponse
			req := validator.StringRequest{ConfigValue: types.StringValue(tc.value)}
			userLimitTypeValidator{}.ValidateString(context.Background(), req, &resp)
			if tc.valid && resp.Diagnostics.HasError() {
				t.Errorf("expected valid, got %v", resp.Diagnostics.Errors())
			}
			if !tc.valid && !resp.Diagnostics.HasError() {
				t.Error("expected invalid")
			}
		})
	}
}

// --- Provider entry validator ---

func TestProviderEntryValidator(t *testing.T) {
	t.Parallel()

	entryType := map[string]attr.Type{
		"provider":         types.StringType,
		"provider_id":      types.StringType,
		"limit_type":       types.StringType,
		"budget_limit_usd": types.StringType,
		"usage_usd":        types.StringType,
		"provider_name":    types.StringType,
	}

	newEntry := func(vals map[string]attr.Value) types.Object {
		full := map[string]attr.Value{
			"provider":         types.StringNull(),
			"provider_id":      types.StringNull(),
			"limit_type":       types.StringNull(),
			"budget_limit_usd": types.StringNull(),
			"usage_usd":        types.StringNull(),
			"provider_name":    types.StringNull(),
		}
		for k, v := range vals {
			full[k] = v
		}
		return types.ObjectValueMust(entryType, full)
	}

	validate := func(obj types.Object) bool {
		var resp validator.ObjectResponse
		req := validator.ObjectRequest{ConfigValue: obj, Path: path.Root("provider_budgets")}
		providerEntryValidator{}.ValidateObject(context.Background(), req, &resp)
		return resp.Diagnostics.HasError()
	}

	t.Run("should pass when the provider slug has a capped limit", func(t *testing.T) {
		entry := newEntry(map[string]attr.Value{
			"provider":         types.StringValue("openai"),
			"limit_type":       types.StringValue("capped"),
			"budget_limit_usd": types.StringValue("100"),
		})
		if validate(entry) {
			t.Error("expected valid")
		}
	})

	t.Run("should pass when the provider slug is unlimited without a limit", func(t *testing.T) {
		entry := newEntry(map[string]attr.Value{
			"provider":   types.StringValue("openai"),
			"limit_type": types.StringValue("unlimited"),
		})
		if validate(entry) {
			t.Error("expected valid")
		}
	})

	t.Run("should pass when the registered provider UUID is capped", func(t *testing.T) {
		entry := newEntry(map[string]attr.Value{
			"provider_id":      types.StringValue("44444444-4444-4444-4444-444444444444"),
			"limit_type":       types.StringValue("capped"),
			"budget_limit_usd": types.StringValue("50"),
		})
		if validate(entry) {
			t.Error("expected valid")
		}
	})

	t.Run("should reject when both provider and provider_id are set", func(t *testing.T) {
		entry := newEntry(map[string]attr.Value{
			"provider":    types.StringValue("openai"),
			"provider_id": types.StringValue("44444444-4444-4444-4444-444444444444"),
			"limit_type":  types.StringValue("unlimited"),
		})
		if !validate(entry) {
			t.Error("expected invalid")
		}
	})

	t.Run("should reject when neither provider nor provider_id is set", func(t *testing.T) {
		entry := newEntry(map[string]attr.Value{
			"limit_type": types.StringValue("unlimited"),
		})
		if !validate(entry) {
			t.Error("expected invalid")
		}
	})

	t.Run("should reject when a registered provider has a disabled limit type", func(t *testing.T) {
		entry := newEntry(map[string]attr.Value{
			"provider_id": types.StringValue("44444444-4444-4444-4444-444444444444"),
			"limit_type":  types.StringValue("disabled"),
		})
		if !validate(entry) {
			t.Error("expected invalid")
		}
	})

	t.Run("should reject when the provider_id is not a UUID", func(t *testing.T) {
		entry := newEntry(map[string]attr.Value{
			"provider_id": types.StringValue("not-a-uuid"),
			"limit_type":  types.StringValue("unlimited"),
		})
		if !validate(entry) {
			t.Error("expected invalid")
		}
	})

	t.Run("should reject when the limit type is capped without budget_limit_usd", func(t *testing.T) {
		entry := newEntry(map[string]attr.Value{
			"provider":   types.StringValue("openai"),
			"limit_type": types.StringValue("capped"),
		})
		if !validate(entry) {
			t.Error("expected invalid")
		}
	})
}

// --- User zero-cap validator ---

func TestUserZeroLimitValidator(t *testing.T) {
	t.Parallel()

	r := &userBudgetResource{}
	schemaResp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, schemaResp)
	if schemaResp.Diagnostics.HasError() {
		t.Fatalf("schema: %v", schemaResp.Diagnostics)
	}

	newConfig := func(limitVal, limitTypeVal string) tfsdk.Config {
		attrs := map[string]tftypes.Type{
			"user_id":          tftypes.String,
			"budget_limit_usd": tftypes.String,
			"limit_type":       tftypes.String,
		}
		vals := map[string]tftypes.Value{
			"user_id":          tftypes.NewValue(tftypes.String, "alice@example.com"),
			"budget_limit_usd": tftypes.NewValue(tftypes.String, limitVal),
			"limit_type":       tftypes.NewValue(tftypes.String, limitTypeVal),
		}
		return tfsdk.Config{
			Raw:    tftypes.NewValue(tftypes.Object{AttributeTypes: attrs}, vals),
			Schema: schemaResp.Schema,
		}
	}

	t.Run("should reject when the limit is zero and the limit type is capped", func(t *testing.T) {
		resp := &resource.ValidateConfigResponse{}
		userZeroLimitValidator{}.ValidateResource(context.Background(),
			resource.ValidateConfigRequest{Config: newConfig("0", "capped")}, resp)
		if !resp.Diagnostics.HasError() {
			t.Fatal("expected the validator to reject a zero cap")
		}
	})

	t.Run("should not reject when the limit is positive and the limit type is capped", func(t *testing.T) {
		resp := &resource.ValidateConfigResponse{}
		userZeroLimitValidator{}.ValidateResource(context.Background(),
			resource.ValidateConfigRequest{Config: newConfig("100.00", "capped")}, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("expected valid, got %v", resp.Diagnostics)
		}
	})

	t.Run("should not reject when the limit type is unlimited", func(t *testing.T) {
		resp := &resource.ValidateConfigResponse{}
		userZeroLimitValidator{}.ValidateResource(context.Background(),
			resource.ValidateConfigRequest{Config: newConfig("0", "unlimited")}, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("expected valid, got %v", resp.Diagnostics)
		}
	})
}

// --- User limit-forbid validator ---

func TestUserLimitForbidValidator(t *testing.T) {
	t.Parallel()

	r := &userBudgetResource{}
	schemaResp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, schemaResp)

	newConfig := func(limitVal, limitTypeVal string) tfsdk.Config {
		attrs := map[string]tftypes.Type{
			"user_id":          tftypes.String,
			"budget_limit_usd": tftypes.String,
			"limit_type":       tftypes.String,
		}
		vals := map[string]tftypes.Value{
			"user_id":          tftypes.NewValue(tftypes.String, "alice@example.com"),
			"budget_limit_usd": tftypes.NewValue(tftypes.String, limitVal),
			"limit_type":       tftypes.NewValue(tftypes.String, limitTypeVal),
		}
		return tfsdk.Config{
			Raw:    tftypes.NewValue(tftypes.Object{AttributeTypes: attrs}, vals),
			Schema: schemaResp.Schema,
		}
	}

	t.Run("should reject when a limit is set with unlimited", func(t *testing.T) {
		resp := &resource.ValidateConfigResponse{}
		userLimitForbidValidator{}.ValidateResource(context.Background(),
			resource.ValidateConfigRequest{Config: newConfig("100.00", "unlimited")}, resp)
		if !resp.Diagnostics.HasError() {
			t.Fatal("expected the validator to reject a limit with unlimited")
		}
	})

	t.Run("should reject when a limit is set with inherit", func(t *testing.T) {
		resp := &resource.ValidateConfigResponse{}
		userLimitForbidValidator{}.ValidateResource(context.Background(),
			resource.ValidateConfigRequest{Config: newConfig("100.00", "inherit")}, resp)
		if !resp.Diagnostics.HasError() {
			t.Fatal("expected the validator to reject a limit with inherit")
		}
	})

	t.Run("should not reject when a limit is set with capped", func(t *testing.T) {
		resp := &resource.ValidateConfigResponse{}
		userLimitForbidValidator{}.ValidateResource(context.Background(),
			resource.ValidateConfigRequest{Config: newConfig("100.00", "capped")}, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("expected valid, got %v", resp.Diagnostics)
		}
	})
}

// --- Provider duplicates validator ---

func TestProviderDuplicatesValidator(t *testing.T) {
	t.Parallel()

	r := &apiKeyBudgetResource{}
	schemaResp := &resource.SchemaResponse{}
	r.Schema(context.Background(), resource.SchemaRequest{}, schemaResp)

	elemType := tftypes.Object{AttributeTypes: map[string]tftypes.Type{
		"provider":         tftypes.String,
		"provider_id":      tftypes.String,
		"limit_type":       tftypes.String,
		"budget_limit_usd": tftypes.String,
		"usage_usd":        tftypes.String,
		"provider_name":    tftypes.String,
	}}

	entry := func(slug string) tftypes.Value {
		return tftypes.NewValue(elemType, map[string]tftypes.Value{
			"provider":         tftypes.NewValue(tftypes.String, slug),
			"provider_id":      tftypes.NewValue(tftypes.String, nil),
			"limit_type":       tftypes.NewValue(tftypes.String, "unlimited"),
			"budget_limit_usd": tftypes.NewValue(tftypes.String, nil),
			"usage_usd":        tftypes.NewValue(tftypes.String, nil),
			"provider_name":    tftypes.NewValue(tftypes.String, nil),
		})
	}

	newConfig := func(entries []tftypes.Value) tfsdk.Config {
		attrs := map[string]tftypes.Type{
			"api_key_id":       tftypes.String,
			"budget_limit_usd": tftypes.String,
			"provider_budgets": tftypes.List{ElementType: elemType},
		}
		vals := map[string]tftypes.Value{
			"api_key_id":       tftypes.NewValue(tftypes.String, "ak-1"),
			"budget_limit_usd": tftypes.NewValue(tftypes.String, "100"),
			"provider_budgets": tftypes.NewValue(tftypes.List{ElementType: elemType}, entries),
		}
		return tfsdk.Config{
			Raw:    tftypes.NewValue(tftypes.Object{AttributeTypes: attrs}, vals),
			Schema: schemaResp.Schema,
		}
	}

	t.Run("should reject when the same slug is listed more than once", func(t *testing.T) {
		resp := &resource.ValidateConfigResponse{}
		providerDuplicatesValidator{}.ValidateResource(context.Background(),
			resource.ValidateConfigRequest{Config: newConfig([]tftypes.Value{entry("openai"), entry("openai")})}, resp)
		if !resp.Diagnostics.HasError() {
			t.Fatal("expected duplicate slug rejection")
		}
	})

	t.Run("should pass when slugs are distinct", func(t *testing.T) {
		resp := &resource.ValidateConfigResponse{}
		providerDuplicatesValidator{}.ValidateResource(context.Background(),
			resource.ValidateConfigRequest{Config: newConfig([]tftypes.Value{entry("openai"), entry("anthropic")})}, resp)
		if resp.Diagnostics.HasError() {
			t.Fatalf("expected distinct slugs to pass, got %v", resp.Diagnostics)
		}
	})
}

// --- Expand/flatten roundtrip ---

func TestExpandFlattenRoundtrip(t *testing.T) {
	t.Parallel()

	m := &budgetCommonModel{
		BudgetLimitUSD: types.StringValue("500.00"),
		ProviderBudgets: []providerBudgetModel{
			{Provider: types.StringValue("openai"), LimitType: types.StringValue("capped"), BudgetLimitUSD: types.StringValue("400")},
		},
	}
	cfg := expandBudgetConfig(m)

	if cfg.BudgetLimitUSD != "500.00" {
		t.Fatalf("expand mismatch: %s", cfg.BudgetLimitUSD)
	}
	if len(cfg.ProviderBudgets) != 1 || cfg.ProviderBudgets[0].Provider != "openai" {
		t.Fatalf("provider expand mismatch: %+v", cfg.ProviderBudgets)
	}

	// Flatten: the configured representation is kept when the echo is
	// numerically equal (the API echoes "500.000000").
	out := &budgetCommonModel{
		BudgetLimitUSD: types.StringValue("500.00"),
		ProviderBudgets: []providerBudgetModel{
			{Provider: types.StringValue("openai"), LimitType: types.StringValue("capped"), BudgetLimitUSD: types.StringValue("400.00")},
		},
	}
	flattenBudgetCommon(out, kimchiapi.BudgetConfig{
		BudgetLimitUSD: "500.000000",
		ProviderBudgets: []kimchiapi.ProviderBudgetEntry{
			{Provider: "openai", LimitType: kimchiapi.ProviderLimitTypeCapped, BudgetLimitUSD: "400.000000", UsageUSD: "12.50"},
		},
	}, kimchiapi.BudgetStatus{TotalSpendUSD: "12.50", UsagePct: "2.50", Exhausted: false})

	if out.BudgetLimitUSD.ValueString() != "500.00" {
		t.Fatalf("flatten must keep the configured representation, got %s", out.BudgetLimitUSD.ValueString())
	}
	if out.ProviderBudgets[0].BudgetLimitUSD.ValueString() != "400.00" {
		t.Fatalf("provider entry must keep the configured representation, got %s", out.ProviderBudgets[0].BudgetLimitUSD.ValueString())
	}
	if out.TotalSpendUSD.ValueString() != "12.50" || out.UsagePct.ValueString() != "2.50" {
		t.Fatalf("status flatten mismatch: %+v", out)
	}
}

// --- Fixed6 echo normalization ---

func TestFlattenEchoNormalization(t *testing.T) {
	t.Parallel()

	t.Run("should keep the configured representation when the echo is numerically equal", func(t *testing.T) {
		m := &budgetCommonModel{BudgetLimitUSD: types.StringValue("500.50")}
		flattenBudgetCommon(m, kimchiapi.BudgetConfig{BudgetLimitUSD: "500.500000"},
			kimchiapi.BudgetStatus{})
		if m.BudgetLimitUSD.ValueString() != "500.50" {
			t.Fatalf("expected configured representation kept, got %s", m.BudgetLimitUSD.ValueString())
		}
	})

	t.Run("should adopt the normalized remote when the value differs (drift)", func(t *testing.T) {
		m := &budgetCommonModel{BudgetLimitUSD: types.StringValue("500.00")}
		flattenBudgetCommon(m, kimchiapi.BudgetConfig{BudgetLimitUSD: "750.000000"},
			kimchiapi.BudgetStatus{})
		if m.BudgetLimitUSD.ValueString() != "750.00" {
			t.Fatalf("expected normalized remote adopted, got %s", m.BudgetLimitUSD.ValueString())
		}
	})

	t.Run("should stay null when the remote is zero (user unlimited/inherit)", func(t *testing.T) {
		m := &budgetCommonModel{}
		flattenBudgetCommon(m, kimchiapi.BudgetConfig{BudgetLimitUSD: "0.000000"},
			kimchiapi.BudgetStatus{})
		if !m.BudgetLimitUSD.IsNull() {
			t.Fatalf("expected null for zero remote, got %s", m.BudgetLimitUSD.ValueString())
		}
	})
}

// --- Null-vs-empty provider budgets ---

func TestFlattenEmptyProviderBudgets(t *testing.T) {
	t.Parallel()

	t.Run("should keep null when the remote has no entries and config had none", func(t *testing.T) {
		m := &budgetCommonModel{}
		flattenBudgetCommon(m, kimchiapi.BudgetConfig{}, kimchiapi.BudgetStatus{})
		if len(m.ProviderBudgets) != 0 {
			t.Fatal("expected nil provider budgets")
		}
	})

	t.Run("should surface drift when entries were configured and the remote list became empty", func(t *testing.T) {
		m := &budgetCommonModel{
			ProviderBudgets: []providerBudgetModel{
				{Provider: types.StringValue("openai"), LimitType: types.StringValue("unlimited")},
			},
		}
		flattenBudgetCommon(m, kimchiapi.BudgetConfig{}, kimchiapi.BudgetStatus{})
		if m.ProviderBudgets != nil {
			t.Fatal("expected nil (drift surfaced) when remote became empty")
		}
	})
}

// --- numericEqual and trimLimit helpers ---

func TestNumericEqual(t *testing.T) {
	t.Parallel()

	if !numericEqual("500.00", "500.000000") {
		t.Error("expected numerically equal")
	}
	if !numericEqual("500", "500.000000") {
		t.Error("expected numerically equal")
	}
	if numericEqual("500.00", "750.00") {
		t.Error("expected not equal")
	}
	if numericEqual("500.00", "garbage") {
		t.Error("expected not equal for unparseable")
	}
}

func TestTrimLimit(t *testing.T) {
	t.Parallel()

	if got := trimLimit("500.000000"); got != "500" {
		t.Errorf("expected 500, got %s", got)
	}
	if got := trimLimit("500.500000"); got != "500.5" {
		t.Errorf("expected 500.5, got %s", got)
	}
	if got := trimLimit("500"); got != "500" {
		t.Errorf("expected 500, got %s", got)
	}
}

// --- Fixed6 helper ---

func TestFixed6(t *testing.T) {
	t.Parallel()

	if got := fixed6("500.00"); got != "500.000000" {
		t.Errorf("expected 500.000000, got %s", got)
	}
	if got := fixed6("0"); got != "0.000000" {
		t.Errorf("expected 0.000000, got %s", got)
	}
	if got := fixed6(""); got != "0.000000" {
		t.Errorf("expected 0.000000 for empty, got %s", got)
	}
}

// --- Auth redaction release gate ---

func TestBudgetTokenRedaction(t *testing.T) {
	t.Parallel()

	const token = "super-secret-budget-token-value"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-API-Key"); got != token {
			t.Errorf("expected the token to be sent as X-API-Key")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"budgetLimitUsd":"100.000000","totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)
	}))
	defer srv.Close()

	var buf bytes.Buffer
	ctx := tflogtest.RootLogger(context.Background(), &buf)

	client, err := kimchiapi.New(srv.URL, token, "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	_, err = client.GetAPIKeyBudget(ctx, "org1", "key-1")
	if err != nil {
		t.Fatalf("GetAPIKeyBudget: %v", err)
	}

	out := buf.String()
	if out == "" {
		t.Fatal("expected some debug logging to be captured")
	}
	if strings.Contains(out, token) {
		t.Fatalf("API TOKEN LEAKED into log output:\n%s", out)
	}
}
