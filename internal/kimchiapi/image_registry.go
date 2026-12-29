package kimchiapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
)

func validateImageRegistryPath(organizationID, id string) error {
	if err := ValidateID("organization id", organizationID); err != nil {
		return err
	}
	return ValidateID("image registry id", id)
}

func (c *Client) CreateImageRegistry(ctx context.Context, organizationID string, registry ImageRegistry) (*ImageRegistry, error) {
	if err := ValidateID("organization id", organizationID); err != nil {
		return nil, err
	}

	resp, err := c.writeAPI.ImageRegistriesAPICreateImageRegistryWithResponse(ctx, organizationID, registry)
	if err != nil {
		return nil, &TransportError{Method: http.MethodPost, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty image registry create response")
	}
	return resp.JSON200, nil
}

func (c *Client) GetImageRegistry(ctx context.Context, organizationID, id string) (*ImageRegistry, error) {
	if err := validateImageRegistryPath(organizationID, id); err != nil {
		return nil, err
	}

	resp, err := c.retryGET(ctx, func() (*http.Response, error) {
		return c.api.ImageRegistriesAPIGetImageRegistry(ctx, organizationID, id)
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	parsed, err := ParseImageRegistriesAPIGetImageRegistryResponse(resp)
	if err != nil {
		return nil, fmt.Errorf("parse get image registry response: %w", err)
	}
	if parsed.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(parsed.StatusCode(), parsed.Body)
	}
	if parsed.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty image registry get response")
	}
	return parsed.JSON200, nil
}

func (c *Client) UpdateImageRegistry(ctx context.Context, organizationID, id string, registry ImageRegistry) (*ImageRegistry, error) {
	if err := validateImageRegistryPath(organizationID, id); err != nil {
		return nil, err
	}

	resp, err := c.writeAPI.ImageRegistriesAPIUpdateImageRegistryWithResponse(ctx, organizationID, id, registry)
	if err != nil {
		return nil, &TransportError{Method: http.MethodPatch, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty image registry update response")
	}
	return resp.JSON200, nil
}

func (c *Client) DeleteImageRegistry(ctx context.Context, organizationID, id string) error {
	if err := validateImageRegistryPath(organizationID, id); err != nil {
		return err
	}

	resp, err := c.writeAPI.ImageRegistriesAPIDeleteImageRegistry(ctx, organizationID, id)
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
