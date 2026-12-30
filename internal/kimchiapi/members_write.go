package kimchiapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi/orgapi"
)

const kimchiConsoleOrigin = "https://app.kimchi.dev"

func (c *Client) CreateInvitation(ctx context.Context, organizationID, email, roleID string) (string, error) {
	if err := validateMemberWritePath(organizationID, "role id", roleID); err != nil {
		return "", err
	}
	product := orgapi.CastaiRbacV1beta1ProductTypePRODUCTTYPEKIMCHI
	scopeType := orgapi.CastaiRbacV1beta1ScopeTypeORGANIZATION
	organization := organizationID
	role := roleID
	members := []orgapi.CastaiUsersV1beta1NewMembershipByEmail{{
		UserEmail: email,
		RoleBindings: &[]orgapi.CastaiUsersV1beta1InvitationRoleBinding{{
			RoleId: &role,
			Scopes: &[]orgapi.CastaiUsersV1beta1InvitationRoleBindingScope{{Id: &organization, Type: &scopeType}},
		}},
	}}
	body := orgapi.UsersAPICreateInvitationsJSONRequestBody{Members: &members, Product: &product}
	resp, err := c.writeOrgAPI.UsersAPICreateInvitationsWithResponse(ctx, body,
		memberEditor(organizationID),
		func(_ context.Context, req *http.Request) error {
			req.Header.Set("Origin", kimchiConsoleOrigin)
			return nil
		})
	if err != nil {
		return "", &TransportError{Method: http.MethodPost, URL: c.baseURL + "/v1/invitations", Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return "", c.apiError(resp.StatusCode(), resp.Body)
	}
	if resp.JSON200 == nil || resp.JSON200.InvitationIds == nil || len(*resp.JSON200.InvitationIds) != 1 || (*resp.JSON200.InvitationIds)[0] == "" {
		return "", &TransportError{Method: http.MethodPost, URL: c.baseURL + "/v1/invitations", Err: errors.New("the create invitation response did not contain exactly one invitation id")}
	}
	return (*resp.JSON200.InvitationIds)[0], nil
}

func (c *Client) DeleteInvitation(ctx context.Context, organizationID, invitationID string) error {
	if err := validateMemberWritePath(organizationID, "invitation id", invitationID); err != nil {
		return err
	}
	resp, err := c.writeOrgAPI.UsersAPIDeleteInvitationWithResponse(ctx, invitationID, memberEditor(organizationID))
	if err != nil {
		return &TransportError{Method: http.MethodDelete, URL: c.baseURL + "/v1/invitations", Err: err}
	}
	if resp.StatusCode() == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return c.apiError(resp.StatusCode(), resp.Body)
	}
	return nil
}

func (c *Client) CreateRoleBinding(ctx context.Context, organizationID string, binding NewRoleBinding) error {
	if err := ValidateID("organization id", organizationID); err != nil {
		return err
	}
	body, err := json.Marshal([]NewRoleBinding{binding})
	if err != nil {
		return fmt.Errorf("encode role binding: %w", err)
	}
	resp, err := c.writeOrgAPI.RbacServiceAPICreateRoleBindingsWithBodyWithResponse(
		ctx, organizationID, "application/json", bytes.NewReader(body), memberEditor(organizationID))
	if err != nil {
		return &TransportError{Method: http.MethodPost, URL: c.baseURL + "/v1/organizations/" + organizationID + "/role-bindings", Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return c.apiError(resp.StatusCode(), resp.Body)
	}
	return nil
}

func (c *Client) UpdateRoleBinding(ctx context.Context, organizationID, bindingID string, binding RoleBindingUpdate) error {
	if err := validateMemberWritePath(organizationID, "role binding id", bindingID); err != nil {
		return err
	}
	body, err := json.Marshal(binding)
	if err != nil {
		return fmt.Errorf("encode role binding: %w", err)
	}
	resp, err := c.writeOrgAPI.RbacServiceAPIUpdateRoleBindingWithBodyWithResponse(
		ctx, organizationID, bindingID, "application/json", bytes.NewReader(body), memberEditor(organizationID))
	if err != nil {
		return &TransportError{Method: http.MethodPatch, URL: c.baseURL + "/v1/organizations/" + organizationID + "/role-bindings/" + bindingID, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return c.apiError(resp.StatusCode(), resp.Body)
	}
	return nil
}

func (c *Client) DeleteRoleBinding(ctx context.Context, organizationID, bindingID string) error {
	if err := validateMemberWritePath(organizationID, "role binding id", bindingID); err != nil {
		return err
	}
	resp, err := c.writeOrgAPI.RbacServiceAPIDeleteRoleBindingWithResponse(ctx, organizationID, bindingID, memberEditor(organizationID))
	if err != nil {
		return &TransportError{Method: http.MethodDelete, URL: c.baseURL + "/v1/organizations/" + organizationID + "/role-bindings/" + bindingID, Err: err}
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return c.apiError(resp.StatusCode(), resp.Body)
	}
	return nil
}

func (c *Client) RemoveOrganizationUser(ctx context.Context, organizationID, userID string) error {
	if err := validateMemberWritePath(organizationID, "user id", userID); err != nil {
		return err
	}
	resp, err := c.writeOrgAPI.UsersAPIRemoveUserFromOrganizationWithResponse(
		ctx, organizationID, userID, &orgapi.UsersAPIRemoveUserFromOrganizationParams{}, memberEditor(organizationID))
	if err != nil {
		return &TransportError{Method: http.MethodDelete, URL: c.baseURL + "/v1/organizations/" + organizationID + "/users/" + userID, Err: err}
	}
	if resp.StatusCode() == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode() >= http.StatusMultipleChoices {
		return c.apiError(resp.StatusCode(), resp.Body)
	}
	return nil
}

func validateMemberWritePath(organizationID, kind, id string) error {
	if err := ValidateID("organization id", organizationID); err != nil {
		return err
	}
	return ValidateID(kind, id)
}
