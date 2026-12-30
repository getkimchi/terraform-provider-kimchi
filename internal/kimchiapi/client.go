package kimchiapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi/orgapi"
)

const (
	requestTimeout          = 30 * time.Second
	maxAttempts             = 4
	maxResponseBodySize     = 10 << 20
	maxServerTextSize       = 2 << 10
	maxOrganizationsInError = 10
)

// Client wraps the generated API client with authentication, retries and
// organization lookup. Only GET requests are retried.
type Client struct {
	baseURL   string
	apiKey    string
	userAgent string

	http        *http.Client
	writeHTTP   *http.Client
	api         *ClientWithResponses
	writeAPI    *ClientWithResponses
	orgAPI      *orgapi.ClientWithResponses
	writeOrgAPI *orgapi.ClientWithResponses

	retryBaseDelay time.Duration
}

func New(baseURL, apiKey, version string) (*Client, error) {
	baseURL = strings.TrimRight(baseURL, "/")

	c := &Client{
		baseURL:   baseURL,
		apiKey:    apiKey,
		userAgent: "terraform-provider-kimchi/" + version,
		http: &http.Client{
			Timeout:   requestTimeout,
			Transport: responsePolicyTransport{base: http.DefaultTransport},
		},
		retryBaseDelay: 200 * time.Millisecond,
	}
	c.writeHTTP = &http.Client{
		Timeout:   workspaceRequestTimeout,
		Transport: c.http.Transport,
	}

	var err error
	c.api, err = newGeneratedClient(baseURL, c.http, c.setHeaders)
	if err != nil {
		return nil, fmt.Errorf("create API client: %w", err)
	}
	c.writeAPI, err = newGeneratedClient(baseURL, c.writeHTTP, c.setHeaders)
	if err != nil {
		return nil, fmt.Errorf("create workspace write API client: %w", err)
	}
	c.orgAPI, err = orgapi.NewClientWithResponses(baseURL,
		orgapi.WithHTTPClient(c.http),
		orgapi.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			c.setHeaders(req)
			return nil
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("create organization API client: %w", err)
	}
	c.writeOrgAPI, err = orgapi.NewClientWithResponses(baseURL,
		orgapi.WithHTTPClient(c.writeHTTP),
		orgapi.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			c.setHeaders(req)
			return nil
		}),
	)
	if err != nil {
		return nil, fmt.Errorf("create organization write API client: %w", err)
	}

	return c, nil
}

func newGeneratedClient(baseURL string, httpClient *http.Client, setHeaders func(*http.Request)) (*ClientWithResponses, error) {
	return NewClientWithResponses(baseURL,
		WithHTTPClient(httpClient),
		WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
			setHeaders(req)
			return nil
		}),
	)
}

func (c *Client) setHeaders(req *http.Request) {
	req.Header.Set("X-API-Key", c.apiKey)
	req.Header.Set("User-Agent", c.userAgent)
	req.Header.Set("Accept", "application/json")
}

// Organization is the subset of the organization document the provider needs.
type Organization struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ListOrganizations returns the organizations accessible with the
// configured API key. The result is ordered by ID.
func (c *Client) ListOrganizations(ctx context.Context) ([]Organization, error) {
	var payload struct {
		Organizations []Organization `json:"organizations"`
	}
	if err := c.getJSON(ctx, c.baseURL+"/v1/organizations", &payload); err != nil {
		return nil, err
	}

	sorted := make([]Organization, len(payload.Organizations))
	copy(sorted, payload.Organizations)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].ID < sorted[j].ID })
	return sorted, nil
}

// ResolveOrganization returns configured when non-empty. Otherwise it asks
// the API which organizations the key can see and requires exactly one answer.
// When the key sees none or several, it returns an OrganizationSelectionError
// whose text explains what to set.
func (c *Client) ResolveOrganization(ctx context.Context, configured string) (string, error) {
	if configured != "" {
		if err := ValidateID("organization id", configured); err != nil {
			return "", err
		}
		return configured, nil
	}

	organizations, err := c.ListOrganizations(ctx)
	if err != nil {
		return "", err
	}

	for _, organization := range organizations {
		if err := ValidateID("organization id", organization.ID); err != nil {
			return "", err
		}
	}

	switch len(organizations) {
	case 0:
		return "", &OrganizationSelectionError{Detail: "the API key is not associated with any organization; set organization_id in the provider configuration or KIMCHI_ORGANIZATION_ID"}
	case 1:
		return organizations[0].ID, nil
	default:
		sort.Slice(organizations, func(i, j int) bool {
			if organizations[i].Name == organizations[j].Name {
				return organizations[i].ID < organizations[j].ID
			}
			return organizations[i].Name < organizations[j].Name
		})
		listed := min(len(organizations), maxOrganizationsInError)
		parts := make([]string, 0, listed)
		for _, org := range organizations[:listed] {
			if org.Name == "" {
				parts = append(parts, org.ID)
			} else {
				parts = append(parts, fmt.Sprintf("%s (id %s)", org.Name, org.ID))
			}
		}
		detail := "the API key can access multiple organizations; set organization_id in the provider configuration or KIMCHI_ORGANIZATION_ID to choose one:\n" + strings.Join(parts, "\n")
		if len(organizations) > listed {
			detail += fmt.Sprintf("\nand %d more", len(organizations)-listed)
		}
		return "", &OrganizationSelectionError{Detail: detail}
	}
}

// OrganizationSelectionError reports that the API key does not resolve to a
// single organization without an explicit choice: it sees none, or it sees
// several and none was chosen. Callers that can work without an organization
// use the text to explain the situation to the user.
type OrganizationSelectionError struct {
	Detail string
}

func (e *OrganizationSelectionError) Error() string { return e.Detail }

func (c *Client) CreateWorkspaceTemplate(ctx context.Context, organizationID string, template WorkspaceTemplate) (*WorkspaceTemplate, error) {
	if err := ValidateID("organization id", organizationID); err != nil {
		return nil, err
	}

	resp, err := c.writeAPI.WorkspaceTemplatesAPICreateWorkspaceTemplateWithResponse(ctx, organizationID, template)
	if err != nil {
		return nil, &TransportError{Method: http.MethodPost, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty create response")
	}
	return resp.JSON200, nil
}

func (c *Client) GetWorkspaceTemplate(ctx context.Context, organizationID, id string) (*WorkspaceTemplate, error) {
	if err := validateTemplatePath(organizationID, id); err != nil {
		return nil, err
	}

	resp, err := c.retryGET(ctx, func() (*http.Response, error) {
		return c.api.WorkspaceTemplatesAPIGetWorkspaceTemplate(ctx, organizationID, id)
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	parsed, err := ParseWorkspaceTemplatesAPIGetWorkspaceTemplateResponse(resp)
	if err != nil {
		return nil, fmt.Errorf("parse get workspace template response: %w", err)
	}
	if parsed.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(parsed.StatusCode(), parsed.Body)
	}
	if parsed.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty get response")
	}
	return parsed.JSON200, nil
}

func (c *Client) UpdateWorkspaceTemplate(ctx context.Context, organizationID, id string, template WorkspaceTemplate) (*WorkspaceTemplate, error) {
	if err := validateTemplatePath(organizationID, id); err != nil {
		return nil, err
	}

	resp, err := c.writeAPI.WorkspaceTemplatesAPIUpdateWorkspaceTemplateWithResponse(ctx, organizationID, id, template)
	if err != nil {
		return nil, &TransportError{Method: http.MethodPatch, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty update response")
	}
	return resp.JSON200, nil
}

func (c *Client) DeleteWorkspaceTemplate(ctx context.Context, organizationID, id string) error {
	if err := validateTemplatePath(organizationID, id); err != nil {
		return err
	}

	// Use the raw request instead of the generated response parser: the API
	// documents an empty body for delete, which the generated parser would try
	// to decode as JSON whenever a Content-Type header is present.
	resp, err := c.api.WorkspaceTemplatesAPIDeleteWorkspaceTemplate(ctx, organizationID, id)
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

func (c *Client) getJSON(ctx context.Context, url string, out any) error {
	resp, err := c.retryGET(ctx, func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, fmt.Errorf("build request: %w", err)
		}
		c.setHeaders(req)

		resp, err := c.http.Do(req)
		if err != nil {
			return nil, &TransportError{Method: http.MethodGet, URL: url, Err: err}
		}
		return resp, nil
	})
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return &TransportError{Method: http.MethodGet, URL: url, Err: err}
	}
	if resp.StatusCode >= http.StatusMultipleChoices {
		return c.apiError(resp.StatusCode, body)
	}
	if out == nil || len(body) == 0 {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode response from %s: %w", url, err)
	}
	return nil
}

func (c *Client) retryGET(ctx context.Context, op func() (*http.Response, error)) (*http.Response, error) {
	var lastErr error

	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			if err := sleepContext(ctx, c.backoff(attempt)); err != nil {
				return nil, err
			}
		}

		resp, err := op()
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var policyErr *responsePolicyError
			if errors.As(err, &policyErr) {
				return nil, err
			}
			lastErr = err
			continue
		}

		if !retryableStatus(resp.StatusCode) {
			return resp, nil
		}

		lastErr = &APIError{
			StatusCode: resp.StatusCode,
			Message:    http.StatusText(resp.StatusCode),
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		_ = resp.Body.Close()
	}

	return nil, lastErr
}

func (c *Client) backoff(attempt int) time.Duration {
	d := c.retryBaseDelay * time.Duration(1<<(attempt-1))
	if d > 2*time.Second {
		d = 2 * time.Second
	}
	return d
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func retryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

// responsePolicyTransport rejects redirects so the API key is never sent to
// another address, and limits the size of API responses.
type responsePolicyTransport struct {
	base http.RoundTripper
}

func (t responsePolicyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.Body == nil {
		resp.Body = http.NoBody
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		_ = resp.Body.Close()
		return nil, &responsePolicyError{err: redirectError(resp.StatusCode)}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodySize+1))
	_ = resp.Body.Close()
	if err != nil {
		return nil, err
	}
	if len(body) > maxResponseBodySize {
		return nil, &responsePolicyError{err: errors.New("the Kimchi API response is larger than the 10 MiB limit")}
	}

	resp.Body = io.NopCloser(bytes.NewReader(body))
	resp.ContentLength = int64(len(body))
	return resp, nil
}

// responsePolicyError prevents GET retries for a response the client must
// reject regardless of which generated method receives it.
type responsePolicyError struct {
	err error
}

func (e *responsePolicyError) Error() string { return e.err.Error() }
func (e *responsePolicyError) Unwrap() error { return e.err }

// ValidateID rejects values that could produce an invalid or unintended API path.
func ValidateID(kind, id string) error {
	if id == "" {
		return fmt.Errorf("%s must be non-empty and contain only letters, digits, '-' and '_'", kind)
	}
	for i := 0; i < len(id); i++ {
		char := id[i]
		if (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
			(char >= '0' && char <= '9') || char == '-' || char == '_' {
			continue
		}
		return fmt.Errorf("%s must be non-empty and contain only letters, digits, '-' and '_'", kind)
	}
	return nil
}

func validateTemplatePath(organizationID, id string) error {
	if err := ValidateID("organization id", organizationID); err != nil {
		return err
	}
	return ValidateID("template id", id)
}

func redirectError(status int) error {
	return fmt.Errorf("the Kimchi API answered with a redirect (status %d); api_url may be wrong", status)
}

func (c *Client) apiError(status int, body []byte) error {
	apiErr := &APIError{StatusCode: status}

	if strings.HasPrefix(strings.TrimSpace(string(body)), "<") {
		// Proxy and load-balancer HTML pages are not useful API diagnostics.
		apiErr.Message = http.StatusText(status)
	} else {
		// The API puts message and fieldViolations at the top level, not in the documented nested error.
		var payload struct {
			Message         string           `json:"message"`
			FieldViolations []FieldViolation `json:"fieldViolations"`
		}
		if err := json.Unmarshal(body, &payload); err == nil {
			apiErr.Message = payload.Message
			apiErr.FieldViolations = payload.FieldViolations
		} else {
			apiErr.Message = strings.TrimSpace(string(body))
		}
	}

	if apiErr.Message == "" {
		apiErr.Message = http.StatusText(status)
	}
	if c.apiKey != "" {
		apiErr.Message = strings.ReplaceAll(apiErr.Message, c.apiKey, "[redacted]")
		for i := range apiErr.FieldViolations {
			apiErr.FieldViolations[i].Field = strings.ReplaceAll(apiErr.FieldViolations[i].Field, c.apiKey, "[redacted]")
			apiErr.FieldViolations[i].Description = strings.ReplaceAll(apiErr.FieldViolations[i].Description, c.apiKey, "[redacted]")
		}
	}
	apiErr.Message = limitServerText(apiErr.Message)
	for i := range apiErr.FieldViolations {
		apiErr.FieldViolations[i].Field = limitServerText(apiErr.FieldViolations[i].Field)
		apiErr.FieldViolations[i].Description = limitServerText(apiErr.FieldViolations[i].Description)
	}

	return apiErr
}

func limitServerText(value string) string {
	if len(value) <= maxServerTextSize {
		return value
	}
	value = value[:maxServerTextSize]
	for !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

// APIError is the error document returned by the Kimchi API.
type APIError struct {
	StatusCode      int
	Message         string
	FieldViolations []FieldViolation
}

func (e *APIError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "kimchi API error (status %d): %s", e.StatusCode, e.Message)
	for _, v := range e.FieldViolations {
		if v.Field != "" {
			fmt.Fprintf(&b, "; field %q: %s", v.Field, v.Description)
		} else {
			fmt.Fprintf(&b, "; %s", v.Description)
		}
	}
	return b.String()
}

// FieldViolation is one field-level validation failure.
type FieldViolation struct {
	Field       string `json:"field"`
	Description string `json:"description"`
}

// TransportError reports a failure to reach the API. It never contains
// request headers, so the API key cannot leak through it.
type TransportError struct {
	Method string
	URL    string
	Err    error
}

func (e *TransportError) Error() string {
	return fmt.Sprintf("kimchi API %s %s failed: %v", e.Method, e.URL, e.Err)
}

func (e *TransportError) Unwrap() error {
	return e.Err
}
