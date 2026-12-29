package provider

import (
	"net/http"
	"path"
	"strings"
	"unicode"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func fakeRequestedImageUser(request *fakeTemplateRequest) *kimchiapi.ImageUser {
	if request.Spec == nil {
		return nil
	}
	return request.Spec.ImageUser
}

func (f *fakeAPI) checkTemplateImageUserRequest(w http.ResponseWriter, reference string, user *kimchiapi.ImageUser) bool {
	if fakeImageUserIsEmpty(user) {
		return true
	}
	if reference == "" {
		fakeWorkspaceError(w, http.StatusBadRequest, "spec.imageUser requires spec.imageReference")
		return false
	}
	if user.Uid != nil && *user.Uid < 1 {
		fakeWorkspaceError(w, http.StatusBadRequest, "spec.imageUser.uid must be from 1 to 2147483647; 0 is root")
		return false
	}
	if user.Gid != nil && *user.Gid < 1 {
		fakeWorkspaceError(w, http.StatusBadRequest, "spec.imageUser.gid must be from 1 to 2147483647; 0 is root")
		return false
	}
	if user.Username != nil && !fakeValidImageUsername(*user.Username) {
		fakeWorkspaceError(w, http.StatusBadRequest, "spec.imageUser.username has a wrong form")
		return false
	}
	if user.Home != nil && !fakeValidImageUserPath(*user.Home) {
		fakeWorkspaceError(w, http.StatusBadRequest, "spec.imageUser.home has a wrong form")
		return false
	}
	if user.WorkingDir != nil {
		if user.Home == nil || *user.Home == "" {
			fakeWorkspaceError(w, http.StatusBadRequest, "spec.imageUser.workingDir requires home")
			return false
		}
		if !fakeValidImageUserPath(*user.WorkingDir) || !fakeImageUserPathInside(*user.WorkingDir, *user.Home) {
			fakeWorkspaceError(w, http.StatusBadRequest, "spec.imageUser.workingDir must be inside home")
			return false
		}
	}
	if user.Shell != nil && !fakeValidImageUserPath(*user.Shell) {
		fakeWorkspaceError(w, http.StatusBadRequest, "spec.imageUser.shell must be a full path")
		return false
	}
	return true
}

func fakeValidImageUsername(value string) bool {
	if value == "" || !strings.ContainsAny(value[:1], "abcdefghijklmnopqrstuvwxyz_") {
		return false
	}
	for _, char := range value[1:] {
		if !strings.ContainsRune("abcdefghijklmnopqrstuvwxyz0123456789_-", char) {
			return false
		}
	}
	return true
}

func fakeValidImageUserPath(value string) bool {
	return value != "" && path.IsAbs(value) && path.Clean(value) == value && strings.IndexFunc(value, unicode.IsSpace) < 0
}

func fakeImageUserPathInside(value, home string) bool {
	if home == "/" {
		return true
	}
	return value == home || strings.HasPrefix(value, strings.TrimSuffix(home, "/")+"/")
}

func fakeImageUserIsEmpty(user *kimchiapi.ImageUser) bool {
	return user == nil || user.Uid == nil && user.Gid == nil && fakeEmptyImageUserString(user.Username) && fakeEmptyImageUserString(user.Home) && fakeEmptyImageUserString(user.WorkingDir) && fakeEmptyImageUserString(user.Shell)
}

func fakeEmptyImageUserString(value *string) bool {
	return value == nil || *value == ""
}

func fakeCopyImageUser(user *kimchiapi.ImageUser) *kimchiapi.ImageUser {
	if fakeImageUserIsEmpty(user) {
		return nil
	}
	copy := *user
	return &copy
}

func fakeCopyImageUsers(users map[string]*kimchiapi.ImageUser) map[string]*kimchiapi.ImageUser {
	if users == nil {
		return nil
	}
	copy := make(map[string]*kimchiapi.ImageUser, len(users))
	for reference, user := range users {
		copy[reference] = fakeCopyImageUser(user)
	}
	return copy
}

func fakeRememberTemplateImageUser(template *fakeTemplate) {
	if template.ImageReference == "" {
		template.ImageUser = nil
		return
	}
	template.ImageUser = fakeCopyImageUser(template.ImageUser)
	if template.ImageUsersByReference == nil {
		template.ImageUsersByReference = map[string]*kimchiapi.ImageUser{}
	}
	template.ImageUsersByReference[template.ImageReference] = fakeCopyImageUser(template.ImageUser)
}

func fakeApplyCreatedTemplateImageUser(template *fakeTemplate) {
	fakeRememberTemplateImageUser(template)
}

func fakeApplyUpdatedTemplateImageUser(stored, updated *fakeTemplate, requestedReference *string) {
	if requestedReference != nil && *requestedReference == "" {
		updated.ImageUser = nil
		updated.ImageUsersByReference = nil
		return
	}
	if updated.ImageUser != nil {
		fakeRememberTemplateImageUser(updated)
		return
	}
	if requestedReference != nil && *requestedReference != stored.ImageReference {
		if user, ok := updated.ImageUsersByReference[*requestedReference]; ok {
			updated.ImageUser = fakeCopyImageUser(user)
		} else {
			updated.ImageUser = fakeCopyImageUser(stored.ImageUser)
			fakeRememberTemplateImageUser(updated)
		}
		return
	}
	updated.ImageUser = fakeCopyImageUser(stored.ImageUser)
}

func (f *fakeAPI) addTemplateImageUserJSON(spec map[string]any, template *fakeTemplate) {
	user := template.ImageUser
	if template.ImageReference == "" || fakeImageUserIsEmpty(user) {
		f.putEmpty(spec, "imageUser", map[string]any{})
		return
	}
	value := map[string]any{}
	if user.Uid != nil {
		value["uid"] = *user.Uid
	}
	if user.Gid != nil {
		value["gid"] = *user.Gid
	}
	for name, text := range map[string]*string{
		"username": user.Username, "home": user.Home, "workingDir": user.WorkingDir, "shell": user.Shell,
	} {
		if !fakeEmptyImageUserString(text) {
			value[name] = *text
		}
	}
	spec["imageUser"] = value
}
