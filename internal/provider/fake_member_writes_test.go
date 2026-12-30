package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func (f *fakeAPI) serveFakeInvitations(w http.ResponseWriter, r *http.Request, organization *fakeMemberOrganization, path string) {
	if path == "/v1/invitations" {
		switch r.Method {
		case http.MethodGet:
			page, next := fakeMemberPage(organization.invitations, r)
			start, _ := strconv.Atoi(r.URL.Query().Get("page.cursor"))
			if start+len(page) >= len(organization.invitations) {
				next = ""
			}
			response := make([]map[string]any, 0, len(page))
			for _, invitation := range page {
				encoded, err := json.Marshal(invitation)
				if err != nil {
					f.t.Error(err)
					return
				}
				var value map[string]any
				if err := json.Unmarshal(encoded, &value); err != nil {
					f.t.Error(err)
					return
				}
				if f.memberOptions.nilInvitationIDs {
					value["id"] = nil
				}
				value["validUntil"] = "2030-01-01T00:00:00Z"
				response = append(response, value)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"invitations": response, "nextCursor": next})
		case http.MethodPost:
			f.createFakeInvitation(w, r, organization)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}
	if r.Method != http.MethodDelete {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !f.fakeMemberBeforeWrite(w, "cancelInvitation") {
		return
	}
	id := strings.TrimPrefix(path, "/v1/invitations/")
	found := false
	invitations := organization.invitations[:0]
	for _, invitation := range organization.invitations {
		if invitation.ID == id {
			found = true
			continue
		}
		invitations = append(invitations, invitation)
	}
	organization.invitations = invitations
	if !f.fakeMemberAfterWrite(w, "cancelInvitation") {
		return
	}
	if !found {
		fakeMemberHTML(w, http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{})
}

func (f *fakeAPI) createFakeInvitation(w http.ResponseWriter, r *http.Request, organization *fakeMemberOrganization) {
	var request struct {
		Members []struct {
			UserEmail    string                            `json:"userEmail"`
			RoleBindings []kimchiapi.InvitationRoleBinding `json:"roleBindings"`
		} `json:"members"`
		Product string `json:"product"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Members) != 1 || request.Product != "PRODUCT_TYPE_KIMCHI" {
		fakeInvitationBadRequest(w, "members must contain one person and product must be Kimchi")
		return
	}
	member := request.Members[0]
	if validateMemberEmail(member.UserEmail) != nil || len(member.RoleBindings) != 1 || member.RoleBindings[0].RoleID == "" {
		fakeInvitationBadRequest(w, "invitations[0]: invalid email or role bindings")
		return
	}
	validRole := false
	for _, role := range organization.roles {
		validRole = validRole || role.ID == member.RoleBindings[0].RoleID
	}
	if !validRole {
		fakeInvitationBadRequest(w, "invitations[0]: unknown role")
		return
	}
	for _, user := range organization.users {
		if strings.EqualFold(user.Email, member.UserEmail) {
			fakeInvitationBadRequest(w, "invitations[0]: person already belongs to the organization")
			return
		}
	}
	if f.memberOptions.serviceAccount {
		fakeInvitationBadRequest(w, "a service account cannot invite")
		return
	}
	if r.Header.Get("Origin") != "https://app.kimchi.dev" {
		fakeInvitationBadRequest(w, "Origin must select the Kimchi email")
		return
	}
	if f.memberOptions.forceInvitationBadRequest {
		fakeInvitationBadRequest(w, "invitations[0]: invalid email")
		return
	}
	if !f.fakeMemberBeforeWrite(w, "createInvitation") {
		return
	}
	invitations := organization.invitations[:0]
	for _, invitation := range organization.invitations {
		if invitation.Email != member.UserEmail {
			invitations = append(invitations, invitation)
		}
	}
	organization.nextID++
	id := "invitation-" + strconv.Itoa(organization.nextID)
	organization.invitations = append(invitations, kimchiapi.MemberInvitation{ID: id, Email: member.UserEmail, Product: "PRODUCT_TYPE_KIMCHI", Bindings: member.RoleBindings})
	if !f.fakeMemberAfterWrite(w, "createInvitation") {
		return
	}
	switch f.memberOptions.invitationResponse {
	case "missing-id":
		_ = json.NewEncoder(w).Encode(map[string]any{})
	case "malformed":
		_, _ = fmt.Fprint(w, `{"invitationIds":`)
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"invitationIds": []string{id}})
	}
}

func fakeInvitationBadRequest(w http.ResponseWriter, description string) {
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{"message": "invalid request", "fieldViolations": []map[string]string{{"field": "members", "description": description}}})
}

func (f *fakeAPI) serveFakeRoleBindings(w http.ResponseWriter, r *http.Request, organization *fakeMemberOrganization, parts []string) {
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodGet:
			page, next := fakeMemberPage(organization.bindings, r)
			_ = json.NewEncoder(w).Encode(map[string]any{"roleBindings": page, "nextPage": map[string]any{"cursor": next, "limit": "100"}, "totalCount": strconv.Itoa(len(organization.bindings))})
		case http.MethodPost:
			f.createFakeRoleBindings(w, r, organization)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}
	if len(parts) != 2 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	binding := roleBindingByID(organization.bindings, parts[1])
	switch r.Method {
	case http.MethodPatch:
		f.updateFakeRoleBinding(w, r, organization, binding)
	case http.MethodDelete:
		f.deleteFakeRoleBinding(w, organization, binding)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeAPI) createFakeRoleBindings(w http.ResponseWriter, r *http.Request, organization *fakeMemberOrganization) {
	var request []kimchiapi.NewRoleBinding
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request) != 1 {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if !f.fakeMemberBeforeWrite(w, "createBinding") {
		return
	}
	organization.nextID++
	binding := kimchiapi.RoleBinding{ID: fmt.Sprintf("binding-created-%d", organization.nextID), Name: request[0].Name, Description: request[0].Description, ManagedBy: "terraform-test", Definition: request[0].Definition}
	if !f.memberOptions.ignoreWrites["createBinding"] {
		organization.bindings = append(organization.bindings, binding)
	}
	if !f.fakeMemberAfterWrite(w, "createBinding") {
		return
	}
	_ = json.NewEncoder(w).Encode([]kimchiapi.RoleBinding{binding})
}

func (f *fakeAPI) updateFakeRoleBinding(w http.ResponseWriter, r *http.Request, organization *fakeMemberOrganization, binding *kimchiapi.RoleBinding) {
	if binding == nil {
		fakeMemberHTML(w, http.StatusNotFound)
		return
	}
	var request kimchiapi.RoleBindingUpdate
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || len(request.Name) > 249 {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "invalid role binding"})
		return
	}
	callerBefore := bindingHasUser(*binding, f.memberOptions.meID)
	callerAfter := bindingHasUser(kimchiapi.RoleBinding{Definition: request.Definition}, f.memberOptions.meID)
	if binding.ManagedBy == "system" || callerBefore != callerAfter || (callerBefore && binding.Definition.RoleID != request.Definition.RoleID) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "system binding or own role cannot be changed"})
		return
	}
	if !f.fakeMemberBeforeWrite(w, "updateBinding") {
		return
	}
	if f.memberOptions.enrichBindingSubjects {
		for index, subject := range request.Definition.Subjects {
			if subject.User == nil {
				continue
			}
			for _, user := range organization.users {
				if user.ID == subject.User.ID {
					request.Definition.Subjects[index].User.Name = user.Name
					request.Definition.Subjects[index].User.Email = user.Email
				}
			}
		}
	}
	if !f.memberOptions.ignoreWrites["updateBinding"] {
		*binding = kimchiapi.RoleBinding{ID: binding.ID, Name: request.Name, Description: request.Description, ManagedBy: binding.ManagedBy, Definition: request.Definition}
	}
	if !f.fakeMemberAfterWrite(w, "updateBinding") {
		return
	}
	_ = json.NewEncoder(w).Encode(binding)
}

func (f *fakeAPI) deleteFakeRoleBinding(w http.ResponseWriter, organization *fakeMemberOrganization, binding *kimchiapi.RoleBinding) {
	if binding != nil && binding.ManagedBy == "system" {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{"message": "system binding cannot be changed"})
		return
	}
	if !f.fakeMemberBeforeWrite(w, "deleteBinding") {
		return
	}
	if binding != nil {
		bindings := organization.bindings[:0]
		for _, current := range organization.bindings {
			if current.ID != binding.ID {
				bindings = append(bindings, current)
			}
		}
		organization.bindings = bindings
	}
	if !f.fakeMemberAfterWrite(w, "deleteBinding") {
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{})
}

func (f *fakeAPI) setMemberBindings(bindings ...kimchiapi.RoleBinding) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.members[fakeMemberOrgID].bindings = append([]kimchiapi.RoleBinding{f.members[fakeMemberOrgID].bindings[0]}, bindings...)
}

func (f *fakeAPI) addMemberUser(id, email string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.members[fakeMemberOrgID].users = append(f.members[fakeMemberOrgID].users, kimchiapi.MemberUser{ID: id, Email: email})
}
