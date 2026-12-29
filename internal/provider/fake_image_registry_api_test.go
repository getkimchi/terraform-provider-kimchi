package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const (
	testImageRegistryID                    = "50000000-0000-0000-0000-000000000001"
	testImageRegistryCreateResponseTime    = "2026-01-02T03:04:05.123456789Z"
	testImageRegistryStoredUpdateTime      = "2026-01-02T03:04:05.123457Z"
	testImageRegistryUpdateTimeNanoseconds = 123457000
)

type fakeImageRegistry struct {
	ID             string
	OrganizationID string
	Name           string
	Host           string
	Type           kimchiapi.ImageRegistryType
	Username       string
	Token          string
	Status         kimchiapi.ImageRegistryStatus
	ErrorMessage   string
	CreateTime     string
	UpdateTime     string
	LastCheckTime  string
	updates        int
}

type fakeImageRegistryOptions struct {
	createErrors       []int
	createDrops        int
	createResponse     string
	createErrorEcho    bool
	updateErrors       []int
	updateDrops        int
	updateResponse     string
	deleteErrors       []int
	deleteDrops        int
	rejectCredentials  bool
	disableCustomImage bool
	forbidRead         bool
}

func (f *fakeAPI) serveImageRegistries(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) == 2 {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		f.createImageRegistry(w, r)
		return
	}
	if strings.Contains(parts[2], "/") {
		fakeImageRegistryError(w, http.StatusNotFound)
		return
	}
	id := parts[2]
	switch r.Method {
	case http.MethodGet:
		f.getImageRegistryHTTP(w, id)
	case http.MethodPatch:
		f.updateImageRegistry(w, r, id)
	case http.MethodDelete:
		f.deleteImageRegistryHTTP(w, id)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeAPI) createImageRegistry(w http.ResponseWriter, r *http.Request) {
	var request kimchiapi.ImageRegistry
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		fakeImageRegistryValidationError(w, err.Error(), nil)
		return
	}
	if f.imageRegistryOptions.disableCustomImage {
		fakeImageRegistryValidationError(w, "custom images are not enabled for this organization", []kimchiapi.FieldViolation{})
		return
	}
	if request.Name == nil || request.Username == nil || request.Token == nil || request.Host == nil ||
		strings.TrimSpace(*request.Name) == "" || strings.TrimSpace(*request.Username) == "" || strings.TrimSpace(*request.Token) == "" {
		fakeImageRegistryValidationError(w, "name, host, username and token are required", nil)
		return
	}
	if strings.Contains(*request.Host, "://") || strings.Contains(*request.Host, "/") {
		fakeImageRegistryValidationError(w, "host must not contain a scheme or path", nil)
		return
	}
	name := strings.TrimSpace(*request.Name)
	host := normalizeFakeImageRegistryHost(*request.Host)
	for _, registry := range f.imageRegistries {
		if strings.EqualFold(registry.Name, name) || registry.Host == host {
			fakeImageRegistryError(w, http.StatusConflict)
			return
		}
	}
	if f.imageRegistryOptions.rejectCredentials {
		fakeImageRegistryCredentialsError(w)
		return
	}
	if len(f.imageRegistryOptions.createErrors) > 0 && f.imageRegistryOptions.createErrors[0] == http.StatusForbidden {
		f.imageRegistryOptions.createErrors = f.imageRegistryOptions.createErrors[1:]
		fakeImageRegistryError(w, http.StatusForbidden)
		return
	}

	f.nextImageRegistryID++
	id := fmt.Sprintf("50000000-0000-0000-0000-%012d", f.nextImageRegistryID)
	registry := &fakeImageRegistry{
		ID:             id,
		OrganizationID: "org1",
		Name:           name,
		Host:           host,
		Type:           kimchiapi.TYPEGENERICOCI,
		Username:       strings.TrimSpace(*request.Username),
		Token:          strings.TrimSpace(*request.Token),
		Status:         kimchiapi.ImageRegistryStatusSTATUSOK,
		CreateTime:     "2026-01-02T03:04:05Z",
		UpdateTime:     testImageRegistryStoredUpdateTime,
		LastCheckTime:  testImageRegistryStoredUpdateTime,
	}
	if request.Type != nil {
		registry.Type = *request.Type
	}
	f.imageRegistries[id] = registry

	if f.imageRegistryOptions.createDrops > 0 {
		f.imageRegistryOptions.createDrops--
		dropFakeConnection(w)
		return
	}
	if len(f.imageRegistryOptions.createErrors) > 0 {
		status := f.imageRegistryOptions.createErrors[0]
		f.imageRegistryOptions.createErrors = f.imageRegistryOptions.createErrors[1:]
		if status == http.StatusBadRequest && f.imageRegistryOptions.createErrorEcho {
			fakeImageRegistryValidationError(w, "the token was rejected: "+registry.Token, []kimchiapi.FieldViolation{{Field: "error_code", Description: "IMAGE_ERROR_CODE_CREDENTIALS_REJECTED"}, {Field: "host", Description: "check the registry host"}})
		} else {
			fakeImageRegistryError(w, status)
		}
		return
	}
	response := fakeImageRegistryJSON(registry)
	response["updateTime"] = testImageRegistryCreateResponseTime
	if f.imageRegistryOptions.createResponse == "missing_id" {
		delete(response, "id")
	}
	_ = json.NewEncoder(w).Encode(response)
}

func (f *fakeAPI) getImageRegistryHTTP(w http.ResponseWriter, id string) {
	if f.imageRegistryOptions.forbidRead {
		fakeImageRegistryError(w, http.StatusForbidden)
		return
	}
	registry := f.imageRegistries[id]
	if registry == nil {
		fakeImageRegistryError(w, http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(fakeImageRegistryJSON(registry))
}

func (f *fakeAPI) updateImageRegistry(w http.ResponseWriter, r *http.Request, id string) {
	registry := f.imageRegistries[id]
	if registry == nil {
		fakeImageRegistryError(w, http.StatusNotFound)
		return
	}
	if len(f.imageRegistryOptions.updateErrors) > 0 {
		status := f.imageRegistryOptions.updateErrors[0]
		f.imageRegistryOptions.updateErrors = f.imageRegistryOptions.updateErrors[1:]
		fakeImageRegistryError(w, status)
		return
	}
	var request kimchiapi.ImageRegistry
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		fakeImageRegistryValidationError(w, err.Error(), nil)
		return
	}
	if request.Host != nil && *request.Host != "" && normalizeFakeImageRegistryHost(*request.Host) != registry.Host {
		fakeImageRegistryValidationError(w, "host cannot be changed", nil)
		return
	}

	name := registry.Name
	if request.Name != nil && strings.TrimSpace(*request.Name) != "" {
		name = strings.TrimSpace(*request.Name)
	}
	for otherID, other := range f.imageRegistries {
		if otherID != id && strings.EqualFold(other.Name, name) {
			fakeImageRegistryError(w, http.StatusConflict)
			return
		}
	}
	username := registry.Username
	if request.Username != nil && strings.TrimSpace(*request.Username) != "" {
		username = strings.TrimSpace(*request.Username)
	}
	token := registry.Token
	if request.Token != nil && strings.TrimSpace(*request.Token) != "" {
		token = strings.TrimSpace(*request.Token)
	}
	if f.imageRegistryOptions.rejectCredentials && (username != registry.Username || token != registry.Token) {
		fakeImageRegistryCredentialsError(w)
		return
	}

	changed := name != registry.Name || username != registry.Username || token != registry.Token
	if !changed && request.Token == nil {
		_ = json.NewEncoder(w).Encode(fakeImageRegistryJSON(registry))
		return
	}
	registry.Name = name
	registry.Username = username
	registry.Token = token
	registry.updates++
	registry.UpdateTime = time.Date(2026, 1, 2, 3, 4, 5+registry.updates, testImageRegistryUpdateTimeNanoseconds, time.UTC).Format(time.RFC3339Nano)
	registry.Status = kimchiapi.ImageRegistryStatusSTATUSOK
	registry.ErrorMessage = ""
	registry.LastCheckTime = registry.UpdateTime

	if f.imageRegistryOptions.updateDrops > 0 {
		f.imageRegistryOptions.updateDrops--
		dropFakeConnection(w)
		return
	}
	response := fakeImageRegistryJSON(registry)
	if f.imageRegistryOptions.updateResponse == "missing_id" {
		delete(response, "id")
	}
	_ = json.NewEncoder(w).Encode(response)
}

func (f *fakeAPI) deleteImageRegistryHTTP(w http.ResponseWriter, id string) {
	if f.imageRegistries[id] == nil {
		fakeImageRegistryError(w, http.StatusNotFound)
		return
	}
	if len(f.imageRegistryOptions.deleteErrors) > 0 {
		status := f.imageRegistryOptions.deleteErrors[0]
		f.imageRegistryOptions.deleteErrors = f.imageRegistryOptions.deleteErrors[1:]
		fakeImageRegistryError(w, status)
		return
	}
	delete(f.imageRegistries, id)
	if f.imageRegistryOptions.deleteDrops > 0 {
		f.imageRegistryOptions.deleteDrops--
		dropFakeConnection(w)
		return
	}
	_, _ = fmt.Fprint(w, `{}`)
}

func normalizeFakeImageRegistryHost(host string) string {
	host = strings.ToLower(host)
	host = strings.TrimSuffix(host, ":443")
	host = strings.TrimSuffix(host, ".")
	if host == "docker.io" {
		return "index.docker.io"
	}
	return host
}

func fakeImageRegistryJSON(registry *fakeImageRegistry) map[string]any {
	response := map[string]any{
		"id":             registry.ID,
		"organizationId": registry.OrganizationID,
		"name":           registry.Name,
		"host":           registry.Host,
		"type":           registry.Type,
		"username":       registry.Username,
		"status":         registry.Status,
		"createTime":     registry.CreateTime,
		"updateTime":     registry.UpdateTime,
	}
	if registry.LastCheckTime != "" {
		response["lastCheckTime"] = registry.LastCheckTime
	}
	if registry.ErrorMessage != "" {
		response["errorMessage"] = registry.ErrorMessage
		response["errorCode"] = "IMAGE_ERROR_CODE_CREDENTIALS_REJECTED"
	}
	return response
}

func fakeImageRegistryCredentialsError(w http.ResponseWriter) {
	fakeImageRegistryValidationError(w, "The registry rejected the credentials. Check the username and the token, and that the token has not expired.", []kimchiapi.FieldViolation{{Field: "error_code", Description: "IMAGE_ERROR_CODE_CREDENTIALS_REJECTED"}})
}

func fakeImageRegistryValidationError(w http.ResponseWriter, message string, violations []kimchiapi.FieldViolation) {
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{"message": message, "fieldViolations": violations})
}

func fakeImageRegistryError(w http.ResponseWriter, status int) {
	if status == http.StatusForbidden || status == http.StatusNotFound {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, "<html><body>request refused</body></html>")
		return
	}
	message := http.StatusText(status)
	switch status {
	case http.StatusConflict:
		message = "registry name or host is already connected"
	case http.StatusTooManyRequests:
		message = "Too many calls at the moment. Wait and try again."
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"message": message})
}

func (f *fakeAPI) getImageRegistry(id string) *fakeImageRegistry {
	f.mu.Lock()
	defer f.mu.Unlock()
	registry := f.imageRegistries[id]
	if registry == nil {
		return nil
	}
	snapshot := *registry
	return &snapshot
}

func (f *fakeAPI) setImageRegistry(registry *fakeImageRegistry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistries[registry.ID] = registry
}

func (f *fakeAPI) deleteImageRegistry(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.imageRegistries, id)
}

func (f *fakeAPI) changeImageRegistryOutside(id, name, username, token string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	registry := f.imageRegistries[id]
	if name != "" {
		registry.Name = name
	}
	if username != "" {
		registry.Username = username
	}
	if token != "" {
		registry.Token = token
	}
	registry.updates++
	registry.UpdateTime = time.Date(2026, 1, 2, 3, 4, 5+registry.updates, testImageRegistryUpdateTimeNanoseconds, time.UTC).Format(time.RFC3339Nano)
}

func (f *fakeAPI) failImageRegistryLoginCheck(id, message string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	registry := f.imageRegistries[id]
	registry.Status = kimchiapi.ImageRegistryStatusSTATUSFAILED
	registry.ErrorMessage = message
	registry.LastCheckTime = "2026-01-02T04:04:05Z"
}

func (f *fakeAPI) setImageRegistryCreateErrors(statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistryOptions.createErrors = append([]int(nil), statuses...)
}

func (f *fakeAPI) setImageRegistryCreateDrops(count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistryOptions.createDrops = count
}

func (f *fakeAPI) setImageRegistryCreateResponse(response string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistryOptions.createResponse = response
}

func (f *fakeAPI) setImageRegistryCreateErrorEcho(echo bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistryOptions.createErrorEcho = echo
}

func (f *fakeAPI) setImageRegistryUpdateErrors(statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistryOptions.updateErrors = append([]int(nil), statuses...)
}

func (f *fakeAPI) setImageRegistryUpdateDrops(count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistryOptions.updateDrops = count
}

func (f *fakeAPI) setImageRegistryUpdateResponse(response string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistryOptions.updateResponse = response
}

func (f *fakeAPI) setImageRegistryDeleteErrors(statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistryOptions.deleteErrors = append([]int(nil), statuses...)
}

func (f *fakeAPI) setImageRegistryDeleteDrops(count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistryOptions.deleteDrops = count
}

func (f *fakeAPI) setImageRegistryRejectCredentials(reject bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistryOptions.rejectCredentials = reject
}

func (f *fakeAPI) setImageRegistryDisableCustomImages(disabled bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistryOptions.disableCustomImage = disabled
}

func (f *fakeAPI) setImageRegistryForbidRead(forbid bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.imageRegistryOptions.forbidRead = forbid
}

func imageRegistryRequests(requests []fakeRecordedRequest, method string) []fakeRecordedRequest {
	var result []fakeRecordedRequest
	for _, request := range requests {
		if request.Method == method && strings.Contains(request.Path, "/image-registries") {
			result = append(result, request)
		}
	}
	return result
}
