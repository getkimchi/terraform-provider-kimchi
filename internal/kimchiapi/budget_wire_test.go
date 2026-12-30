package kimchiapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// wireCapture records every request body the client sends.
type wireCapture struct {
	method string
	path   string
	body   string
}

func newWireServer(t *testing.T, response string) (*Client, *[]wireCapture) {
	t.Helper()
	var captured []wireCapture
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		captured = append(captured, wireCapture{method: r.Method, path: r.URL.Path + "?" + r.URL.RawQuery, body: string(body)})
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, response)
	}))
	t.Cleanup(srv.Close)
	client, err := New(srv.URL, "test-key", "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client.retryBaseDelay = 0
	return client, &captured
}

func lastCapture(t *testing.T, captured *[]wireCapture) wireCapture {
	t.Helper()
	if len(*captured) == 0 {
		t.Fatal("no request was captured")
	}
	return (*captured)[len(*captured)-1]
}

func decoded(t *testing.T, body string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(body), &m); err != nil {
		t.Fatalf("body is not valid JSON: %s: %v", body, err)
	}
	return m
}

func TestBudgetWire_ShouldOmitBudgetTypeOnAPIKeyPatch(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","apiKeyId":"key-1","budgetLimitUsd":"100.000000","totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateAPIKeyBudget(context.Background(), "org1", "key-1", BudgetSettings{BudgetLimitUSD: "100.00"})
	if err != nil {
		t.Fatalf("UpdateAPIKeyBudget: %v", err)
	}

	cap := lastCapture(t, captured)
	if cap.method != http.MethodPatch {
		t.Errorf("method = %s, want PATCH", cap.method)
	}
	if !strings.Contains(cap.path, "/api-keys/key-1/budget") {
		t.Errorf("path = %s, want api-keys/key-1/budget", cap.path)
	}
	m := decoded(t, cap.body)
	if _, ok := m["budgetType"]; ok {
		t.Errorf("budgetType must be omitted on api-key budget PATCHes; body: %s", cap.body)
	}
	if _, ok := m["limitType"]; ok {
		t.Errorf("limitType must be omitted on api-key budget PATCHes; body: %s", cap.body)
	}
	if got := m["budgetLimitUsd"]; got != "100.00" {
		t.Errorf("budgetLimitUsd = %v, want 100.00", got)
	}
}

func TestBudgetWire_ShouldOmitBudgetTypeOnUserPatch(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","userId":"user-1","budgetLimitUsd":"100.000000","limitType":"BUDGET_LIMIT_TYPE_CAPPED","totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateUserBudget(context.Background(), "org1", "user-1", BudgetSettings{BudgetLimitUSD: "100.00", LimitType: BudgetLimitTypeCapped})
	if err != nil {
		t.Fatalf("UpdateUserBudget: %v", err)
	}

	m := decoded(t, lastCapture(t, captured).body)
	if _, ok := m["budgetType"]; ok {
		t.Errorf("budgetType must be omitted on user budget PATCHes; body: %s", lastCapture(t, captured).body)
	}
	if got := m["limitType"]; got != "BUDGET_LIMIT_TYPE_CAPPED" {
		t.Errorf("limitType = %v, want capped", got)
	}
}

func TestBudgetWire_ShouldOmitLimitTypeOnTeamPatch(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","teamId":"team-1","budgetLimitUsd":"100.000000","budgetType":"BUDGET_TYPE_POOLED","totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateTeamBudget(context.Background(), "org1", "team-1", BudgetSettings{BudgetLimitUSD: "100.00", BudgetType: BudgetTypePooled})
	if err != nil {
		t.Fatalf("UpdateTeamBudget: %v", err)
	}

	m := decoded(t, lastCapture(t, captured).body)
	if _, ok := m["limitType"]; ok {
		t.Errorf("limitType must be omitted on team budget PATCHes; body: %s", lastCapture(t, captured).body)
	}
	if got := m["budgetType"]; got != "BUDGET_TYPE_POOLED" {
		t.Errorf("budgetType = %v, want pooled", got)
	}
}

func TestBudgetWire_ShouldSendBudgetTypeInOrgPatchBody(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","budgetLimitUsd":"10000.000000","budgetType":"BUDGET_TYPE_POOLED","totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateOrganizationBudget(context.Background(), "org1", BudgetSettings{BudgetLimitUSD: "10000.00", BudgetType: BudgetTypePooled})
	if err != nil {
		t.Fatalf("UpdateOrganizationBudget: %v", err)
	}

	cap := lastCapture(t, captured)
	if !strings.HasSuffix(cap.path, "/budget?") {
		t.Errorf("org budget PATCH path = %s, want it to end with /budget (no query)", cap.path)
	}
	m := decoded(t, cap.body)
	if got := m["budgetType"]; got != "BUDGET_TYPE_POOLED" {
		t.Errorf("budgetType = %v, want pooled in body", got)
	}
}

func TestBudgetWire_ShouldSendBudgetTypeAsQueryOnOrgGetAndDelete(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","budgetLimitUsd":"10000.000000","budgetType":"BUDGET_TYPE_PER_USER","totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	if _, err := client.GetOrganizationBudget(context.Background(), "org1", BudgetTypePerUser); err != nil {
		t.Fatalf("GetOrganizationBudget: %v", err)
	}
	cap := lastCapture(t, captured)
	if cap.method != http.MethodGet {
		t.Errorf("method = %s, want GET", cap.method)
	}
	if !strings.Contains(cap.path, "budgetType=BUDGET_TYPE_PER_USER") {
		t.Errorf("org budget GET path = %s, want budgetType query parameter", cap.path)
	}

	if err := client.DeleteOrganizationBudget(context.Background(), "org1", BudgetTypePerUser); err != nil {
		t.Fatalf("DeleteOrganizationBudget: %v", err)
	}
	cap = lastCapture(t, captured)
	if cap.method != http.MethodDelete {
		t.Errorf("method = %s, want DELETE", cap.method)
	}
	if !strings.Contains(cap.path, "budgetType=BUDGET_TYPE_PER_USER") {
		t.Errorf("org budget DELETE path = %s, want budgetType query parameter", cap.path)
	}
}

func TestBudgetWire_ShouldSerializeProviderBudgets(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","apiKeyId":"key-1","budgetLimitUsd":"500.000000","providerBudgets":[{"provider":"openai","limitType":"PROVIDER_BUDGET_LIMIT_TYPE_CAPPED","budgetLimitUsd":"400.000000","usageUsd":"0.000000"}],"totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateAPIKeyBudget(context.Background(), "org1", "key-1", BudgetSettings{
		BudgetLimitUSD: "500.00",
		ProviderBudgets: []ProviderBudgetLimit{
			{Provider: "openai", LimitType: ProviderLimitTypeCapped, BudgetLimitUSD: "400.00"},
		},
	})
	if err != nil {
		t.Fatalf("UpdateAPIKeyBudget: %v", err)
	}

	m := decoded(t, lastCapture(t, captured).body)
	pbs, ok := m["providerBudgets"].([]any)
	if !ok || len(pbs) != 1 {
		t.Fatalf("providerBudgets = %v, want 1 entry", m["providerBudgets"])
	}
	pb := pbs[0].(map[string]any)
	if got := pb["provider"]; got != "openai" {
		t.Errorf("provider = %v, want openai", got)
	}
	if got := pb["limitType"]; got != "PROVIDER_BUDGET_LIMIT_TYPE_CAPPED" {
		t.Errorf("limitType = %v, want capped", got)
	}
	if got := pb["budgetLimitUsd"]; got != "400.00" {
		t.Errorf("budgetLimitUsd = %v, want 400.00", got)
	}
}

func TestBudgetWire_ShouldOmitEmptyProviderBudgets(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","apiKeyId":"key-1","budgetLimitUsd":"500.000000","totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateAPIKeyBudget(context.Background(), "org1", "key-1", BudgetSettings{BudgetLimitUSD: "500.00"})
	if err != nil {
		t.Fatalf("UpdateAPIKeyBudget: %v", err)
	}

	m := decoded(t, lastCapture(t, captured).body)
	if _, ok := m["providerBudgets"]; ok {
		t.Errorf("providerBudgets must be omitted when empty; body: %s", lastCapture(t, captured).body)
	}
}

func TestBudgetWire_ShouldUseProviderIDWhenSet(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","apiKeyId":"key-1","budgetLimitUsd":"500.000000","providerBudgets":[{"providerId":"prov-uuid","limitType":"PROVIDER_BUDGET_LIMIT_TYPE_UNLIMITED","usageUsd":"0.000000"}],"totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateAPIKeyBudget(context.Background(), "org1", "key-1", BudgetSettings{
		BudgetLimitUSD: "500.00",
		ProviderBudgets: []ProviderBudgetLimit{
			{ProviderID: "prov-uuid", LimitType: ProviderLimitTypeUnlimited},
		},
	})
	if err != nil {
		t.Fatalf("UpdateAPIKeyBudget: %v", err)
	}

	m := decoded(t, lastCapture(t, captured).body)
	pbs := m["providerBudgets"].([]any)
	pb := pbs[0].(map[string]any)
	if got := pb["providerId"]; got != "prov-uuid" {
		t.Errorf("providerId = %v, want prov-uuid", got)
	}
	if _, ok := pb["provider"]; ok {
		t.Errorf("provider must be omitted when provider_id is used; body: %s", lastCapture(t, captured).body)
	}
	if _, ok := pb["budgetLimitUsd"]; ok {
		t.Errorf("budgetLimitUsd must be omitted for unlimited provider budgets; body: %s", lastCapture(t, captured).body)
	}
}

func TestBudgetClient_RetriesGet(t *testing.T) {
	attempts := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts++
		w.Header().Set("Content-Type", "application/json")
		if attempts == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, `{"message":"try again"}`)
			return
		}
		_, _ = io.WriteString(w, `{"organizationId":"org1","apiKeyId":"key-1","budgetLimitUsd":"100.000000"}`)
	}))
	defer srv.Close()
	client, err := New(srv.URL, "test-key", "test")
	if err != nil {
		t.Fatal(err)
	}
	client.retryBaseDelay = 0

	got, err := client.GetAPIKeyBudget(context.Background(), "org1", "key-1")
	if err != nil {
		t.Fatalf("GetAPIKeyBudget: %v", err)
	}
	if attempts != 2 || got.BudgetLimitUSD != "100.000000" {
		t.Fatalf("attempts = %d, result = %+v", attempts, got)
	}
}

func TestBudgetClient_DiscardsHTMLErrorBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `<html>proxy-private-details</html>`)
	}))
	defer srv.Close()
	client, err := New(srv.URL, "test-key", "test")
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.GetAPIKeyBudget(context.Background(), "org1", "key-1")
	if err == nil || !strings.Contains(err.Error(), "status 403") || !strings.Contains(err.Error(), "Forbidden") {
		t.Fatalf("error = %v, want status text", err)
	}
	if strings.Contains(err.Error(), "html") || strings.Contains(err.Error(), "proxy-private-details") {
		t.Fatalf("HTML response leaked into error: %v", err)
	}
}

func TestBudgetClient_RedactsAPIKeyFromErrors(t *testing.T) {
	const apiKey = "budget-secret-value"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, `{"message":"rejected `+apiKey+`","fieldViolations":[{"field":"`+apiKey+`","description":"bad `+apiKey+`"}]}`)
	}))
	defer srv.Close()
	client, err := New(srv.URL, apiKey, "test")
	if err != nil {
		t.Fatal(err)
	}

	_, err = client.GetAPIKeyBudget(context.Background(), "org1", "key-1")
	if err == nil || strings.Contains(err.Error(), apiKey) {
		t.Fatalf("API key leaked into error: %v", err)
	}
	if !strings.Contains(err.Error(), "[redacted]") {
		t.Fatalf("error does not show redaction: %v", err)
	}
}

func TestBudgetClient_ValidatesEveryPathPart(t *testing.T) {
	client, captured := newWireServer(t, `{}`)
	calls := []func() error{
		func() error { _, err := client.GetAPIKeyBudget(context.Background(), "org/1", "key-1"); return err },
		func() error { _, err := client.GetUserBudget(context.Background(), "org1", "user/1"); return err },
		func() error { err := client.DeleteTeamBudget(context.Background(), "org1", "team 1"); return err },
	}
	for _, call := range calls {
		if err := call(); err == nil || !strings.Contains(err.Error(), "contain only letters") {
			t.Errorf("error = %v, want invalid path error", err)
		}
	}
	if len(*captured) != 0 {
		t.Fatalf("invalid paths sent %d requests", len(*captured))
	}
}
