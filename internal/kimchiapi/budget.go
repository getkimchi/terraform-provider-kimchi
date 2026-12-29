package kimchiapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/hashicorp/terraform-plugin-log/tflog"
)

// Budget domain types and client for the ai-optimizer budgets API
// (/ai-optimizer/v1beta/organizations/{org}/...).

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

// ProviderBudgetEntry limits spend for one provider.
type ProviderBudgetEntry struct {
	Provider       string
	ProviderID     string
	LimitType      ProviderLimitType
	BudgetLimitUSD string
	UsageUSD       string
	ProviderName   string
}

// BudgetConfig is the budget configuration sent on update.
type BudgetConfig struct {
	BudgetLimitUSD  string
	BudgetType      BudgetType
	LimitType       BudgetLimitType
	ProviderBudgets []ProviderBudgetEntry
}

// BudgetStatus is the computed monthly spend status of a budget.
type BudgetStatus struct {
	TotalSpendUSD string
	UsagePct      string
	Exhausted     bool
}

// APIKeyBudget is the budget of one API key.
type APIKeyBudget struct {
	OrganizationID string
	APIKeyID       string
	BudgetConfig
	Status BudgetStatus
}

// UserBudget is the budget of one user.
type UserBudget struct {
	OrganizationID string
	UserID         string
	BudgetConfig
	Status BudgetStatus

	ResolvedBudgetLimitUSD string
	ResolvedBudgetType     string
}

// TeamBudget is the budget of one team.
type TeamBudget struct {
	OrganizationID string
	TeamID         string
	BudgetConfig
	Status BudgetStatus
}

// OrganizationBudget is one organization budget (per budget type).
type OrganizationBudget struct {
	OrganizationID string
	BudgetConfig
	Status BudgetStatus
}

// Wire types (protojson camelCase).

type wireBudgetConfig struct {
	BudgetLimitUSD  string               `json:"budgetLimitUsd"`
	BudgetType      string               `json:"budgetType,omitempty"`
	LimitType       string               `json:"limitType,omitempty"`
	ProviderBudgets []wireProviderBudget `json:"providerBudgets,omitempty"`
}

type wireProviderBudget struct {
	Provider       string `json:"provider,omitempty"`
	ProviderID     string `json:"providerId,omitempty"`
	LimitType      string `json:"limitType"`
	BudgetLimitUSD string `json:"budgetLimitUsd,omitempty"`
	UsageUSD       string `json:"usageUsd,omitempty"`
	ProviderName   string `json:"providerName,omitempty"`
}

type wireBudgetFields struct {
	OrganizationID  string               `json:"organizationId"`
	BudgetLimitUSD  string               `json:"budgetLimitUsd"`
	TotalSpendUSD   string               `json:"totalSpendUsd"`
	UsagePct        string               `json:"usagePct"`
	Exhausted       bool                 `json:"exhausted"`
	ProviderBudgets []wireProviderBudget `json:"providerBudgets,omitempty"`
}

type wireAPIKeyBudget struct {
	OrganizationID string `json:"organizationId"`
	APIKeyID       string `json:"apiKeyId"`
	wireBudgetFields
}

type wireUserBudget struct {
	OrganizationID string `json:"organizationId"`
	UserID         string `json:"userId"`
	BudgetLimitUSD string `json:"budgetLimitUsd"`
	LimitType      string `json:"limitType,omitempty"`
	wireBudgetFields
	ResolvedBudgetLimitUSD string `json:"resolvedBudgetLimitUsd,omitempty"`
	ResolvedBudgetType     string `json:"resolvedBudgetType,omitempty"`
}

type wireTeamBudget struct {
	OrganizationID string `json:"organizationId"`
	TeamID         string `json:"teamId"`
	BudgetLimitUSD string `json:"budgetLimitUsd"`
	BudgetType     string `json:"budgetType,omitempty"`
	wireBudgetFields
}

type wireOrganizationBudget struct {
	OrganizationID string `json:"organizationId"`
	BudgetLimitUSD string `json:"budgetLimitUsd"`
	BudgetType     string `json:"budgetType,omitempty"`
	wireBudgetFields
}

// Enum name mapping (protojson emits enum value names).
const (
	wireBudgetTypePerUser = "BUDGET_TYPE_PER_USER"
	wireBudgetTypePooled  = "BUDGET_TYPE_POOLED"

	wireLimitTypeCapped    = "BUDGET_LIMIT_TYPE_CAPPED"
	wireLimitTypeUnlimited = "BUDGET_LIMIT_TYPE_UNLIMITED"
	wireLimitTypeInherit   = "BUDGET_LIMIT_TYPE_INHERIT"

	wireProviderLimitDisabled  = "PROVIDER_BUDGET_LIMIT_TYPE_DISABLED"
	wireProviderLimitUnlimited = "PROVIDER_BUDGET_LIMIT_TYPE_UNLIMITED"
	wireProviderLimitCapped    = "PROVIDER_BUDGET_LIMIT_TYPE_CAPPED"
)

func budgetTypeToWire(t BudgetType) string {
	switch t {
	case BudgetTypePooled:
		return wireBudgetTypePooled
	case BudgetTypePerUser:
		return wireBudgetTypePerUser
	default:
		return ""
	}
}

func budgetTypeFromWire(w string) BudgetType {
	if w == wireBudgetTypePooled {
		return BudgetTypePooled
	}
	return BudgetTypePerUser
}

func limitTypeToWire(t BudgetLimitType) string {
	switch t {
	case BudgetLimitTypeUnlimited:
		return wireLimitTypeUnlimited
	case BudgetLimitTypeInherit:
		return wireLimitTypeInherit
	case BudgetLimitTypeCapped:
		return wireLimitTypeCapped
	default:
		return ""
	}
}

func limitTypeFromWire(w string) BudgetLimitType {
	switch w {
	case wireLimitTypeUnlimited:
		return BudgetLimitTypeUnlimited
	case wireLimitTypeInherit:
		return BudgetLimitTypeInherit
	default:
		return BudgetLimitTypeCapped
	}
}

func providerLimitTypeToWire(t ProviderLimitType) string {
	switch t {
	case ProviderLimitTypeUnlimited:
		return wireProviderLimitUnlimited
	case ProviderLimitTypeCapped:
		return wireProviderLimitCapped
	default:
		return wireProviderLimitDisabled
	}
}

func providerLimitTypeFromWire(w string) ProviderLimitType {
	switch w {
	case wireProviderLimitUnlimited:
		return ProviderLimitTypeUnlimited
	case wireProviderLimitCapped:
		return ProviderLimitTypeCapped
	default:
		return ProviderLimitTypeDisabled
	}
}

func toWireBudgetConfig(c BudgetConfig) wireBudgetConfig {
	w := wireBudgetConfig{
		BudgetLimitUSD: c.BudgetLimitUSD,
		BudgetType:     budgetTypeToWire(c.BudgetType),
		LimitType:      limitTypeToWire(c.LimitType),
	}
	for _, p := range c.ProviderBudgets {
		w.ProviderBudgets = append(w.ProviderBudgets, wireProviderBudget{
			Provider:       p.Provider,
			ProviderID:     p.ProviderID,
			LimitType:      providerLimitTypeToWire(p.LimitType),
			BudgetLimitUSD: p.BudgetLimitUSD,
		})
	}
	return w
}

func fromWireProviderBudgets(entries []wireProviderBudget) []ProviderBudgetEntry {
	out := make([]ProviderBudgetEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, ProviderBudgetEntry{
			Provider:       e.Provider,
			ProviderID:     e.ProviderID,
			LimitType:      providerLimitTypeFromWire(e.LimitType),
			BudgetLimitUSD: e.BudgetLimitUSD,
			UsageUSD:       e.UsageUSD,
			ProviderName:   e.ProviderName,
		})
	}
	return out
}

func fromWireBudgetFields(w wireBudgetFields) (BudgetConfig, BudgetStatus) {
	return BudgetConfig{
		BudgetLimitUSD:  w.BudgetLimitUSD,
		ProviderBudgets: fromWireProviderBudgets(w.ProviderBudgets),
	}, BudgetStatus{
		TotalSpendUSD: w.TotalSpendUSD,
		UsagePct:      w.UsagePct,
		Exhausted:     w.Exhausted,
	}
}

func (c *Client) budgetPath(organizationID, suffix string) string {
	return fmt.Sprintf("/ai-optimizer/v1beta/organizations/%s/%s", organizationID, suffix)
}

// UpdateAPIKeyBudget upserts the budget for one API key.
func (c *Client) UpdateAPIKeyBudget(ctx context.Context, organizationID, apiKeyID string, config BudgetConfig) (APIKeyBudget, error) {
	var out wireAPIKeyBudget
	if err := c.doJSON(ctx, http.MethodPatch, c.budgetPath(organizationID, "api-keys/"+apiKeyID+"/budget"), toWireBudgetConfig(config), &out); err != nil {
		return APIKeyBudget{}, err
	}
	cfg, status := fromWireBudgetFields(out.wireBudgetFields)
	return APIKeyBudget{
		OrganizationID: out.OrganizationID,
		APIKeyID:       out.APIKeyID,
		BudgetConfig:   cfg,
		Status:         status,
	}, nil
}

// GetAPIKeyBudget fetches the budget for one API key.
func (c *Client) GetAPIKeyBudget(ctx context.Context, organizationID, apiKeyID string) (APIKeyBudget, error) {
	var out wireAPIKeyBudget
	if err := c.doJSON(ctx, http.MethodGet, c.budgetPath(organizationID, "api-keys/"+apiKeyID+"/budget"), nil, &out); err != nil {
		return APIKeyBudget{}, err
	}
	cfg, status := fromWireBudgetFields(out.wireBudgetFields)
	return APIKeyBudget{
		OrganizationID: out.OrganizationID,
		APIKeyID:       out.APIKeyID,
		BudgetConfig:   cfg,
		Status:         status,
	}, nil
}

// DeleteAPIKeyBudget removes the budget for one API key.
func (c *Client) DeleteAPIKeyBudget(ctx context.Context, organizationID, apiKeyID string) error {
	return c.doJSON(ctx, http.MethodDelete, c.budgetPath(organizationID, "api-keys/"+apiKeyID+"/budget"), nil, nil)
}

// UpdateUserBudget upserts the budget for one user.
func (c *Client) UpdateUserBudget(ctx context.Context, organizationID, userID string, config BudgetConfig) (UserBudget, error) {
	var out wireUserBudget
	if err := c.doJSON(ctx, http.MethodPatch, c.budgetPath(organizationID, "users/"+userID+"/budget"), toWireBudgetConfig(config), &out); err != nil {
		return UserBudget{}, err
	}
	cfg, status := fromWireBudgetFields(out.wireBudgetFields)
	cfg.LimitType = limitTypeFromWire(out.LimitType)
	return UserBudget{
		OrganizationID:         out.OrganizationID,
		UserID:                 out.UserID,
		BudgetConfig:           cfg,
		Status:                 status,
		ResolvedBudgetLimitUSD: out.ResolvedBudgetLimitUSD,
		ResolvedBudgetType:     userResolvedTypeFromWire(out.ResolvedBudgetType),
	}, nil
}

// GetUserBudget fetches the budget for one user.
func (c *Client) GetUserBudget(ctx context.Context, organizationID, userID string) (UserBudget, error) {
	var out wireUserBudget
	if err := c.doJSON(ctx, http.MethodGet, c.budgetPath(organizationID, "users/"+userID+"/budget"), nil, &out); err != nil {
		return UserBudget{}, err
	}
	cfg, status := fromWireBudgetFields(out.wireBudgetFields)
	cfg.LimitType = limitTypeFromWire(out.LimitType)
	return UserBudget{
		OrganizationID:         out.OrganizationID,
		UserID:                 out.UserID,
		BudgetConfig:           cfg,
		Status:                 status,
		ResolvedBudgetLimitUSD: out.ResolvedBudgetLimitUSD,
		ResolvedBudgetType:     userResolvedTypeFromWire(out.ResolvedBudgetType),
	}, nil
}

// DeleteUserBudget removes the budget for one user.
func (c *Client) DeleteUserBudget(ctx context.Context, organizationID, userID string) error {
	return c.doJSON(ctx, http.MethodDelete, c.budgetPath(organizationID, "users/"+userID+"/budget"), nil, nil)
}

// UpdateTeamBudget upserts the budget for one team.
func (c *Client) UpdateTeamBudget(ctx context.Context, organizationID, teamID string, config BudgetConfig) (TeamBudget, error) {
	var out wireTeamBudget
	if err := c.doJSON(ctx, http.MethodPatch, c.budgetPath(organizationID, "teams/"+teamID+"/budget"), toWireBudgetConfig(config), &out); err != nil {
		return TeamBudget{}, err
	}
	cfg, status := fromWireBudgetFields(out.wireBudgetFields)
	return TeamBudget{
		OrganizationID: out.OrganizationID,
		TeamID:         out.TeamID,
		BudgetConfig: BudgetConfig{
			BudgetLimitUSD:  cfg.BudgetLimitUSD,
			BudgetType:      budgetTypeFromWire(out.BudgetType),
			ProviderBudgets: cfg.ProviderBudgets,
		},
		Status: status,
	}, nil
}

// GetTeamBudget fetches the budget for one team.
func (c *Client) GetTeamBudget(ctx context.Context, organizationID, teamID string) (TeamBudget, error) {
	var out wireTeamBudget
	if err := c.doJSON(ctx, http.MethodGet, c.budgetPath(organizationID, "teams/"+teamID+"/budget"), nil, &out); err != nil {
		return TeamBudget{}, err
	}
	cfg, status := fromWireBudgetFields(out.wireBudgetFields)
	return TeamBudget{
		OrganizationID: out.OrganizationID,
		TeamID:         out.TeamID,
		BudgetConfig: BudgetConfig{
			BudgetLimitUSD:  cfg.BudgetLimitUSD,
			BudgetType:      budgetTypeFromWire(out.BudgetType),
			ProviderBudgets: cfg.ProviderBudgets,
		},
		Status: status,
	}, nil
}

// DeleteTeamBudget removes the budget for one team.
func (c *Client) DeleteTeamBudget(ctx context.Context, organizationID, teamID string) error {
	return c.doJSON(ctx, http.MethodDelete, c.budgetPath(organizationID, "teams/"+teamID+"/budget"), nil, nil)
}

// UpdateOrganizationBudget upserts one organization budget (per type).
func (c *Client) UpdateOrganizationBudget(ctx context.Context, organizationID string, config BudgetConfig) (OrganizationBudget, error) {
	var out wireOrganizationBudget
	if err := c.doJSON(ctx, http.MethodPatch, c.budgetPath(organizationID, "budget"), toWireBudgetConfig(config), &out); err != nil {
		return OrganizationBudget{}, err
	}
	cfg, status := fromWireBudgetFields(out.wireBudgetFields)
	return OrganizationBudget{
		OrganizationID: out.OrganizationID,
		BudgetConfig: BudgetConfig{
			BudgetLimitUSD:  cfg.BudgetLimitUSD,
			BudgetType:      budgetTypeFromWire(out.BudgetType),
			ProviderBudgets: cfg.ProviderBudgets,
		},
		Status: status,
	}, nil
}

// GetOrganizationBudget fetches one organization budget by type.
func (c *Client) GetOrganizationBudget(ctx context.Context, organizationID string, budgetType BudgetType) (OrganizationBudget, error) {
	query := url.Values{"budgetType": []string{budgetTypeToWire(budgetType)}}
	var out wireOrganizationBudget
	path := c.budgetPath(organizationID, "budget") + "?" + query.Encode()
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return OrganizationBudget{}, err
	}
	cfg, status := fromWireBudgetFields(out.wireBudgetFields)
	return OrganizationBudget{
		OrganizationID: out.OrganizationID,
		BudgetConfig: BudgetConfig{
			BudgetLimitUSD:  cfg.BudgetLimitUSD,
			BudgetType:      budgetTypeFromWire(out.BudgetType),
			ProviderBudgets: cfg.ProviderBudgets,
		},
		Status: status,
	}, nil
}

// DeleteOrganizationBudget removes one organization budget by type.
func (c *Client) DeleteOrganizationBudget(ctx context.Context, organizationID string, budgetType BudgetType) error {
	query := url.Values{"budgetType": []string{budgetTypeToWire(budgetType)}}
	path := c.budgetPath(organizationID, "budget") + "?" + query.Encode()
	return c.doJSON(ctx, http.MethodDelete, path, nil, nil)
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

// doJSON issues an HTTP request and decodes a JSON response. It uses the
// write client for mutating verbs (no retry) and the read client for GET
// (with retry), matching the existing client's method-aware behaviour.
func (c *Client) doJSON(ctx context.Context, method, path string, body interface{}, out interface{}) error {
	fullURL := strings.TrimRight(c.baseURL, "/") + path
	return c.doRequest(ctx, method, fullURL, body, out)
}

// doRequest sends the raw HTTP request. Mutating verbs go through the
// non-retrying write client; GETs go through the retrying read client.
func (c *Client) doRequest(ctx context.Context, method, url string, body interface{}, out interface{}) error {
	var reqBody []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encoding request body: %w", err)
		}
		reqBody = b
	}

	client := c.http
	if method != http.MethodGet && method != http.MethodHead {
		client = c.writeHTTP
	}

	req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("building request: %w", err)
	}
	// Register tflog masks so the API key never appears in debug logs:
	// value masking (render-agnostic) + header-key masking (targeted).
	ctx = tflog.MaskAllFieldValuesStrings(ctx, c.apiKey)
	ctx = tflog.MaskFieldValuesWithFieldKeys(ctx, "X-API-Key", "Authorization")
	req = req.WithContext(ctx)
	tflog.Debug(ctx, "budget API request", map[string]interface{}{
		"method": method,
		"url":    url,
	})
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-API-Key", c.apiKey)
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return budgetErrorFromResponse(url, resp.StatusCode, resp.Body)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func budgetErrorFromResponse(path string, status int, body io.Reader) error {
	msg := readBounded(body, 64*1024)
	if msg == "" {
		msg = http.StatusText(status)
	}
	return &BudgetError{Endpoint: path, StatusCode: status, Message: msg}
}

func readBounded(r io.Reader, n int64) string {
	b, _ := io.ReadAll(io.LimitReader(r, n))
	return strings.TrimSpace(string(b))
}

// BudgetError is a typed budget API error.
type BudgetError struct {
	Endpoint   string
	StatusCode int
	Message    string
}

func (e *BudgetError) Error() string {
	if e.Endpoint != "" && e.StatusCode != 0 {
		return fmt.Sprintf("budget API error at %s (HTTP %d): %s", e.Endpoint, e.StatusCode, e.Message)
	}
	return e.Message
}

// IsBudgetNotFound reports whether err is a 404 from the budget API.
func IsBudgetNotFound(err error) bool {
	var berr *BudgetError
	if errors.As(err, &berr) {
		return berr.StatusCode == http.StatusNotFound
	}
	return false
}
