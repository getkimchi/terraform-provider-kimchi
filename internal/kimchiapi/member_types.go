package kimchiapi

// MemberUser is the identity needed by kimchi_member.
type MemberUser struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

// OrganizationRole is a role that can be assigned in an organization.
type OrganizationRole struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Default bool   `json:"default"`
}

// MemberInvitation is an open invitation.
type MemberInvitation struct {
	ID       string                  `json:"id"`
	Email    string                  `json:"inviteEmail"`
	Product  string                  `json:"product,omitempty"`
	Bindings []InvitationRoleBinding `json:"roleBindings"`
}

// InvitationRoleBinding identifies the role and scopes in an invitation.
type InvitationRoleBinding struct {
	RoleID string                `json:"roleId"`
	Scopes []InvitationRoleScope `json:"scopes"`
}

// InvitationRoleScope identifies an organization or cluster scope by ID.
type InvitationRoleScope struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

// RoleBinding is a complete role binding document needed for safe changes.
type RoleBinding struct {
	ID          string                `json:"id"`
	Name        string                `json:"name"`
	Description string                `json:"description"`
	ManagedBy   string                `json:"managedBy"`
	Definition  RoleBindingDefinition `json:"definition"`
}

// RoleBindingDefinition is replaced as a whole when a binding is changed.
type RoleBindingDefinition struct {
	ChildOrganizationID string        `json:"childOrganizationId,omitempty"`
	RoleID              string        `json:"roleId"`
	Subjects            []RoleSubject `json:"subjects"`
	Scopes              []RoleScope   `json:"scopes"`
}

// RoleSubject preserves the three kinds of subject in a binding.
type RoleSubject struct {
	User           *UserSubject      `json:"user,omitempty"`
	ServiceAccount *NamedRoleSubject `json:"serviceAccount,omitempty"`
	Group          *NamedRoleSubject `json:"group,omitempty"`
}

// UserSubject identifies a person in a role binding.
type UserSubject struct {
	ID    string `json:"id"`
	Name  string `json:"name,omitempty"`
	Email string `json:"email,omitempty"`
}

// NamedRoleSubject identifies a service account or group.
type NamedRoleSubject struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// RoleScope preserves organization, cluster and resource scopes.
type RoleScope struct {
	Organization *RoleScopeID `json:"organization,omitempty"`
	Cluster      *RoleScopeID `json:"cluster,omitempty"`
	Resource     *RoleScopeID `json:"resource,omitempty"`
}

// RoleScopeID identifies one scope.
type RoleScopeID struct {
	ID string `json:"id"`
}

// MemberDirectory is a consistent set of reads shared during one command.
type MemberDirectory struct {
	MeID        string
	Users       []MemberUser
	Roles       []OrganizationRole
	Invitations []MemberInvitation
	Bindings    []RoleBinding
}

// NewRoleBinding is the document accepted by the create operation.
type NewRoleBinding struct {
	Name        string                `json:"name"`
	Description string                `json:"description"`
	Definition  RoleBindingDefinition `json:"definition"`
}

// RoleBindingUpdate is the complete replacement accepted by the patch operation.
type RoleBindingUpdate struct {
	Name        string                `json:"name"`
	Description string                `json:"description"`
	Definition  RoleBindingDefinition `json:"definition"`
}
