package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const fakeWorkspaceSettingsDefaultRetention = "2592000s"

type fakeWorkspaceSettings struct {
	ArchiveRetention                string
	TemplateArchiveRetentionEnabled bool
	UpdateTime                      *string
	updates                         int
}

type fakeWorkspaceSettingsWriteError struct {
	status      int
	afterChange bool
}

type fakeWorkspaceSettingsOptions struct {
	readErrors  []int
	writeErrors []fakeWorkspaceSettingsWriteError
	forbidRead  bool
	forbidWrite bool
	omitDefault bool
}

type fakeWorkspaceSettingsDeletionRequest struct {
	ArchiveRetention                *string `json:"archiveRetention"`
	TemplateArchiveRetentionEnabled *bool   `json:"templateArchiveRetentionEnabled"`
}

type fakeWorkspaceSettingsRequest struct {
	Deletion *fakeWorkspaceSettingsDeletionRequest `json:"deletion"`
}

func (f *fakeAPI) serveWorkspaceSettings(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) != 2 || parts[0] != "org1" {
		fakeWorkspaceSettingsError(w, http.StatusNotFound, "workspace settings not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		f.getWorkspaceSettingsHTTP(w)
	case http.MethodPut:
		f.updateWorkspaceSettingsHTTP(w, r)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeAPI) getWorkspaceSettingsHTTP(w http.ResponseWriter) {
	if f.workspaceSettingsOptions.forbidRead {
		fakeWorkspaceSettingsError(w, http.StatusForbidden, "request refused")
		return
	}
	if len(f.workspaceSettingsOptions.readErrors) > 0 {
		status := f.workspaceSettingsOptions.readErrors[0]
		f.workspaceSettingsOptions.readErrors = f.workspaceSettingsOptions.readErrors[1:]
		fakeWorkspaceSettingsError(w, status, "injected workspace settings read failure")
		return
	}
	_ = json.NewEncoder(w).Encode(f.workspaceSettingsJSON())
}

func (f *fakeAPI) updateWorkspaceSettingsHTTP(w http.ResponseWriter, r *http.Request) {
	if f.workspaceSettingsOptions.forbidWrite {
		fakeWorkspaceSettingsError(w, http.StatusForbidden, "request refused")
		return
	}
	var request fakeWorkspaceSettingsRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		fakeWorkspaceSettingsValidationError(w, err.Error(), nil)
		return
	}
	if request.Deletion == nil || request.Deletion.ArchiveRetention == nil || request.Deletion.TemplateArchiveRetentionEnabled == nil {
		fakeWorkspaceSettingsValidationError(w, "deletion.archiveRetention and deletion.templateArchiveRetentionEnabled are required", []kimchiapi.FieldViolation{
			{Field: "deletion.archiveRetention", Description: "is required"},
			{Field: "deletion.templateArchiveRetentionEnabled", Description: "is required"},
		})
		return
	}
	retention, err := time.ParseDuration(*request.Deletion.ArchiveRetention)
	if err != nil || retention < time.Hour || retention > 2160*time.Hour || retention%time.Hour != 0 {
		fakeWorkspaceSettingsValidationError(w, "archive retention must be a whole number of hours from 1 hour to 90 days", []kimchiapi.FieldViolation{
			{Field: "deletion.archiveRetention", Description: "must be between 1 hour and 90 days, in whole hours"},
		})
		return
	}

	var writeError *fakeWorkspaceSettingsWriteError
	if len(f.workspaceSettingsOptions.writeErrors) > 0 {
		writeError = &f.workspaceSettingsOptions.writeErrors[0]
		f.workspaceSettingsOptions.writeErrors = f.workspaceSettingsOptions.writeErrors[1:]
	}
	if writeError != nil && !writeError.afterChange {
		fakeWorkspaceSettingsError(w, writeError.status, http.StatusText(writeError.status))
		return
	}

	f.workspaceSettings.ArchiveRetention = *request.Deletion.ArchiveRetention
	f.workspaceSettings.TemplateArchiveRetentionEnabled = *request.Deletion.TemplateArchiveRetentionEnabled
	f.workspaceSettings.updates++
	updateTime := time.Date(2026, 1, 2, 3, 4, f.workspaceSettings.updates, 0, time.UTC).Format(time.RFC3339)
	f.workspaceSettings.UpdateTime = &updateTime
	if writeError != nil {
		fakeWorkspaceSettingsError(w, writeError.status, http.StatusText(writeError.status))
		return
	}
	_ = json.NewEncoder(w).Encode(f.workspaceSettingsJSON())
}

func (f *fakeAPI) workspaceSettingsJSON() map[string]any {
	deletion := map[string]any{
		"archiveRetention":                f.workspaceSettings.ArchiveRetention,
		"templateArchiveRetentionEnabled": f.workspaceSettings.TemplateArchiveRetentionEnabled,
	}
	if !f.workspaceSettingsOptions.omitDefault {
		deletion["defaultArchiveRetention"] = fakeWorkspaceSettingsDefaultRetention
	}
	return map[string]any{
		"deletion":   deletion,
		"updateTime": f.workspaceSettings.UpdateTime,
	}
}

func fakeWorkspaceSettingsValidationError(w http.ResponseWriter, message string, violations []kimchiapi.FieldViolation) {
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{"message": message, "fieldViolations": violations})
}

func fakeWorkspaceSettingsError(w http.ResponseWriter, status int, message string) {
	if status == http.StatusForbidden {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, "<html><body>"+message+"</body></html>")
		return
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"message": message})
}

func (f *fakeAPI) getWorkspaceSettings() fakeWorkspaceSettings {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.workspaceSettings
}

func (f *fakeAPI) changeWorkspaceSettingsOutside(retention string, allowTemplate bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceSettings.ArchiveRetention = retention
	f.workspaceSettings.TemplateArchiveRetentionEnabled = allowTemplate
	f.workspaceSettings.updates++
	updateTime := time.Date(2026, 1, 2, 3, 4, f.workspaceSettings.updates, 0, time.UTC).Format(time.RFC3339)
	f.workspaceSettings.UpdateTime = &updateTime
}

func (f *fakeAPI) setWorkspaceSettingsReadErrors(statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceSettingsOptions.readErrors = append([]int(nil), statuses...)
}

func (f *fakeAPI) setWorkspaceSettingsWriteError(status int, afterChange bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceSettingsOptions.writeErrors = []fakeWorkspaceSettingsWriteError{{status: status, afterChange: afterChange}}
}

func (f *fakeAPI) setWorkspaceSettingsForbidWrite(forbid bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceSettingsOptions.forbidWrite = forbid
}

func (f *fakeAPI) setWorkspaceSettingsOmitDefault(omit bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceSettingsOptions.omitDefault = omit
}

func workspaceSettingsRequests(requests []fakeRecordedRequest, method string) []fakeRecordedRequest {
	var result []fakeRecordedRequest
	for _, request := range requests {
		if request.Method == method && strings.HasSuffix(request.Path, "/workspace-settings") {
			result = append(result, request)
		}
	}
	return result
}
