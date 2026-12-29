package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const testSecretID = "30000000-0000-0000-0000-000000000001"

type fakeSecret struct {
	ID             string
	OrganizationID string
	CreatorID      string
	Name           string
	HostPattern    string
	Injection      kimchiapi.InjectionConfig
	Value          string
	Mappings       []kimchiapi.ScopeMapping
	CreateTime     string
	UpdateTime     string
	updates        int
}

type fakeSecretOptions struct {
	createErrors      []int
	createDrops       int
	createResponse    string
	forbidCreate      bool
	forbidRead        bool
	updateErrors      []int
	valueBeforeUpdate string
	deleteErrors      []int
	deleteDrops       int
	forbidDelete      bool
}

func (f *fakeAPI) serveSecrets(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) == 2 {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		f.createSecret(w, r)
		return
	}

	id, action, _ := strings.Cut(parts[2], "/")
	if action == "mappings" {
		if r.Method != http.MethodPut {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		f.setSecretMappings(w, r, id)
		return
	}
	if action != "" {
		fakeSecretError(w, http.StatusNotFound)
		return
	}

	switch r.Method {
	case http.MethodGet:
		f.getSecretHTTP(w, id)
	case http.MethodPut:
		f.updateSecret(w, r, id)
	case http.MethodDelete:
		f.deleteSecretHTTP(w, id)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeAPI) createSecret(w http.ResponseWriter, r *http.Request) {
	if f.secretOptions.forbidCreate {
		fakeSecretError(w, http.StatusForbidden)
		return
	}
	var request kimchiapi.Secret
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		fakeSecretValidationError(w, err.Error())
		return
	}
	if request.Name == nil || request.HostPattern == nil || request.Value == nil {
		fakeSecretValidationError(w, "name, hostPattern and value are required")
		return
	}

	f.nextSecretID++
	id := fmt.Sprintf("30000000-0000-0000-0000-%012d", f.nextSecretID)
	secret := &fakeSecret{
		ID:             id,
		OrganizationID: "org1",
		CreatorID:      "40000000-0000-0000-0000-000000000001",
		Name:           *request.Name,
		HostPattern:    *request.HostPattern,
		Injection:      normalizeFakeSecretInjection(request.Injection),
		Value:          *request.Value,
		CreateTime:     "2026-01-02T03:04:05Z",
		UpdateTime:     "2026-01-02T03:04:05Z",
	}
	if request.Mappings != nil {
		secret.Mappings = append([]kimchiapi.ScopeMapping(nil), (*request.Mappings)...)
	} else {
		secret.Mappings = []kimchiapi.ScopeMapping{{ScopeType: kimchiapi.SCOPETYPEUSER, ScopeId: secret.CreatorID}}
	}
	f.secrets[id] = secret

	if f.secretOptions.createDrops > 0 {
		f.secretOptions.createDrops--
		dropFakeConnection(w)
		return
	}
	if len(f.secretOptions.createErrors) > 0 {
		status := f.secretOptions.createErrors[0]
		f.secretOptions.createErrors = f.secretOptions.createErrors[1:]
		if status == http.StatusBadRequest {
			fakeSecretValidationError(w, "invalid secret value "+secret.Value)
		} else {
			fakeSecretError(w, status)
		}
		return
	}
	if f.secretOptions.createResponse == "missing_id" {
		response := fakeSecretJSON(secret)
		delete(response, "id")
		_ = json.NewEncoder(w).Encode(response)
		return
	}
	_ = json.NewEncoder(w).Encode(fakeSecretJSON(secret))
}

func (f *fakeAPI) getSecretHTTP(w http.ResponseWriter, id string) {
	if f.secretOptions.forbidRead {
		fakeSecretError(w, http.StatusForbidden)
		return
	}
	secret := f.secrets[id]
	if secret == nil {
		fakeSecretError(w, http.StatusNotFound)
		return
	}
	_ = json.NewEncoder(w).Encode(fakeSecretJSON(secret))
}

func (f *fakeAPI) updateSecret(w http.ResponseWriter, r *http.Request, id string) {
	secret := f.secrets[id]
	if secret == nil {
		fakeSecretError(w, http.StatusNotFound)
		return
	}
	if len(f.secretOptions.updateErrors) > 0 {
		status := f.secretOptions.updateErrors[0]
		f.secretOptions.updateErrors = f.secretOptions.updateErrors[1:]
		if status == http.StatusBadRequest {
			fakeSecretValidationError(w, "request refused: "+string(mustReadRequestBody(r)))
		} else {
			fakeSecretError(w, status)
		}
		return
	}
	var request kimchiapi.Secret
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		fakeSecretValidationError(w, err.Error())
		return
	}
	if request.Name == nil || request.HostPattern == nil || !secretSupportsInjection(&request) {
		fakeSecretValidationError(w, "name, hostPattern and injection are required")
		return
	}
	if f.secretOptions.valueBeforeUpdate != "" {
		secret.Value = f.secretOptions.valueBeforeUpdate
		secret.updates++
		secret.UpdateTime = time.Date(2026, 1, 2, 3, 4, 5+secret.updates, 0, time.UTC).Format(time.RFC3339)
		f.secretOptions.valueBeforeUpdate = ""
	}
	secret.Name = *request.Name
	secret.HostPattern = *request.HostPattern
	secret.Injection = normalizeFakeSecretInjection(request.Injection)
	if request.Value != nil {
		secret.Value = *request.Value
	}
	secret.updates++
	secret.UpdateTime = fmt.Sprintf("2026-01-02T03:04:%02dZ", 5+secret.updates)
	_ = json.NewEncoder(w).Encode(fakeSecretJSON(secret))
}

func (f *fakeAPI) setSecretMappings(w http.ResponseWriter, r *http.Request, id string) {
	secret := f.secrets[id]
	if secret == nil {
		fakeSecretError(w, http.StatusNotFound)
		return
	}
	var request kimchiapi.SetSecretMappingsRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		fakeSecretValidationError(w, err.Error())
		return
	}
	if request.OrganizationId != "org1" || request.Id != id || request.Mappings == nil || len(*request.Mappings) == 0 {
		fakeSecretValidationError(w, "organizationId, id and at least one mapping are required")
		return
	}
	secret.Mappings = append([]kimchiapi.ScopeMapping(nil), (*request.Mappings)...)
	_ = json.NewEncoder(w).Encode(fakeSecretJSON(secret))
}

func (f *fakeAPI) deleteSecretHTTP(w http.ResponseWriter, id string) {
	if f.secretOptions.forbidDelete {
		fakeSecretError(w, http.StatusForbidden)
		return
	}
	if f.secrets[id] == nil {
		fakeSecretError(w, http.StatusNotFound)
		return
	}
	if len(f.secretOptions.deleteErrors) > 0 {
		status := f.secretOptions.deleteErrors[0]
		f.secretOptions.deleteErrors = f.secretOptions.deleteErrors[1:]
		fakeSecretError(w, status)
		return
	}
	delete(f.secrets, id)
	if f.secretOptions.deleteDrops > 0 {
		f.secretOptions.deleteDrops--
		dropFakeConnection(w)
		return
	}
	_, _ = fmt.Fprint(w, `{}`)
}

func normalizeFakeSecretInjection(injection kimchiapi.InjectionConfig) kimchiapi.InjectionConfig {
	if injection.Header != nil && injection.Header.Pattern == nil {
		pattern := defaultSecretHeaderFormat
		injection.Header.Pattern = &pattern
	}
	return injection
}

func fakeSecretJSON(secret *fakeSecret) map[string]any {
	return map[string]any{
		"id":             secret.ID,
		"organizationId": secret.OrganizationID,
		"creatorId":      secret.CreatorID,
		"name":           secret.Name,
		"hostPattern":    secret.HostPattern,
		"injection":      secret.Injection,
		"value":          "",
		"mappings":       secret.Mappings,
		"createTime":     secret.CreateTime,
		"updateTime":     secret.UpdateTime,
	}
}

func fakeSecretError(w http.ResponseWriter, status int) {
	if status == http.StatusForbidden || status == http.StatusNotFound {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(status)
		_, _ = fmt.Fprint(w, "<html><body>request refused</body></html>")
		return
	}
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"message":%q}`, http.StatusText(status))
}

func fakeSecretValidationError(w http.ResponseWriter, message string) {
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"message": message,
		"fieldViolations": []map[string]string{{
			"field":       "secret.host_pattern",
			"description": "host pattern was rejected",
		}},
	})
}

func mustReadRequestBody(r *http.Request) []byte {
	var request map[string]any
	_ = json.NewDecoder(r.Body).Decode(&request)
	body, _ := json.Marshal(request)
	return body
}

func (f *fakeAPI) getSecret(id string) *fakeSecret {
	f.mu.Lock()
	defer f.mu.Unlock()
	secret := f.secrets[id]
	if secret == nil {
		return nil
	}
	snapshot := *secret
	snapshot.Mappings = append([]kimchiapi.ScopeMapping(nil), secret.Mappings...)
	return &snapshot
}

func (f *fakeAPI) setSecret(secret *fakeSecret) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secrets[secret.ID] = secret
}

func (f *fakeAPI) deleteSecret(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.secrets, id)
}

func (f *fakeAPI) changeSecretOutside(id, value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	secret := f.secrets[id]
	secret.Value = value
	secret.updates++
	secret.UpdateTime = time.Date(2026, 1, 2, 3, 4, 5+secret.updates, 0, time.UTC).Format(time.RFC3339)
}

func (f *fakeAPI) changeSecretScopeOutside(id, availableTo string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	secret := f.secrets[id]
	secret.Mappings = *secretMappings("org1", availableTo, secret.CreatorID)
}

func (f *fakeAPI) setSecretCreateErrors(statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secretOptions.createErrors = append([]int(nil), statuses...)
}

func (f *fakeAPI) setSecretCreateDrops(count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secretOptions.createDrops = count
}

func (f *fakeAPI) setSecretCreateResponse(response string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secretOptions.createResponse = response
}

func (f *fakeAPI) setSecretForbidCreate(forbid bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secretOptions.forbidCreate = forbid
}

func (f *fakeAPI) setSecretForbidRead(forbid bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secretOptions.forbidRead = forbid
}

func (f *fakeAPI) setSecretForbidDelete(forbid bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secretOptions.forbidDelete = forbid
}

func (f *fakeAPI) setSecretUpdateErrors(statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secretOptions.updateErrors = append([]int(nil), statuses...)
}

func (f *fakeAPI) setSecretValueBeforeUpdate(value string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secretOptions.valueBeforeUpdate = value
}

func (f *fakeAPI) setSecretDeleteErrors(statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secretOptions.deleteErrors = append([]int(nil), statuses...)
}

func (f *fakeAPI) setSecretDeleteDrops(count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.secretOptions.deleteDrops = count
}

func secretRequests(requests []fakeRecordedRequest, method string) []fakeRecordedRequest {
	var result []fakeRecordedRequest
	for _, request := range requests {
		if request.Method == method && strings.Contains(request.Path, "/secrets") {
			result = append(result, request)
		}
	}
	return result
}
