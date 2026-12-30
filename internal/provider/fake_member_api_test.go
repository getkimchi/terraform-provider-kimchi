package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const (
	fakeMemberOwnerID = "user-owner"
	fakeMemberOrgID   = "org1"
)

type fakeMemberOrganization struct {
	users       []kimchiapi.MemberUser
	roles       []kimchiapi.OrganizationRole
	invitations []kimchiapi.MemberInvitation
	bindings    []kimchiapi.RoleBinding
	nextID      int
}

type fakeMemberWriteError struct {
	status int
	drop   bool
	after  bool
}

type fakeMemberOptions struct {
	meID                      string
	forbidWrites              bool
	writeErrors               map[string][]fakeMemberWriteError
	readErrors                map[string][]int
	readErrorsAfterWrite      map[string][]int
	serviceAccount            bool
	ignoreWrites              map[string]bool
	enrichBindingSubjects     bool
	invitationResponse        string
	removeUserKeepsPerson     bool
	nilInvitationIDs          bool
	forceInvitationBadRequest bool
	requestHooks              map[string][]func(*fakeMemberOrganization)
}

func newFakeMemberOrganizations() map[string]*fakeMemberOrganization {
	roles := []kimchiapi.OrganizationRole{
		{ID: "role-owner", Name: "Owner", Default: true},
		{ID: "role-member", Name: "Member", Default: true},
		{ID: "role-viewer", Name: "Viewer", Default: true},
		{ID: "role-kimchi-owner", Name: "Kimchi Owner", Default: true},
		{ID: "role-kimchi-member", Name: "Kimchi Member", Default: true},
		{ID: "role-kimchi-viewer", Name: "Kimchi Viewer", Default: true},
		{ID: "role-analyst", Name: "Analyst", Default: false},
	}
	owner := kimchiapi.MemberUser{ID: fakeMemberOwnerID, Email: "owner@example.com"}
	binding := fakeMemberBinding("binding-owner", fakeMemberOwnerID, "role-kimchi-owner")
	binding.Name = "Initial owner"
	other := &fakeMemberOrganization{roles: append([]kimchiapi.OrganizationRole(nil), roles...)}
	return map[string]*fakeMemberOrganization{
		fakeMemberOrgID: {users: []kimchiapi.MemberUser{owner}, roles: roles, bindings: []kimchiapi.RoleBinding{binding}},
		"org2":          other,
	}
}

func fakeMemberBinding(id, userID, roleID string) kimchiapi.RoleBinding {
	return kimchiapi.RoleBinding{
		ID: id, Name: "Test binding", Description: "Preserve this description", ManagedBy: "terraform-test",
		Definition: kimchiapi.RoleBindingDefinition{
			RoleID:   roleID,
			Subjects: []kimchiapi.RoleSubject{{User: &kimchiapi.UserSubject{ID: userID}}},
			Scopes:   []kimchiapi.RoleScope{{Organization: &kimchiapi.RoleScopeID{ID: fakeMemberOrgID}}},
		},
	}
}

func (f *fakeAPI) serveMemberAPI(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if path != "/v1/me" && path != "/v1/invitations" && !strings.HasPrefix(path, "/v1/invitations/") && !strings.HasPrefix(path, "/v1/organizations/") {
		return false
	}
	var organizationID string
	if strings.HasPrefix(path, "/v1/organizations/") {
		parts := strings.Split(strings.TrimPrefix(path, "/v1/organizations/"), "/")
		if len(parts) < 2 {
			return false
		}
		organizationID = parts[0]
	} else {
		organizationID = r.Header.Get("X-CastAi-Organization-Id")
		if organizationID == "" {
			organizationID = "org2"
		}
	}
	organization := f.members[organizationID]
	if organization == nil {
		fakeMemberHTML(w, http.StatusNotFound)
		return true
	}
	if r.Header.Get("X-CastAi-Organization-Id") != organizationID {
		organization = f.members["org2"]
	}
	f.runMemberRequestHook(fakeMemberRequestOperation(r), organization)
	if r.Method == http.MethodGet && len(f.memberOptions.readErrors[path]) > 0 {
		status := f.memberOptions.readErrors[path][0]
		f.memberOptions.readErrors[path] = f.memberOptions.readErrors[path][1:]
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "injected member read failure"})
		return true
	}
	if path == "/v1/me" && r.Method == http.MethodGet {
		_ = json.NewEncoder(w).Encode(map[string]any{"id": f.memberOptions.meID, "token": "never-print-this-token"})
		return true
	}
	if strings.HasPrefix(path, "/v1/invitations") {
		f.serveFakeInvitations(w, r, organization, path)
		return true
	}
	parts := strings.Split(strings.TrimPrefix(path, "/v1/organizations/"+organizationID+"/"), "/")
	switch parts[0] {
	case "users":
		f.serveFakeUsers(w, r, organization, parts)
	case "roles":
		f.serveFakeRoles(w, r, organization)
	case "role-bindings":
		f.serveFakeRoleBindings(w, r, organization, parts)
	default:
		return false
	}
	return true
}

func (f *fakeAPI) serveFakeUsers(w http.ResponseWriter, r *http.Request, organization *fakeMemberOrganization, parts []string) {
	if len(parts) == 1 && r.Method == http.MethodGet {
		users := make([]map[string]any, 0, len(organization.users))
		for _, user := range organization.users {
			users = append(users, map[string]any{"user": map[string]any{"id": user.ID, "email": user.Email, "name": user.Name}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"users": users})
		return
	}
	if len(parts) == 2 && r.Method == http.MethodDelete {
		if !f.fakeMemberBeforeWrite(w, "removeUser") {
			return
		}
		if f.memberOptions.removeUserKeepsPerson {
			_ = json.NewEncoder(w).Encode(map[string]any{})
			return
		}
		remains := organization.users[:0]
		for _, user := range organization.users {
			if user.ID != parts[1] {
				remains = append(remains, user)
			}
		}
		organization.users = remains
		bindings := organization.bindings[:0]
		for _, binding := range organization.bindings {
			if !bindingHasUser(binding, parts[1]) {
				bindings = append(bindings, binding)
			}
		}
		organization.bindings = bindings
		if !f.fakeMemberAfterWrite(w, "removeUser") {
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})
		return
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
}

func (f *fakeAPI) serveFakeRoles(w http.ResponseWriter, r *http.Request, organization *fakeMemberOrganization) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	start, _ := strconv.Atoi(r.URL.Query().Get("page.cursor"))
	limit := fakeMemberLimit(r)
	end := min(start+limit, len(organization.roles))
	page := organization.roles[start:end]
	next := ""
	if end < len(organization.roles) {
		next = strconv.Itoa(end)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"roles": page, "nextPage": map[string]any{"cursor": next, "limit": "100"}, "totalCount": strconv.Itoa(len(organization.roles))})
}

func fakeMemberLimit(r *http.Request) int {
	limit, _ := strconv.Atoi(r.URL.Query().Get("page.limit"))
	if limit <= 0 {
		return 100
	}
	return limit
}

func fakeMemberPage[T any](items []T, r *http.Request) ([]T, string) {
	start, _ := strconv.Atoi(r.URL.Query().Get("page.cursor"))
	end := min(start+fakeMemberLimit(r), len(items))
	next := strconv.Itoa(end)
	return items[start:end], next
}

func fakeMemberHTML(w http.ResponseWriter, status int) {
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(status)
	_, _ = fmt.Fprint(w, "<html><body>request refused</body></html>")
}

func (f *fakeAPI) fakeMemberBeforeWrite(w http.ResponseWriter, operation string) bool {
	if f.memberOptions.forbidWrites {
		fakeMemberHTML(w, http.StatusForbidden)
		return false
	}
	if f.memberOptions.readErrors == nil {
		f.memberOptions.readErrors = map[string][]int{}
	}
	for path, statuses := range f.memberOptions.readErrorsAfterWrite {
		f.memberOptions.readErrors[path] = append(f.memberOptions.readErrors[path], statuses...)
	}
	clear(f.memberOptions.readErrorsAfterWrite)
	queue := f.memberOptions.writeErrors[operation]
	if len(queue) > 0 && !queue[0].after {
		f.memberOptions.writeErrors[operation] = queue[1:]
		fakeMemberWriteFault(w, queue[0])
		return false
	}
	return true
}

func (f *fakeAPI) fakeMemberAfterWrite(w http.ResponseWriter, operation string) bool {
	queue := f.memberOptions.writeErrors[operation]
	if len(queue) > 0 && queue[0].after {
		f.memberOptions.writeErrors[operation] = queue[1:]
		fakeMemberWriteFault(w, queue[0])
		return false
	}
	return true
}

func fakeMemberWriteFault(w http.ResponseWriter, failure fakeMemberWriteError) {
	if failure.drop {
		connection, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = connection.Close()
			return
		}
	}
	w.WriteHeader(failure.status)
	_ = json.NewEncoder(w).Encode(map[string]any{"message": "injected write failure"})
}

func (f *fakeAPI) setMemberWriteError(operation string, status int, drop, after bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.memberOptions.writeErrors == nil {
		f.memberOptions.writeErrors = map[string][]fakeMemberWriteError{}
	}
	f.memberOptions.writeErrors[operation] = []fakeMemberWriteError{{status: status, drop: drop, after: after}}
}

func (f *fakeAPI) setMemberIdentity(id string, serviceAccount bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.memberOptions.meID = id
	f.memberOptions.serviceAccount = serviceAccount
}

func (f *fakeAPI) memberOrganization() *fakeMemberOrganization {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.members[fakeMemberOrgID]
}

func fakeMemberRequestOperation(r *http.Request) string {
	path := r.URL.Path
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/users"):
		return "readUsers"
	case r.Method == http.MethodPost && path == "/v1/invitations":
		return "createInvitation"
	case r.Method == http.MethodDelete && strings.HasPrefix(path, "/v1/invitations/"):
		return "cancelInvitation"
	case r.Method == http.MethodPost && strings.HasSuffix(path, "/role-bindings"):
		return "createBinding"
	case r.Method == http.MethodPatch && strings.Contains(path, "/role-bindings/"):
		return "updateBinding"
	case r.Method == http.MethodDelete && strings.Contains(path, "/role-bindings/"):
		return "deleteBinding"
	case r.Method == http.MethodDelete && strings.Contains(path, "/users/"):
		return "removeUser"
	default:
		return ""
	}
}

func (f *fakeAPI) runMemberRequestHook(operation string, organization *fakeMemberOrganization) {
	queue := f.memberOptions.requestHooks[operation]
	if len(queue) == 0 {
		return
	}
	f.memberOptions.requestHooks[operation] = queue[1:]
	queue[0](organization)
}

func (f *fakeAPI) addMemberRequestHook(operation string, hook func(*fakeMemberOrganization)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.memberOptions.requestHooks == nil {
		f.memberOptions.requestHooks = map[string][]func(*fakeMemberOrganization){}
	}
	f.memberOptions.requestHooks[operation] = append(f.memberOptions.requestHooks[operation], hook)
}

func acceptFakeMemberInvitation(organization *fakeMemberOrganization, email string) {
	for index, invitation := range organization.invitations {
		if !strings.EqualFold(invitation.Email, email) {
			continue
		}
		organization.nextID++
		userID := fmt.Sprintf("user-joined-%d", organization.nextID)
		organization.users = append(organization.users, kimchiapi.MemberUser{ID: userID, Email: email})
		organization.bindings = append(organization.bindings, fakeMemberBinding(fmt.Sprintf("binding-joined-%d", organization.nextID), userID, invitation.Bindings[0].RoleID))
		organization.invitations = append(organization.invitations[:index], organization.invitations[index+1:]...)
		return
	}
}

func (f *fakeAPI) acceptInvitation(email string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	acceptFakeMemberInvitation(f.members[fakeMemberOrgID], email)
}

func (f *fakeAPI) expireInvitations(email string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	organization := f.members[fakeMemberOrgID]
	invitations := organization.invitations[:0]
	for _, invitation := range organization.invitations {
		if !strings.EqualFold(invitation.Email, email) {
			invitations = append(invitations, invitation)
		}
	}
	organization.invitations = invitations
}
