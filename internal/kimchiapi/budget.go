package kimchiapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// BudgetType controls how spend is tracked for team and organization budgets.
type BudgetType string

const (
	BudgetTypePerUser BudgetType = "per_user"
	BudgetTypePooled  BudgetType = "pooled"
)

// BudgetLimitType controls how the overall limit of a user budget is determined.
type BudgetLimitType string

const (
	BudgetLimitTypeCapped    BudgetLimitType = "capped"
	BudgetLimitTypeUnlimited BudgetLimitType = "unlimited"
	BudgetLimitTypeInherit   BudgetLimitType = "inherit"
)

// ProviderLimitType controls how a per-provider budget entry limits spend.
type ProviderLimitType string

const (
	ProviderLimitTypeDisabled  ProviderLimitType = "disabled"
	ProviderLimitTypeUnlimited ProviderLimitType = "unlimited"
	ProviderLimitTypeCapped    ProviderLimitType = "capped"
)

// ProviderBudgetLimit limits spend for one provider.
type ProviderBudgetLimit struct {
	Provider       string
	ProviderID     string
	LimitType      ProviderLimitType
	BudgetLimitUSD string
	UsageUSD       string
	ProviderName   string
}

// BudgetSettings is the budget configuration sent on update.
type BudgetSettings struct {
	BudgetLimitUSD  string
	BudgetType      BudgetType
	LimitType       BudgetLimitType
	ProviderBudgets []ProviderBudgetLimit
}

// BudgetStatus is the computed monthly spend status of a budget.
type BudgetStatus struct {
	TotalSpendUSD string
	UsagePct      string
	Exhausted     bool
}

// APIKeyBudgetResult is the budget of one API key.
type APIKeyBudgetResult struct {
	OrganizationID string
	APIKeyID       string
	BudgetSettings
	Status BudgetStatus
}

// UserBudgetResult is the budget of one user.
type UserBudgetResult struct {
	OrganizationID string
	UserID         string
	BudgetSettings
	Status BudgetStatus

	ResolvedBudgetLimitUSD string
	ResolvedBudgetType     string
}

// TeamBudgetResult is the budget of one team.
type TeamBudgetResult struct {
	OrganizationID string
	TeamID         string
	BudgetSettings
	Status BudgetStatus
}

// OrganizationBudgetResult is one organization budget (per budget type).
type OrganizationBudgetResult struct {
	OrganizationID string
	BudgetSettings
	Status BudgetStatus
}

func budgetTypeToWire(t BudgetType) string {
	switch t {
	case BudgetTypePooled:
		return "BUDGET_TYPE_POOLED"
	case BudgetTypePerUser:
		return "BUDGET_TYPE_PER_USER"
	default:
		return ""
	}
}

func budgetTypeFromWire(w string) BudgetType {
	if w == "BUDGET_TYPE_POOLED" {
		return BudgetTypePooled
	}
	return BudgetTypePerUser
}

func limitTypeToWire(t BudgetLimitType) string {
	switch t {
	case BudgetLimitTypeUnlimited:
		return "BUDGET_LIMIT_TYPE_UNLIMITED"
	case BudgetLimitTypeInherit:
		return "BUDGET_LIMIT_TYPE_INHERIT"
	case BudgetLimitTypeCapped:
		return "BUDGET_LIMIT_TYPE_CAPPED"
	default:
		return ""
	}
}

func limitTypeFromWire(w string) BudgetLimitType {
	switch w {
	case "BUDGET_LIMIT_TYPE_UNLIMITED":
		return BudgetLimitTypeUnlimited
	case "BUDGET_LIMIT_TYPE_INHERIT":
		return BudgetLimitTypeInherit
	default:
		return BudgetLimitTypeCapped
	}
}

func providerLimitTypeFromWire(w string) ProviderLimitType {
	switch w {
	case "PROVIDER_BUDGET_LIMIT_TYPE_UNLIMITED":
		return ProviderLimitTypeUnlimited
	case "PROVIDER_BUDGET_LIMIT_TYPE_CAPPED":
		return ProviderLimitTypeCapped
	default:
		return ProviderLimitTypeDisabled
	}
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func budgetTypePointer(value string) *BudgetConfigBudgetType {
	if value == "" {
		return nil
	}
	wire := BudgetConfigBudgetType(value)
	return &wire
}

func limitTypePointer(value string) *BudgetConfigLimitType {
	if value == "" {
		return nil
	}
	wire := BudgetConfigLimitType(value)
	return &wire
}

func providerBudgetsToWire(entries []ProviderBudgetLimit) *[]ProviderBudgetEntry {
	if len(entries) == 0 {
		return nil
	}
	wire := make([]ProviderBudgetEntry, 0, len(entries))
	for _, entry := range entries {
		var limitType *ProviderBudgetEntryLimitType
		if entry.LimitType != "" {
			value := ProviderBudgetEntryLimitType("PROVIDER_BUDGET_LIMIT_TYPE_" + strings.ToUpper(string(entry.LimitType)))
			limitType = &value
		}
		wire = append(wire, ProviderBudgetEntry{
			Provider:       optionalString(entry.Provider),
			ProviderId:     optionalString(entry.ProviderID),
			LimitType:      limitType,
			BudgetLimitUsd: optionalString(entry.BudgetLimitUSD),
		})
	}
	return &wire
}

func providerBudgetsFromWire(entries *[]ProviderBudgetEntry) []ProviderBudgetLimit {
	if entries == nil {
		return nil
	}
	out := make([]ProviderBudgetLimit, 0, len(*entries))
	for _, entry := range *entries {
		out = append(out, ProviderBudgetLimit{
			Provider:       stringValue(entry.Provider),
			ProviderID:     stringValue(entry.ProviderId),
			LimitType:      providerLimitTypeFromWire(stringValueEnum(entry.LimitType)),
			BudgetLimitUSD: stringValue(entry.BudgetLimitUsd),
			UsageUSD:       stringValue(entry.UsageUsd),
			ProviderName:   stringValue(entry.ProviderName),
		})
	}
	return out
}

func stringValueEnum[T ~string](value *T) string {
	if value == nil {
		return ""
	}
	return string(*value)
}

func budgetSettings(limit *string, entries *[]ProviderBudgetEntry) BudgetSettings {
	return BudgetSettings{
		BudgetLimitUSD:  stringValue(limit),
		ProviderBudgets: providerBudgetsFromWire(entries),
	}
}

func budgetStatus(totalSpend, usagePct *string, exhausted *bool) BudgetStatus {
	status := BudgetStatus{TotalSpendUSD: stringValue(totalSpend), UsagePct: stringValue(usagePct)}
	if exhausted != nil {
		status.Exhausted = *exhausted
	}
	return status
}

func apiKeyBudgetResult(value *APIKeyBudget) APIKeyBudgetResult {
	return APIKeyBudgetResult{
		OrganizationID: stringValue(value.OrganizationId),
		APIKeyID:       stringValue(value.ApiKeyId),
		BudgetSettings: budgetSettings(value.BudgetLimitUsd, value.ProviderBudgets),
		Status:         budgetStatus(value.TotalSpendUsd, value.UsagePct, value.Exhausted),
	}
}

func userBudgetResult(value *UserBudget) UserBudgetResult {
	settings := budgetSettings(value.BudgetLimitUsd, value.ProviderBudgets)
	settings.LimitType = limitTypeFromWire(stringValueEnum(value.LimitType))
	return UserBudgetResult{
		OrganizationID:         stringValue(value.OrganizationId),
		UserID:                 stringValue(value.UserId),
		BudgetSettings:         settings,
		Status:                 budgetStatus(value.TotalSpendUsd, value.UsagePct, value.Exhausted),
		ResolvedBudgetLimitUSD: stringValue(value.ResolvedBudgetLimitUsd),
		ResolvedBudgetType:     userResolvedTypeFromWire(stringValueEnum(value.ResolvedBudgetType)),
	}
}

func teamBudgetResult(value *TeamBudget) TeamBudgetResult {
	settings := budgetSettings(value.BudgetLimitUsd, value.ProviderBudgets)
	settings.BudgetType = budgetTypeFromWire(stringValueEnum(value.BudgetType))
	return TeamBudgetResult{
		OrganizationID: stringValue(value.OrganizationId),
		TeamID:         stringValue(value.TeamId),
		BudgetSettings: settings,
		Status:         budgetStatus(value.TotalSpendUsd, value.UsagePct, value.Exhausted),
	}
}

func organizationBudgetResult(value *OrganizationBudget) OrganizationBudgetResult {
	settings := budgetSettings(value.BudgetLimitUsd, value.ProviderBudgets)
	settings.BudgetType = budgetTypeFromWire(stringValueEnum(value.BudgetType))
	return OrganizationBudgetResult{
		OrganizationID: stringValue(value.OrganizationId),
		BudgetSettings: settings,
		Status:         budgetStatus(value.TotalSpendUsd, value.UsagePct, value.Exhausted),
	}
}

func validateBudgetPath(organizationID, ownerKind, ownerID string) error {
	if err := ValidateID("organization id", organizationID); err != nil {
		return err
	}
	if ownerKind != "" {
		return ValidateID(ownerKind, ownerID)
	}
	return nil
}

func (c *Client) budgetDelete(operation func() (*http.Response, error)) error {
	resp, err := operation()
	if err != nil {
		return &TransportError{Method: http.MethodDelete, URL: c.baseURL, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return &TransportError{Method: http.MethodDelete, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode >= http.StatusMultipleChoices {
		return c.apiError(resp.StatusCode, body)
	}
	return nil
}

// UpdateAPIKeyBudget upserts the budget for one API key.
func (c *Client) UpdateAPIKeyBudget(ctx context.Context, organizationID, apiKeyID string, config BudgetSettings) (APIKeyBudgetResult, error) {
	if err := validateBudgetPath(organizationID, "API key id", apiKeyID); err != nil {
		return APIKeyBudgetResult{}, err
	}
	resp, err := c.writeAPI.APIKeysAPIUpdateAPIKeyBudgetWithResponse(ctx, organizationID, apiKeyID, APIKeyBudgetConfig{
		BudgetLimitUsd:  &config.BudgetLimitUSD,
		ProviderBudgets: providerBudgetsToWire(config.ProviderBudgets),
	})
	if err != nil {
		return APIKeyBudgetResult{}, &TransportError{Method: http.MethodPatch, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return APIKeyBudgetResult{}, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return APIKeyBudgetResult{}, errors.New("kimchi API returned an empty API key budget update response")
	}
	return apiKeyBudgetResult(resp.JSON200), nil
}

// GetAPIKeyBudget fetches the budget for one API key.
func (c *Client) GetAPIKeyBudget(ctx context.Context, organizationID, apiKeyID string) (APIKeyBudgetResult, error) {
	if err := validateBudgetPath(organizationID, "API key id", apiKeyID); err != nil {
		return APIKeyBudgetResult{}, err
	}
	resp, err := c.retryGET(ctx, func() (*http.Response, error) {
		return c.api.APIKeysAPIGetAPIKeyBudget(ctx, organizationID, apiKeyID)
	})
	if err != nil {
		return APIKeyBudgetResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	parsed, err := ParseAPIKeysAPIGetAPIKeyBudgetResponse(resp)
	if err != nil {
		return APIKeyBudgetResult{}, fmt.Errorf("parse get API key budget response: %w", err)
	}
	if parsed.StatusCode() >= http.StatusMultipleChoices {
		return APIKeyBudgetResult{}, c.apiError(parsed.StatusCode(), parsed.Body)
	}
	if parsed.JSON200 == nil {
		return APIKeyBudgetResult{}, errors.New("kimchi API returned an empty API key budget get response")
	}
	return apiKeyBudgetResult(parsed.JSON200), nil
}

// DeleteAPIKeyBudget removes the budget for one API key.
func (c *Client) DeleteAPIKeyBudget(ctx context.Context, organizationID, apiKeyID string) error {
	if err := validateBudgetPath(organizationID, "API key id", apiKeyID); err != nil {
		return err
	}
	return c.budgetDelete(func() (*http.Response, error) {
		return c.api.APIKeysAPIDeleteAPIKeyBudget(ctx, organizationID, apiKeyID)
	})
}

// UpdateUserBudget upserts the budget for one user.
func (c *Client) UpdateUserBudget(ctx context.Context, organizationID, userID string, config BudgetSettings) (UserBudgetResult, error) {
	if err := validateBudgetPath(organizationID, "user id", userID); err != nil {
		return UserBudgetResult{}, err
	}
	resp, err := c.writeAPI.APIKeysAPIUpdateUserBudgetWithResponse(ctx, organizationID, userID, BudgetConfig{
		BudgetLimitUsd:  &config.BudgetLimitUSD,
		LimitType:       limitTypePointer(limitTypeToWire(config.LimitType)),
		ProviderBudgets: providerBudgetsToWire(config.ProviderBudgets),
	})
	if err != nil {
		return UserBudgetResult{}, &TransportError{Method: http.MethodPatch, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return UserBudgetResult{}, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return UserBudgetResult{}, errors.New("kimchi API returned an empty user budget update response")
	}
	return userBudgetResult(resp.JSON200), nil
}

// GetUserBudget fetches the budget for one user.
func (c *Client) GetUserBudget(ctx context.Context, organizationID, userID string) (UserBudgetResult, error) {
	if err := validateBudgetPath(organizationID, "user id", userID); err != nil {
		return UserBudgetResult{}, err
	}
	resp, err := c.retryGET(ctx, func() (*http.Response, error) {
		return c.api.APIKeysAPIGetUserBudget(ctx, organizationID, userID)
	})
	if err != nil {
		return UserBudgetResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	parsed, err := ParseAPIKeysAPIGetUserBudgetResponse(resp)
	if err != nil {
		return UserBudgetResult{}, fmt.Errorf("parse get user budget response: %w", err)
	}
	if parsed.StatusCode() >= http.StatusMultipleChoices {
		return UserBudgetResult{}, c.apiError(parsed.StatusCode(), parsed.Body)
	}
	if parsed.JSON200 == nil {
		return UserBudgetResult{}, errors.New("kimchi API returned an empty user budget get response")
	}
	return userBudgetResult(parsed.JSON200), nil
}

// DeleteUserBudget removes the budget for one user.
func (c *Client) DeleteUserBudget(ctx context.Context, organizationID, userID string) error {
	if err := validateBudgetPath(organizationID, "user id", userID); err != nil {
		return err
	}
	return c.budgetDelete(func() (*http.Response, error) {
		return c.api.APIKeysAPIDeleteUserBudget(ctx, organizationID, userID)
	})
}

// UpdateTeamBudget upserts the budget for one team.
func (c *Client) UpdateTeamBudget(ctx context.Context, organizationID, teamID string, config BudgetSettings) (TeamBudgetResult, error) {
	if err := validateBudgetPath(organizationID, "team id", teamID); err != nil {
		return TeamBudgetResult{}, err
	}
	resp, err := c.writeAPI.APIKeysAPIUpdateTeamBudgetWithResponse(ctx, organizationID, teamID, BudgetConfig{
		BudgetLimitUsd:  &config.BudgetLimitUSD,
		BudgetType:      budgetTypePointer(budgetTypeToWire(config.BudgetType)),
		ProviderBudgets: providerBudgetsToWire(config.ProviderBudgets),
	})
	if err != nil {
		return TeamBudgetResult{}, &TransportError{Method: http.MethodPatch, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return TeamBudgetResult{}, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return TeamBudgetResult{}, errors.New("kimchi API returned an empty team budget update response")
	}
	return teamBudgetResult(resp.JSON200), nil
}

// GetTeamBudget fetches the budget for one team.
func (c *Client) GetTeamBudget(ctx context.Context, organizationID, teamID string) (TeamBudgetResult, error) {
	if err := validateBudgetPath(organizationID, "team id", teamID); err != nil {
		return TeamBudgetResult{}, err
	}
	resp, err := c.retryGET(ctx, func() (*http.Response, error) {
		return c.api.APIKeysAPIGetTeamBudget(ctx, organizationID, teamID)
	})
	if err != nil {
		return TeamBudgetResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	parsed, err := ParseAPIKeysAPIGetTeamBudgetResponse(resp)
	if err != nil {
		return TeamBudgetResult{}, fmt.Errorf("parse get team budget response: %w", err)
	}
	if parsed.StatusCode() >= http.StatusMultipleChoices {
		return TeamBudgetResult{}, c.apiError(parsed.StatusCode(), parsed.Body)
	}
	if parsed.JSON200 == nil {
		return TeamBudgetResult{}, errors.New("kimchi API returned an empty team budget get response")
	}
	return teamBudgetResult(parsed.JSON200), nil
}

// DeleteTeamBudget removes the budget for one team.
func (c *Client) DeleteTeamBudget(ctx context.Context, organizationID, teamID string) error {
	if err := validateBudgetPath(organizationID, "team id", teamID); err != nil {
		return err
	}
	return c.budgetDelete(func() (*http.Response, error) {
		return c.api.APIKeysAPIDeleteTeamBudget(ctx, organizationID, teamID)
	})
}

// UpdateOrganizationBudget upserts one organization budget (per type).
func (c *Client) UpdateOrganizationBudget(ctx context.Context, organizationID string, config BudgetSettings) (OrganizationBudgetResult, error) {
	if err := validateBudgetPath(organizationID, "", ""); err != nil {
		return OrganizationBudgetResult{}, err
	}
	wireType := budgetTypeToWire(config.BudgetType)
	var budgetType *OrganizationBudgetConfigBudgetType
	if wireType != "" {
		value := OrganizationBudgetConfigBudgetType(wireType)
		budgetType = &value
	}
	resp, err := c.writeAPI.APIKeysAPIUpdateOrganizationBudgetWithResponse(ctx, organizationID, OrganizationBudgetConfig{
		BudgetLimitUsd:  &config.BudgetLimitUSD,
		BudgetType:      budgetType,
		ProviderBudgets: providerBudgetsToWire(config.ProviderBudgets),
	})
	if err != nil {
		return OrganizationBudgetResult{}, &TransportError{Method: http.MethodPatch, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return OrganizationBudgetResult{}, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return OrganizationBudgetResult{}, errors.New("kimchi API returned an empty organization budget update response")
	}
	return organizationBudgetResult(resp.JSON200), nil
}

// GetOrganizationBudget fetches one organization budget by type.
func (c *Client) GetOrganizationBudget(ctx context.Context, organizationID string, budgetType BudgetType) (OrganizationBudgetResult, error) {
	if err := validateBudgetPath(organizationID, "", ""); err != nil {
		return OrganizationBudgetResult{}, err
	}
	wireType := APIKeysAPIGetOrganizationBudgetParamsBudgetType(budgetTypeToWire(budgetType))
	resp, err := c.retryGET(ctx, func() (*http.Response, error) {
		return c.api.APIKeysAPIGetOrganizationBudget(ctx, organizationID, &APIKeysAPIGetOrganizationBudgetParams{BudgetType: &wireType})
	})
	if err != nil {
		return OrganizationBudgetResult{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	parsed, err := ParseAPIKeysAPIGetOrganizationBudgetResponse(resp)
	if err != nil {
		return OrganizationBudgetResult{}, fmt.Errorf("parse get organization budget response: %w", err)
	}
	if parsed.StatusCode() >= http.StatusMultipleChoices {
		return OrganizationBudgetResult{}, c.apiError(parsed.StatusCode(), parsed.Body)
	}
	if parsed.JSON200 == nil {
		return OrganizationBudgetResult{}, errors.New("kimchi API returned an empty organization budget get response")
	}
	return organizationBudgetResult(parsed.JSON200), nil
}

// DeleteOrganizationBudget removes one organization budget by type.
func (c *Client) DeleteOrganizationBudget(ctx context.Context, organizationID string, budgetType BudgetType) error {
	if err := validateBudgetPath(organizationID, "", ""); err != nil {
		return err
	}
	wireType := APIKeysAPIDeleteOrganizationBudgetParamsBudgetType(budgetTypeToWire(budgetType))
	return c.budgetDelete(func() (*http.Response, error) {
		return c.api.APIKeysAPIDeleteOrganizationBudget(ctx, organizationID, &APIKeysAPIDeleteOrganizationBudgetParams{BudgetType: &wireType})
	})
}

func userResolvedTypeFromWire(w string) string {
	switch w {
	case "RESOLVED_BUDGET_TYPE_USER":
		return "user"
	case "RESOLVED_BUDGET_TYPE_TEAM_PER_USER":
		return "team_per_user"
	case "RESOLVED_BUDGET_TYPE_TEAM_POOLED":
		return "team_pooled"
	case "RESOLVED_BUDGET_TYPE_ORG_SOFT":
		return "org_soft"
	default:
		return ""
	}
}
