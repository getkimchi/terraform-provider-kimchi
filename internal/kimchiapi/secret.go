package kimchiapi

import (
	"context"
	"errors"
	"io"
	"net/http"
)

func validateSecretPath(organizationID, id string) error {
	if err := ValidateID("organization id", organizationID); err != nil {
		return err
	}
	return ValidateID("secret id", id)
}

func (c *Client) CreateSecret(ctx context.Context, organizationID string, secret Secret) (*Secret, error) {
	if err := ValidateID("organization id", organizationID); err != nil {
		return nil, err
	}

	resp, err := c.writeAPI.SecretsAPICreateSecretWithResponse(ctx, organizationID, secret)
	if err != nil {
		return nil, &TransportError{Method: http.MethodPost, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty secret create response")
	}
	return resp.JSON200, nil
}

func (c *Client) GetSecret(ctx context.Context, organizationID, id string) (*Secret, error) {
	if err := validateSecretPath(organizationID, id); err != nil {
		return nil, err
	}

	resp, err := c.retryGET(ctx, func() (*http.Response, error) {
		return c.api.SecretsAPIGetSecret(ctx, organizationID, id)
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	parsed, err := ParseSecretsAPIGetSecretResponse(resp)
	if err != nil {
		return nil, err
	}
	if parsed.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(parsed.StatusCode(), parsed.Body)
	}
	if parsed.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty secret get response")
	}
	return parsed.JSON200, nil
}

func (c *Client) UpdateSecret(ctx context.Context, organizationID, id string, secret Secret) (*Secret, error) {
	if err := validateSecretPath(organizationID, id); err != nil {
		return nil, err
	}

	resp, err := c.writeAPI.SecretsAPIUpdateSecretWithResponse(ctx, organizationID, id, secret)
	if err != nil {
		return nil, &TransportError{Method: http.MethodPut, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty secret update response")
	}
	return resp.JSON200, nil
}

func (c *Client) SetSecretMappings(ctx context.Context, organizationID, id string, request SetSecretMappingsRequest) (*Secret, error) {
	if err := validateSecretPath(organizationID, id); err != nil {
		return nil, err
	}

	resp, err := c.writeAPI.SecretsAPISetSecretMappingsWithResponse(ctx, organizationID, id, request)
	if err != nil {
		return nil, &TransportError{Method: http.MethodPut, URL: c.baseURL, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil {
		return nil, errors.New("kimchi API returned an empty secret mappings response")
	}
	return resp.JSON200, nil
}

func (c *Client) DeleteSecret(ctx context.Context, organizationID, id string) error {
	if err := validateSecretPath(organizationID, id); err != nil {
		return err
	}

	resp, err := c.writeAPI.SecretsAPIDeleteSecret(ctx, organizationID, id)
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
