package provider

import (
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"strings"
)

const (
	fakeRegisteredProviderID = "66666666-6666-6666-6666-666666666666"
	fakeOrganizationTypeBody = "body"
	fakeUpperCaseAPIKey      = "upper-case-api-key"
)

type fakeRegisteredProvider struct {
	organizationID string
	name           string
}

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

// fixed6 renders a decimal string with exactly six fractional digits.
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

func fakeBudgetError(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"message":         message,
		"fieldViolations": []map[string]string{{"field": "budget", "description": message}},
	})
}

func (f *fakeAPI) serveBudgets(w http.ResponseWriter, r *http.Request, ownerKey string) {
	if strings.HasSuffix(ownerKey, "/"+fakeUpperCaseAPIKey) {
		fakeBudgetError(w, http.StatusNotFound, "budget not found")
		return
	}
	if f.budgets == nil {
		f.budgets = make(map[string]*fakeBudget)
	}

	switch r.Method {
	case http.MethodPatch:
		var in fakeBudget
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			fakeBudgetError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
			return
		}
		if strings.HasSuffix(ownerKey, "/organization/"+fakeOrganizationTypeBody) {
			if in.BudgetType != "BUDGET_TYPE_PER_USER" && in.BudgetType != "BUDGET_TYPE_POOLED" {
				fakeBudgetError(w, http.StatusBadRequest, "organization budgetType is required")
				return
			}
			ownerKey = strings.TrimSuffix(ownerKey, fakeOrganizationTypeBody) + in.BudgetType
		}
		if msg := validateFakeBudget(&in); msg != "" {
			fakeBudgetError(w, http.StatusBadRequest, msg)
			return
		}
		if strings.Contains(ownerKey, "/team/") {
			if in.LimitType != "" {
				fakeBudgetError(w, http.StatusBadRequest, "limitType is not accepted on team budgets")
				return
			}
			if in.BudgetType == "" {
				in.BudgetType = "BUDGET_TYPE_PER_USER"
			}
		}
		if strings.Contains(ownerKey, "/user/") && in.LimitType == "BUDGET_LIMIT_TYPE_CAPPED" {
			if value, ok := new(big.Rat).SetString(in.BudgetLimitUSD); ok && value.Sign() == 0 {
				in.LimitType = "BUDGET_LIMIT_TYPE_UNLIMITED"
			}
		}
		entries, msg := f.filterFakeProviderBudgets(in.ProviderBudgets, extractOrgFromPath(r.URL.Path))
		if msg != "" {
			fakeBudgetError(w, http.StatusBadRequest, msg)
			return
		}
		in.ProviderBudgets = entries
		stored := &fakeBudget{}
		*stored = in
		f.budgets[ownerKey] = stored
		writeFakeBudgetJSON(w, http.StatusOK, r, *stored)

	case http.MethodGet:
		stored, ok := f.budgets[ownerKey]
		if !ok {
			fakeBudgetError(w, http.StatusNotFound, "budget not found")
			return
		}
		writeFakeBudgetJSON(w, http.StatusOK, r, *stored)

	case http.MethodDelete:
		if _, ok := f.budgets[ownerKey]; !ok {
			fakeBudgetError(w, http.StatusNotFound, "budget not found")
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
		if p.Provider == "" && p.ProviderID == "" {
			return fmt.Sprintf("provider_budgets[%d] needs a provider or provider_id", i)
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

func (f *fakeAPI) filterFakeProviderBudgets(entries []fakeProviderBudget, orgID string) ([]fakeProviderBudget, string) {
	kept := make([]fakeProviderBudget, 0, len(entries))
	for _, entry := range entries {
		if entry.Provider != "" && !f.budgetConnectedProviders[entry.Provider] {
			continue
		}
		if entry.ProviderID != "" {
			registered, ok := f.budgetRegisteredProviders[strings.ToLower(entry.ProviderID)]
			if !ok {
				continue
			}
			if registered.organizationID != orgID {
				return nil, fmt.Sprintf("provider_id %s belongs to another organization", entry.ProviderID)
			}
			entry.ProviderID = strings.ToLower(entry.ProviderID)
			entry.ProviderName = registered.name
		}
		kept = append(kept, entry)
	}
	return kept, ""
}

func writeFakeBudgetJSON(w http.ResponseWriter, status int, r *http.Request, b fakeBudget) {
	w.WriteHeader(status)
	resp := map[string]interface{}{
		"organizationId": extractOrgFromPath(r.URL.Path),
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
			entry := map[string]interface{}{
				"limitType":      p.LimitType,
				"budgetLimitUsd": fixed6(p.BudgetLimitUSD),
				"usageUsd":       "0.000000",
			}
			if p.Provider != "" {
				entry["provider"] = p.Provider
			}
			if p.ProviderID != "" {
				entry["providerId"] = p.ProviderID
			}
			if p.ProviderName != "" {
				entry["providerName"] = p.ProviderName
			}
			entries[i] = entry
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
	parts := strings.SplitN(strings.TrimPrefix(path, base), "/", 2)
	return parts[0]
}

// budgetOwnerKey includes the organization and owner kind so unrelated
// owners cannot share a fake budget. Organization PATCH types are completed
// after decoding the body in serveBudgets.
func budgetOwnerKey(r *http.Request) string {
	path := r.URL.Path
	if !strings.HasSuffix(path, "/budget") {
		return ""
	}
	orgID := extractOrgFromPath(path)
	if orgID == "" {
		return ""
	}
	segs := strings.Split(strings.Trim(path, "/"), "/")
	if len(segs) < 2 {
		return ""
	}
	relative := strings.TrimPrefix(path, "/ai-optimizer/v1beta/organizations/"+orgID+"/")
	if relative == "budget" {
		budgetType := r.URL.Query().Get("budgetType")
		if budgetType == "" && r.Method == http.MethodPatch {
			budgetType = fakeOrganizationTypeBody
		}
		return orgID + "/organization/" + budgetType
	}
	owner := segs[len(segs)-2]
	if len(segs) < 3 {
		return ""
	}
	kind := segs[len(segs)-3]
	switch kind {
	case "api-keys":
		if owner != strings.ToLower(owner) {
			return orgID + "/" + fakeUpperCaseAPIKey
		}
		return orgID + "/api-key/" + owner
	case "users":
		return orgID + "/user/" + strings.ToLower(owner)
	case "teams":
		return orgID + "/team/" + strings.ToLower(owner)
	default:
		return ""
	}
}
