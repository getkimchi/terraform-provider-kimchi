package provider

import (
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
)

// Budget fake API: models the real API's contract — fixed6 decimal echoes,
// 404-on-get/delete for missing budgets, upsert on PATCH, and the API's
// provider-budget validation (XOR provider/provider_id, capped/unlimited
// only for registered providers, no duplicates).

type fakeBudget struct {
	BudgetLimitUSD  string               `json:"budgetLimitUsd"`
	BudgetType      string               `json:"budgetType,omitempty"`
	LimitType       string               `json:"limitType,omitempty"`
	ProviderBudgets []fakeProviderBudget `json:"providerBudgets,omitempty"`
}

type fakeProviderBudget struct {
	Provider       string `json:"provider,omitempty"`
	ProviderID     string `json:"providerId,omitempty"`
	LimitType      string `json:"limitType"`
	BudgetLimitUSD string `json:"budgetLimitUsd,omitempty"`
	UsageUSD       string `json:"usageUsd,omitempty"`
	ProviderName   string `json:"providerName,omitempty"`
}

// fixed6 renders a decimal string with exactly six fractional digits,
// mirroring the real API's decimal.StringFixed(6) echo.
func fixed6(s string) string {
	if s == "" {
		return "0.000000"
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return s
	}
	f := new(big.Float).SetPrec(200).SetRat(r)
	return f.Text('f', 6)
}

// serveBudgets handles all budget endpoints. The URL is one of:
//
//	.../{org}/api-keys/{keyId}/budget
//	.../{org}/users/{userId}/budget
//	.../{org}/teams/{teamId}/budget
//	.../{org}/budget[?budgetType=...]
//
// The ownerKey uniquely identifies the budget within the org: the API key
// ID, user ID, team ID, or the budget type for org budgets.
func (f *fakeAPI) serveBudgets(w http.ResponseWriter, r *http.Request, ownerKey string) {
	if ownerKey == "" {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, `{"message":"missing budget owner"}`)
		return
	}

	if f.budgets == nil {
		f.budgets = make(map[string]*fakeBudget)
	}

	switch r.Method {
	case http.MethodPatch:
		var in fakeBudget
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"message":"invalid JSON body: %s"}`, err.Error())
			return
		}
		if msg := validateFakeBudget(&in); msg != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprintf(w, `{"message":%q, "fieldViolations":[{"field":"budget","description":%q}]}`, msg, msg)
			return
		}
		stored := f.budgets[ownerKey]
		if stored == nil {
			stored = &fakeBudget{}
			f.budgets[ownerKey] = stored
		}
		*stored = in
		writeFakeBudgetJSON(w, http.StatusOK, r, *stored)

	case http.MethodGet:
		stored, ok := f.budgets[ownerKey]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"message":"budget not found"}`)
			return
		}
		writeFakeBudgetJSON(w, http.StatusOK, r, *stored)

	case http.MethodDelete:
		if _, ok := f.budgets[ownerKey]; !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprint(w, `{"message":"budget not found"}`)
			return
		}
		delete(f.budgets, ownerKey)
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, `{}`)

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func validateFakeBudget(b *fakeBudget) string {
	if b.BudgetLimitUSD != "" {
		r, ok := new(big.Rat).SetString(b.BudgetLimitUSD)
		if !ok || r.Sign() < 0 {
			return "invalid budget_limit_usd"
		}
	}
	seenSlug := map[string]bool{}
	seenID := map[string]bool{}
	for i, p := range b.ProviderBudgets {
		if p.Provider != "" && p.ProviderID != "" {
			return fmt.Sprintf("provider_budgets[%d] sets both provider and provider_id", i)
		}
		if p.ProviderID != "" {
			if p.LimitType != "PROVIDER_BUDGET_LIMIT_TYPE_CAPPED" && p.LimitType != "PROVIDER_BUDGET_LIMIT_TYPE_UNLIMITED" {
				return fmt.Sprintf("provider_budgets[%d] with a provider_id must be capped or unlimited", i)
			}
			if seenID[p.ProviderID] {
				return fmt.Sprintf("provider_id %s is listed more than once", p.ProviderID)
			}
			seenID[p.ProviderID] = true
		}
		if p.Provider != "" {
			if seenSlug[p.Provider] {
				return fmt.Sprintf("provider %q is listed more than once", p.Provider)
			}
			seenSlug[p.Provider] = true
		}
	}
	return ""
}

func writeFakeBudgetJSON(w http.ResponseWriter, status int, r *http.Request, b fakeBudget) {
	w.WriteHeader(status)
	orgID := extractOrgFromPath(r.URL.Path)
	resp := map[string]interface{}{
		"organizationId": orgID,
		"budgetLimitUsd": fixed6(b.BudgetLimitUSD),
		"totalSpendUsd":  "0.000000",
		"usagePct":       "0.00",
		"exhausted":      false,
	}
	if b.BudgetType != "" {
		resp["budgetType"] = b.BudgetType
	}
	if b.LimitType != "" {
		resp["limitType"] = b.LimitType
	}
	if len(b.ProviderBudgets) > 0 {
		entries := make([]map[string]interface{}, len(b.ProviderBudgets))
		for i, p := range b.ProviderBudgets {
			entries[i] = map[string]interface{}{
				"provider":       p.Provider,
				"providerId":     p.ProviderID,
				"limitType":      p.LimitType,
				"budgetLimitUsd": fixed6(p.BudgetLimitUSD),
			}
		}
		resp["providerBudgets"] = entries
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func extractOrgFromPath(path string) string {
	const base = "/ai-optimizer/v1beta/organizations/"
	if !strings.HasPrefix(path, base) {
		return ""
	}
	rest := strings.TrimPrefix(path, base)
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) > 0 {
		return parts[0]
	}
	return ""
}

// budgetOwnerKey extracts the budget owner key from the path, or returns
// "" if this is not a budget path. Supported patterns:
//
//	.../api-keys/{keyId}/budget  -> keyId
//	.../users/{userId}/budget    -> userId
//	.../teams/{teamId}/budget    -> teamId
//	.../budget                   -> budgetType (from query or body)
func budgetOwnerKey(r *http.Request) string {
	path := r.URL.Path
	if !strings.Contains(path, "/budget") {
		return ""
	}

	// Extract the segment before "budget"
	// e.g. /ai-optimizer/v1beta/organizations/{org}/api-keys/{keyId}/budget
	segs := strings.Split(strings.Trim(path, "/"), "/")
	if len(segs) < 2 {
		return ""
	}
	last := segs[len(segs)-1]
	if last != "budget" {
		return ""
	}

	if len(segs) >= 2 {
		owner := segs[len(segs)-2]
		// Check if the second-to-last is a known resource type (meaning
		// this is an org-level budget, not a keyed budget)
		if owner == "budget" {
			// Org budget: /budget — the key is the budgetType
			bt := r.URL.Query().Get("budgetType")
			if bt == "" && r.Method == http.MethodPatch {
				var body map[string]interface{}
				if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
					if v, ok := body["budgetType"].(string); ok {
						bt = v
					}
				}
			}
			if bt == "" {
				bt = "BUDGET_TYPE_POOLED"
			}
			return bt
		}
		// Keyed budget: the segment before "budget" is the owner ID
		return owner
	}
	return ""
}
