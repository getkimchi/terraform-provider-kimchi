package kimchiapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

const workspaceRequestTimeout = 2 * time.Minute

func validateWorkspacePath(organizationID, id string) error {
	if err := ValidateID("organization id", organizationID); err != nil {
		return err
	}
	return ValidateID("workspace id", id)
}

func (c *Client) CreateWorkspace(ctx context.Context, organizationID string, workspace Workspace) (*Workspace, error) {
	if err := ValidateID("organization id", organizationID); err != nil {
		return nil, err
	}

	resp, err := c.writeAPI.WorkspacesAPICreateWorkspaceWithResponse(ctx, organizationID, workspace)
	if err != nil {
		return nil, &TransportError{Method: http.MethodPost, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty workspace create response")
	}
	return resp.JSON200, nil
}

func (c *Client) GetWorkspace(ctx context.Context, organizationID, id string) (*Workspace, error) {
	if err := validateWorkspacePath(organizationID, id); err != nil {
		return nil, err
	}

	resp, err := c.retryGET(ctx, func() (*http.Response, error) {
		return c.api.WorkspacesAPIGetWorkspace(ctx, organizationID, id)
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	parsed, err := ParseWorkspacesAPIGetWorkspaceResponse(resp)
	if err != nil {
		return nil, fmt.Errorf("parse get workspace response: %w", err)
	}
	if parsed.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(parsed.StatusCode(), parsed.Body)
	}
	if parsed.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty workspace get response")
	}
	return parsed.JSON200, nil
}

func (c *Client) RenameWorkspace(ctx context.Context, organizationID, id, name string) (*Workspace, error) {
	if err := validateWorkspacePath(organizationID, id); err != nil {
		return nil, err
	}

	resp, err := c.writeAPI.WorkspacesAPIUpsertWorkspaceWithResponse(ctx, organizationID, id, Workspace{Description: &name})
	if err != nil {
		return nil, &TransportError{Method: http.MethodPut, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty workspace rename response")
	}
	return resp.JSON200, nil
}

func (c *Client) UpdateWorkspace(ctx context.Context, organizationID, id string, update UpdateWorkspaceRequest) (*Workspace, error) {
	if err := validateWorkspacePath(organizationID, id); err != nil {
		return nil, err
	}

	resp, err := c.writeAPI.WorkspacesAPIUpdateWorkspaceWithResponse(ctx, organizationID, id, update)
	if err != nil {
		return nil, &TransportError{Method: http.MethodPatch, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty workspace update response")
	}
	return resp.JSON200, nil
}

func (c *Client) DeleteWorkspace(ctx context.Context, organizationID, id string, permanent bool) error {
	if err := validateWorkspacePath(organizationID, id); err != nil {
		return err
	}

	params := &WorkspacesAPIDeleteWorkspaceParams{}
	if permanent {
		option := IMMEDIATEDELETE
		params.DeleteOption = &option
	}

	// The API may answer delete with an empty body, so do not use the JSON
	// response wrapper for this operation.
	resp, err := c.writeAPI.WorkspacesAPIDeleteWorkspace(ctx, organizationID, id, params)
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
