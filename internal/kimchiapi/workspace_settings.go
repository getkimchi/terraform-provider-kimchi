package kimchiapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

func (c *Client) GetWorkspaceSettings(ctx context.Context, organizationID string) (*WorkspaceSettings, error) {
	if err := ValidateID("organization id", organizationID); err != nil {
		return nil, err
	}

	resp, err := c.retryGET(ctx, func() (*http.Response, error) {
		return c.api.WorkspaceSettingsAPIGetWorkspaceSettings(ctx, organizationID)
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	parsed, err := ParseWorkspaceSettingsAPIGetWorkspaceSettingsResponse(resp)
	if err != nil {
		return nil, fmt.Errorf("parse get workspace settings response: %w", err)
	}
	if parsed.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(parsed.StatusCode(), parsed.Body)
	}
	if parsed.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty workspace settings get response")
	}
	return parsed.JSON200, nil
}

func (c *Client) UpdateWorkspaceSettings(ctx context.Context, organizationID string, settings WorkspaceSettings) (*WorkspaceSettings, error) {
	if err := ValidateID("organization id", organizationID); err != nil {
		return nil, err
	}

	resp, err := c.writeAPI.WorkspaceSettingsAPIUpdateWorkspaceSettingsWithResponse(ctx, organizationID, settings)
	if err != nil {
		return nil, &TransportError{Method: http.MethodPut, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty workspace settings update response")
	}
	return resp.JSON200, nil
}
