package kimchiapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi/orgapi"
)

const memberPageSize = "100"

func memberEditor(organizationID string) orgapi.RequestEditorFn {
	return func(_ context.Context, req *http.Request) error {
		req.Header.Set("X-CastAi-Organization-Id", organizationID)
		return nil
	}
}

func (c *Client) ReadMemberDirectory(ctx context.Context, organizationID string) (*MemberDirectory, error) {
	return c.readMemberDirectory(ctx, organizationID, &MemberDirectory{}, true)
}

// RefreshMemberDirectory rereads only data that member writes can change.
func (c *Client) RefreshMemberDirectory(ctx context.Context, organizationID string, previous *MemberDirectory) (*MemberDirectory, error) {
	if previous == nil || previous.MeID == "" || previous.Roles == nil {
		return c.ReadMemberDirectory(ctx, organizationID)
	}
	directory := &MemberDirectory{MeID: previous.MeID, Roles: previous.Roles}
	return c.readMemberDirectory(ctx, organizationID, directory, false)
}

func (c *Client) readMemberDirectory(ctx context.Context, organizationID string, directory *MemberDirectory, includeStatic bool) (*MemberDirectory, error) {
	if err := ValidateID("organization id", organizationID); err != nil {
		return nil, err
	}
	errs := make([]error, 5)
	var wg sync.WaitGroup
	run := func(index int, read func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[index] = read()
		}()
	}
	if includeStatic {
		run(0, func() error {
			var err error
			directory.MeID, err = c.currentMemberID(ctx, organizationID)
			return err
		})
		run(2, func() error {
			var err error
			directory.Roles, err = c.ListOrganizationRoles(ctx, organizationID)
			return err
		})
	}
	run(1, func() error {
		var err error
		directory.Users, err = c.ListOrganizationUsers(ctx, organizationID)
		return err
	})
	run(3, func() error {
		var err error
		directory.Invitations, err = c.ListInvitations(ctx, organizationID)
		return err
	})
	run(4, func() error {
		var err error
		directory.Bindings, err = c.ListRoleBindings(ctx, organizationID)
		return err
	})
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err
		}
	}
	return directory, nil
}

func (c *Client) currentMemberID(ctx context.Context, organizationID string) (string, error) {
	resp, err := c.retryGET(ctx, func() (*http.Response, error) {
		return c.orgAPI.UsersAPICurrentUserProfile(ctx, memberEditor(organizationID))
	})
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	parsed, err := orgapi.ParseUsersAPICurrentUserProfileResponse(resp)
	if err != nil {
		return "", fmt.Errorf("parse current user response: %w", err)
	}
	if parsed.StatusCode() >= http.StatusMultipleChoices {
		return "", c.apiError(parsed.StatusCode(), parsed.Body)
	}
	if parsed.JSON200 == nil || parsed.JSON200.Id == nil || *parsed.JSON200.Id == "" {
		return "", errors.New("the current user response did not contain an id")
	}
	return *parsed.JSON200.Id, nil
}

func (c *Client) ListOrganizationUsers(ctx context.Context, organizationID string) ([]MemberUser, error) {
	if err := ValidateID("organization id", organizationID); err != nil {
		return nil, err
	}
	resp, err := c.retryGET(ctx, func() (*http.Response, error) {
		return c.orgAPI.UsersAPIListOrganizationUsers(ctx, organizationID, &orgapi.UsersAPIListOrganizationUsersParams{}, memberEditor(organizationID))
	})
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	parsed, err := orgapi.ParseUsersAPIListOrganizationUsersResponse(resp)
	if err != nil {
		return nil, fmt.Errorf("parse organization users response: %w", err)
	}
	if parsed.StatusCode() >= http.StatusMultipleChoices {
		return nil, c.apiError(parsed.StatusCode(), parsed.Body)
	}
	if parsed.JSON200 == nil {
		return nil, errors.New("the list organization users response was empty")
	}
	users := make([]MemberUser, 0)
	if parsed.JSON200.Users != nil {
		for _, membership := range *parsed.JSON200.Users {
			if membership.User.Id == nil {
				return nil, errors.New("an organization user did not contain an id")
			}
			users = append(users, MemberUser{ID: *membership.User.Id, Name: membership.User.Name, Email: membership.User.Email})
		}
	}
	return users, nil
}

func (c *Client) ListOrganizationRoles(ctx context.Context, organizationID string) ([]OrganizationRole, error) {
	if err := ValidateID("organization id", organizationID); err != nil {
		return nil, err
	}
	var roles []OrganizationRole
	cursor := ""
	for {
		params := orgapi.RbacServiceAPIListRolesParams{PageLimit: stringPointer(memberPageSize)}
		if cursor != "" {
			params.PageCursor = &cursor
		}
		resp, err := c.retryGET(ctx, func() (*http.Response, error) {
			return c.orgAPI.RbacServiceAPIListRoles(ctx, organizationID, &params, memberEditor(organizationID))
		})
		if err != nil {
			return nil, err
		}
		parsed, parseErr := orgapi.ParseRbacServiceAPIListRolesResponse(resp)
		_ = resp.Body.Close()
		if parseErr != nil {
			return nil, fmt.Errorf("parse organization roles response: %w", parseErr)
		}
		if parsed.StatusCode() >= http.StatusMultipleChoices {
			return nil, c.apiError(parsed.StatusCode(), parsed.Body)
		}
		if parsed.JSON200 == nil {
			return nil, errors.New("the list organization roles response was empty")
		}
		if parsed.JSON200.Roles != nil {
			for _, role := range *parsed.JSON200.Roles {
				if role.Id == nil || role.Name == nil {
					return nil, errors.New("an organization role did not contain an id and name")
				}
				roles = append(roles, OrganizationRole{ID: *role.Id, Name: *role.Name, Default: role.Default != nil && *role.Default})
			}
		}
		if parsed.JSON200.NextPage == nil || parsed.JSON200.NextPage.Cursor == nil || *parsed.JSON200.NextPage.Cursor == "" || *parsed.JSON200.NextPage.Cursor == cursor {
			return roles, nil
		}
		cursor = *parsed.JSON200.NextPage.Cursor
	}
}

func (c *Client) ListInvitations(ctx context.Context, organizationID string) ([]MemberInvitation, error) {
	var invitations []MemberInvitation
	cursor := ""
	for {
		params := orgapi.UsersAPIListInvitationsParams{PageLimit: stringPointer(memberPageSize)}
		if cursor != "" {
			params.PageCursor = &cursor
		}
		resp, err := c.retryGET(ctx, func() (*http.Response, error) {
			return c.orgAPI.UsersAPIListInvitations(ctx, &params, memberEditor(organizationID))
		})
		if err != nil {
			return nil, err
		}
		parsed, parseErr := orgapi.ParseUsersAPIListInvitationsResponse(resp)
		_ = resp.Body.Close()
		if parseErr != nil {
			return nil, fmt.Errorf("parse invitations response: %w", parseErr)
		}
		if parsed.StatusCode() >= http.StatusMultipleChoices {
			return nil, c.apiError(parsed.StatusCode(), parsed.Body)
		}
		if parsed.JSON200 == nil {
			return nil, errors.New("the list invitations response was empty")
		}
		for _, invitation := range parsed.JSON200.Invitations {
			converted, err := convertInvitation(invitation)
			if err != nil {
				return nil, err
			}
			invitations = append(invitations, converted)
		}
		next := parsed.JSON200.NextCursor
		if next == "" || next == cursor {
			return invitations, nil
		}
		cursor = next
	}
}

func convertInvitation(value orgapi.CastaiUsersV1beta1PendingInvitation) (MemberInvitation, error) {
	if value.Id == nil {
		return MemberInvitation{}, errors.New("an invitation did not contain an id")
	}
	result := MemberInvitation{ID: *value.Id, Email: value.InviteEmail}
	if value.Product != nil {
		result.Product = string(*value.Product)
	}
	if value.RoleBindings != nil {
		for _, binding := range *value.RoleBindings {
			if binding.RoleId == nil {
				return MemberInvitation{}, errors.New("an invitation role binding did not contain a role id")
			}
			converted := InvitationRoleBinding{RoleID: *binding.RoleId}
			if binding.Scopes != nil {
				for _, scope := range *binding.Scopes {
					if scope.Id == nil || scope.Type == nil {
						return MemberInvitation{}, errors.New("an invitation scope did not contain an id and type")
					}
					converted.Scopes = append(converted.Scopes, InvitationRoleScope{ID: *scope.Id, Type: string(*scope.Type)})
				}
			}
			result.Bindings = append(result.Bindings, converted)
		}
	}
	return result, nil
}

func (c *Client) ListRoleBindings(ctx context.Context, organizationID string) ([]RoleBinding, error) {
	if err := ValidateID("organization id", organizationID); err != nil {
		return nil, err
	}
	var bindings []RoleBinding
	cursor := ""
	read := 0
	for {
		params := orgapi.RbacServiceAPIListRoleBindingsParams{PageLimit: stringPointer(memberPageSize)}
		if cursor != "" {
			params.PageCursor = &cursor
		}
		resp, err := c.retryGET(ctx, func() (*http.Response, error) {
			return c.orgAPI.RbacServiceAPIListRoleBindings(ctx, organizationID, &params, memberEditor(organizationID))
		})
		if err != nil {
			return nil, err
		}
		body, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, &TransportError{Method: http.MethodGet, URL: c.baseURL, Err: readErr}
		}
		if resp.StatusCode >= http.StatusMultipleChoices {
			return nil, c.apiError(resp.StatusCode, body)
		}
		page, newlyRead, next, err := decodeRoleBindingPage(body)
		if err != nil {
			return nil, err
		}
		bindings = append(bindings, page...)
		read += newlyRead
		if len(page) == 0 || next == "" || next == cursor {
			return bindings, nil
		}
		cursor = next
		if total, totalErr := roleBindingTotal(body); totalErr == nil && total >= 0 && read >= total {
			return bindings, nil
		}
	}
}

func stringPointer(value string) *string { return &value }

func roleBindingTotal(body []byte) (int, error) {
	var payload struct {
		TotalCount string `json:"totalCount"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || payload.TotalCount == "" {
		return -1, errors.New("totalCount is missing")
	}
	return strconv.Atoi(payload.TotalCount)
}
