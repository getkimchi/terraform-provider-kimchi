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
	return client, &captured
}

func lastCapture(t *testing.T, captured *[]wireCapture) wireCapture {
	t.Helper()
	if len(*captured) == 0 {
		t.Fatal("no request was captured")
	}
	return (*captured)[len(*captured)-1]
}

// decoded returns the JSON body as a generic map for key-presence assertions.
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

	_, err := client.UpdateAPIKeyBudget(context.Background(), "org1", "key-1", BudgetConfig{BudgetLimitUSD: "100.00"})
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
	client, captured := newWireServer(t, `{"organizationId":"org1","userId":"user-1","budgetLimitUsd":"100.000000","limitType":"capped","totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateUserBudget(context.Background(), "org1", "user-1", BudgetConfig{BudgetLimitUSD: "100.00", LimitType: BudgetLimitTypeCapped})
	if err != nil {
		t.Fatalf("UpdateUserBudget: %v", err)
	}

	m := decoded(t, lastCapture(t, captured).body)
	if _, ok := m["budgetType"]; ok {
		t.Errorf("budgetType must be omitted on user budget PATCHes; body: %s", lastCapture(t, captured).body)
	}
	if got := m["limitType"]; got != wireLimitTypeCapped {
		t.Errorf("limitType = %v, want capped", got)
	}
}

func TestBudgetWire_ShouldOmitLimitTypeOnTeamPatch(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","teamId":"team-1","budgetLimitUsd":"100.000000","budgetType":"pooled","totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateTeamBudget(context.Background(), "org1", "team-1", BudgetConfig{BudgetLimitUSD: "100.00", BudgetType: BudgetTypePooled})
	if err != nil {
		t.Fatalf("UpdateTeamBudget: %v", err)
	}

	m := decoded(t, lastCapture(t, captured).body)
	if _, ok := m["limitType"]; ok {
		t.Errorf("limitType must be omitted on team budget PATCHes; body: %s", lastCapture(t, captured).body)
	}
	if got := m["budgetType"]; got != wireBudgetTypePooled {
		t.Errorf("budgetType = %v, want pooled", got)
	}
}

func TestBudgetWire_ShouldSendBudgetTypeInOrgPatchBody(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","budgetLimitUsd":"10000.000000","budgetType":"pooled","totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateOrganizationBudget(context.Background(), "org1", BudgetConfig{BudgetLimitUSD: "10000.00", BudgetType: BudgetTypePooled})
	if err != nil {
		t.Fatalf("UpdateOrganizationBudget: %v", err)
	}

	cap := lastCapture(t, captured)
	if !strings.HasSuffix(cap.path, "/budget?") {
		t.Errorf("org budget PATCH path = %s, want it to end with /budget (no query)", cap.path)
	}
	m := decoded(t, cap.body)
	if got := m["budgetType"]; got != wireBudgetTypePooled {
		t.Errorf("budgetType = %v, want pooled in body", got)
	}
}

func TestBudgetWire_ShouldSendBudgetTypeAsQueryOnOrgGetAndDelete(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","budgetLimitUsd":"10000.000000","budgetType":"per_user","totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	if _, err := client.GetOrganizationBudget(context.Background(), "org1", BudgetTypePerUser); err != nil {
		t.Fatalf("GetOrganizationBudget: %v", err)
	}
	cap := lastCapture(t, captured)
	if cap.method != http.MethodGet {
		t.Errorf("method = %s, want GET", cap.method)
	}
	if !strings.Contains(cap.path, "budgetType=") {
		t.Errorf("org budget GET path = %s, want budgetType query parameter", cap.path)
	}

	if err := client.DeleteOrganizationBudget(context.Background(), "org1", BudgetTypePerUser); err != nil {
		t.Fatalf("DeleteOrganizationBudget: %v", err)
	}
	cap = lastCapture(t, captured)
	if cap.method != http.MethodDelete {
		t.Errorf("method = %s, want DELETE", cap.method)
	}
	if !strings.Contains(cap.path, "budgetType=") {
		t.Errorf("org budget DELETE path = %s, want budgetType query parameter", cap.path)
	}
}

func TestBudgetWire_ShouldSerializeProviderBudgets(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","apiKeyId":"key-1","budgetLimitUsd":"500.000000","providerBudgets":[{"provider":"openai","limitType":"capped","budgetLimitUsd":"400.000000","usageUsd":"0.000000"}],"totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateAPIKeyBudget(context.Background(), "org1", "key-1", BudgetConfig{
		BudgetLimitUSD: "500.00",
		ProviderBudgets: []ProviderBudgetEntry{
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
	if got := pb["limitType"]; got != wireProviderLimitCapped {
		t.Errorf("limitType = %v, want capped", got)
	}
	if got := pb["budgetLimitUsd"]; got != "400.00" {
		t.Errorf("budgetLimitUsd = %v, want 400.00", got)
	}
}

func TestBudgetWire_ShouldOmitEmptyProviderBudgets(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","apiKeyId":"key-1","budgetLimitUsd":"500.000000","totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateAPIKeyBudget(context.Background(), "org1", "key-1", BudgetConfig{BudgetLimitUSD: "500.00"})
	if err != nil {
		t.Fatalf("UpdateAPIKeyBudget: %v", err)
	}

	m := decoded(t, lastCapture(t, captured).body)
	if _, ok := m["providerBudgets"]; ok {
		t.Errorf("providerBudgets must be omitted when empty; body: %s", lastCapture(t, captured).body)
	}
}

func TestBudgetWire_ShouldUseProviderIDWhenSet(t *testing.T) {
	client, captured := newWireServer(t, `{"organizationId":"org1","apiKeyId":"key-1","budgetLimitUsd":"500.000000","providerBudgets":[{"providerId":"prov-uuid","limitType":"unlimited","usageUsd":"0.000000"}],"totalSpendUsd":"0.000000","usagePct":"0.00","exhausted":false}`)

	_, err := client.UpdateAPIKeyBudget(context.Background(), "org1", "key-1", BudgetConfig{
		BudgetLimitUSD: "500.00",
		ProviderBudgets: []ProviderBudgetEntry{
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
