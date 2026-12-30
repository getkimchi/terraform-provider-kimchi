package provider

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
)

type fakeRecordedRequest struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   []byte
}

type fakeWorkspace struct {
	ID                 string
	Name               string
	TemplateID         string
	IdleTimeout        string
	Status             string
	URI                string
	CPU                string
	Memory             string
	Storage            string
	ImageReference     string
	Network            *fakeNetwork
	initializingReads  int
	activeAfterRestart int
}

type fakeWorkspaceRequest struct {
	Description *string `json:"description"`
	TemplateID  *string `json:"templateId"`
	IdleTimeout *string `json:"idleTimeout"`
}

type fakeWorkspacePatchRequest struct {
	OrganizationID *string            `json:"organizationId"`
	ID             *string            `json:"id"`
	CPU            *string            `json:"cpu"`
	Memory         *string            `json:"memory"`
	PvcSize        *string            `json:"pvcSize"`
	EgressPolicy   *fakeEgressRequest `json:"egressPolicy"`
	IdleTimeout    *string            `json:"idleTimeout"`
	Reboot         *bool              `json:"reboot"`
}

type fakeWorkspacePatchRefusal struct {
	status  int
	message string
}

type fakeWorkspaceOptions struct {
	createErrors         []int
	createDrops          int
	createResponse       string
	omitURI              bool
	omitStatus           bool
	forbidCreate         bool
	limitCreate          bool
	readErrors           map[string][]int
	dropReads            map[string]int
	forbidRead           bool
	statusScripts        map[string][]string
	deleteAfterReads     map[string]int
	patchErrors          map[string][]int
	patchRefusals        map[string][]fakeWorkspacePatchRefusal
	patchRefusalPending  map[string]bool
	betweenPatchAttempts map[string]func(*fakeWorkspace)
	restartActive        map[string]int
	forbidPut            bool
	forbidPatch          bool
	limitPatch           bool
	forbidDelete         bool
	deleteErrors         []int
	deleteDrops          int
}

func (f *fakeAPI) serveWorkspaces(w http.ResponseWriter, r *http.Request, parts []string) {
	if len(parts) == 2 {
		switch r.Method {
		case http.MethodGet:
			f.listCalled = true
			fakeWorkspaceError(w, http.StatusInternalServerError, "list must not be called")
		case http.MethodPost:
			f.createWorkspace(w, r)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	id := parts[2]
	if strings.Contains(id, ":") {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprint(w, `{"message":"workspace actions must not be called"}`)
		return
	}
	switch r.Method {
	case http.MethodGet:
		f.getWorkspaceHTTP(w, id)
	case http.MethodPut:
		f.putWorkspace(w, r, id)
	case http.MethodPatch:
		f.patchWorkspace(w, r, id)
	case http.MethodDelete:
		f.deleteWorkspaceHTTP(w, r, id)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeAPI) createWorkspace(w http.ResponseWriter, r *http.Request) {
	if f.workspaceOptions.forbidCreate {
		fakeWorkspaceError(w, http.StatusForbidden, "Forbidden")
		return
	}
	if f.workspaceOptions.limitCreate {
		fakeWorkspaceError(w, http.StatusTooManyRequests, "quota exceeded: personal workspace limit")
		return
	}

	var request fakeWorkspaceRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		fakeWorkspaceError(w, http.StatusBadRequest, err.Error())
		return
	}
	template := f.templates[valueOrEmpty(request.TemplateID)]
	if request.TemplateID == nil || template == nil {
		fakeWorkspaceError(w, http.StatusNotFound, "workspace template not found")
		return
	}
	workspaceImage, imageReady := fakeTemplateWorkspaceImage(template)
	if !imageReady {
		fakeWorkspaceError(w, http.StatusBadRequest, "the image of the template is not ready: it is still being prepared, try again in a few minutes")
		return
	}
	if request.IdleTimeout != nil && !validFakeWorkspaceIdleTimeout(*request.IdleTimeout) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, `{"message":"invalid workspace","fieldViolations":[{"field":"idleTimeout","description":"must be 0s or at least 3600s in seconds form"}]}`)
		return
	}

	f.nextWorkspaceID++
	id := fmt.Sprintf("10000000-0000-0000-0000-%012d", f.nextWorkspaceID)
	workspace := &fakeWorkspace{
		ID:                id,
		TemplateID:        *request.TemplateID,
		Status:            "ACTIVE",
		URI:               "wss://quiet-otter.example.test",
		CPU:               defaultWorkspaceQuantity(template.CPU, "2"),
		Memory:            defaultWorkspaceQuantity(template.Memory, "4Gi"),
		Storage:           defaultWorkspaceQuantity(template.Storage, "10Gi"),
		ImageReference:    workspaceImage,
		Network:           copyFakeNetwork(template.Network),
		initializingReads: 2,
	}
	if request.Description != nil {
		workspace.Name = *request.Description
	}
	if request.IdleTimeout != nil {
		workspace.IdleTimeout = *request.IdleTimeout
	}
	f.workspaces[id] = workspace

	if f.workspaceOptions.createDrops > 0 {
		f.workspaceOptions.createDrops--
		dropFakeConnection(w)
		return
	}
	if len(f.workspaceOptions.createErrors) > 0 {
		status := f.workspaceOptions.createErrors[0]
		f.workspaceOptions.createErrors = f.workspaceOptions.createErrors[1:]
		fakeWorkspaceError(w, status, "injected create failure")
		return
	}
	if f.workspaceOptions.createResponse == "empty" {
		return
	}
	response := fakeWorkspaceJSON(workspace, "ACTIVE")
	if f.workspaceOptions.createResponse == "missing_id" {
		delete(response, "id")
	}
	f.writeWorkspaceResponse(w, response)
}

func (f *fakeAPI) writeWorkspace(w http.ResponseWriter, workspace *fakeWorkspace, status string) {
	f.writeWorkspaceResponse(w, fakeWorkspaceJSON(workspace, status))
}

func (f *fakeAPI) writeWorkspaceResponse(w http.ResponseWriter, response map[string]any) {
	if f.workspaceOptions.omitURI {
		delete(response, "uri")
	}
	if f.workspaceOptions.omitStatus {
		delete(response, "status")
	}
	_ = json.NewEncoder(w).Encode(response)
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func defaultWorkspaceQuantity(value, fallback string) string {
	if value == "" {
		value = fallback
	}
	quantity, err := resource.ParseQuantity(value)
	if err != nil {
		return value
	}
	return quantity.String()
}

func copyFakeNetwork(network *fakeNetwork) *fakeNetwork {
	if network == nil {
		return nil
	}
	return &fakeNetwork{
		DenyByDefault: network.DenyByDefault,
		Allowed:       append([]string(nil), network.Allowed...),
		Denied:        append([]string(nil), network.Denied...),
	}
}

func validFakeWorkspaceIdleTimeout(value string) bool {
	if value == "0s" {
		return true
	}
	var seconds int64
	if _, err := fmt.Sscanf(value, "%ds", &seconds); err != nil || fmt.Sprintf("%ds", seconds) != value {
		return false
	}
	return seconds >= 3600
}

func (f *fakeAPI) getWorkspaceHTTP(w http.ResponseWriter, id string) {
	if f.workspaceOptions.forbidRead {
		fakeWorkspaceError(w, http.StatusForbidden, "Forbidden")
		return
	}
	if f.workspaceOptions.dropReads[id] > 0 {
		f.workspaceOptions.dropReads[id]--
		dropFakeConnection(w)
		return
	}
	if errors := f.workspaceOptions.readErrors[id]; len(errors) > 0 {
		f.workspaceOptions.readErrors[id] = errors[1:]
		fakeWorkspaceError(w, errors[0], "injected get failure")
		return
	}
	workspace := f.workspaces[id]
	if workspace == nil {
		fakeWorkspaceError(w, http.StatusNotFound, "workspace not found")
		return
	}
	if f.workspaceOptions.patchRefusalPending[id] {
		delete(f.workspaceOptions.patchRefusalPending, id)
		if change := f.workspaceOptions.betweenPatchAttempts[id]; change != nil {
			change(workspace)
		}
	}

	status := workspace.Status
	switch {
	case len(f.workspaceOptions.statusScripts[id]) > 0:
		script := f.workspaceOptions.statusScripts[id]
		status = script[0]
		f.workspaceOptions.statusScripts[id] = script[1:]
		workspace.Status = status
	case workspace.activeAfterRestart > 0:
		workspace.activeAfterRestart--
		status = "ACTIVE"
		workspace.Status = status
	case workspace.initializingReads > 0:
		workspace.initializingReads--
		status = "INITIALIZING"
		workspace.Status = status
	case workspace.Status != "SUSPENDED" && workspace.Status != "ARCHIVED" && workspace.Status != "DELETING" && workspace.Status != "TERMINATED":
		status = "ACTIVE"
		workspace.Status = status
	}
	f.writeWorkspace(w, workspace, status)
	if f.workspaceOptions.deleteAfterReads[id] > 0 {
		f.workspaceOptions.deleteAfterReads[id]--
		if f.workspaceOptions.deleteAfterReads[id] == 0 {
			delete(f.workspaces, id)
		}
	}
}

func (f *fakeAPI) putWorkspace(w http.ResponseWriter, r *http.Request, id string) {
	if f.workspaceOptions.forbidPut {
		fakeWorkspaceError(w, http.StatusForbidden, "Forbidden")
		return
	}
	var request fakeWorkspaceRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		fakeWorkspaceError(w, http.StatusBadRequest, err.Error())
		return
	}
	workspace := f.workspaces[id]
	if workspace == nil {
		workspace = &fakeWorkspace{ID: id, Status: "ACTIVE", URI: "wss://put-created.example.test", CPU: "2", Memory: "4Gi", Storage: "10Gi", initializingReads: 2}
		workspace.TemplateID = valueOrEmpty(request.TemplateID)
		workspace.IdleTimeout = valueOrEmpty(request.IdleTimeout)
		f.workspaces[id] = workspace
	}
	workspace.Name = valueOrEmpty(request.Description)
	f.writeWorkspace(w, workspace, workspace.Status)
}

func (f *fakeAPI) patchWorkspace(w http.ResponseWriter, r *http.Request, id string) {
	workspace := f.workspaces[id]
	if workspace == nil {
		fakeWorkspaceError(w, http.StatusNotFound, "workspace not found")
		return
	}
	if refusals := f.workspaceOptions.patchRefusals[id]; len(refusals) > 0 {
		refusal := refusals[0]
		f.workspaceOptions.patchRefusals[id] = refusals[1:]
		f.workspaceOptions.patchRefusalPending[id] = true
		fakeWorkspaceError(w, refusal.status, refusal.message)
		return
	}
	if errors := f.workspaceOptions.patchErrors[id]; len(errors) > 0 {
		f.workspaceOptions.patchErrors[id] = errors[1:]
		fakeWorkspaceError(w, errors[0], "workspace patch refused")
		return
	}
	if f.workspaceOptions.forbidPatch {
		fakeWorkspaceError(w, http.StatusForbidden, "only the creator can perform this action")
		return
	}
	if f.workspaceOptions.limitPatch {
		fakeWorkspaceError(w, http.StatusTooManyRequests, "quota exceeded: organization CPU limit")
		return
	}
	var request fakeWorkspacePatchRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		fakeWorkspaceError(w, http.StatusBadRequest, err.Error())
		return
	}
	if request.CPU == nil && request.Memory == nil && request.PvcSize == nil && request.EgressPolicy == nil && request.IdleTimeout == nil && request.Reboot == nil {
		fakeWorkspaceError(w, http.StatusBadRequest, "at least one mutable field is required")
		return
	}
	reboot := request.Reboot != nil && *request.Reboot
	if reboot && workspace.Status != "ACTIVE" && workspace.Status != "INITIALIZING" && workspace.Status != "FAILED" && workspace.Status != "UNKNOWN" && workspace.Status != "TERMINATED" {
		fakeWorkspaceError(w, http.StatusBadRequest, "workspace is not active")
		return
	}
	if !reboot && workspace.Status != "SUSPENDED" {
		fakeWorkspaceError(w, http.StatusBadRequest, "workspace is not suspended")
		return
	}
	if request.PvcSize != nil {
		requested, requestedErr := resource.ParseQuantity(*request.PvcSize)
		current, currentErr := resource.ParseQuantity(workspace.Storage)
		if requestedErr == nil && currentErr == nil && requested.Cmp(current) < 0 {
			fakeWorkspaceError(w, http.StatusBadRequest, "workspace PVC size cannot be shrunk")
			return
		}
	}
	if request.IdleTimeout != nil && !validFakeWorkspaceIdleTimeout(*request.IdleTimeout) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, `{"message":"invalid workspace","fieldViolations":[{"field":"idleTimeout","description":"must be 0s or at least 3600s in seconds form"}]}`)
		return
	}

	responseStatus := workspace.Status
	if request.CPU != nil {
		workspace.CPU = defaultWorkspaceQuantity(*request.CPU, "2")
	}
	if request.Memory != nil {
		workspace.Memory = defaultWorkspaceQuantity(*request.Memory, "4Gi")
	}
	if request.PvcSize != nil {
		workspace.Storage = defaultWorkspaceQuantity(*request.PvcSize, "10Gi")
	}
	if request.EgressPolicy != nil {
		deny := request.EgressPolicy.DenyByDefault == nil || *request.EgressPolicy.DenyByDefault
		workspace.Network = &fakeNetwork{DenyByDefault: deny, Allowed: stringPointers(request.EgressPolicy.Allowed), Denied: stringPointers(request.EgressPolicy.Denied)}
	}
	if request.IdleTimeout != nil {
		workspace.IdleTimeout = *request.IdleTimeout
	}
	if reboot {
		workspace.Status = "INITIALIZING"
		workspace.initializingReads = 2
		workspace.activeAfterRestart = 3
		if configured, ok := f.workspaceOptions.restartActive[id]; ok {
			workspace.activeAfterRestart = configured
		}
	}
	f.writeWorkspace(w, workspace, responseStatus)
}

func TestFakeWorkspacePatchRebootRules(t *testing.T) {
	t.Parallel()
	for _, status := range []string{"ACTIVE", "INITIALIZING", "FAILED", "UNKNOWN", "TERMINATED", "SUSPENDED"} {
		for _, reboot := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s_reboot_%t", status, reboot), func(t *testing.T) {
				fake := newFakeAPI(t, emptyOmitted)
				fake.setWorkspace(&fakeWorkspace{ID: testWorkspaceID, Status: status, CPU: "2", Memory: "8Gi", Storage: "10Gi"})
				body := map[string]any{"memory": "16Gi"}
				if reboot {
					body["reboot"] = true
				}
				encoded, err := json.Marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				req, err := http.NewRequest(http.MethodPatch, fake.server.URL+"/ai-optimizer/v1beta/organizations/org1/workspaces/"+testWorkspaceID, strings.NewReader(string(encoded)))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("X-API-Key", "test-key")
				resp, err := fake.server.Client().Do(req)
				if err != nil {
					t.Fatal(err)
				}

				wantStatus := http.StatusOK
				wantMessage := ""
				if reboot && status == "SUSPENDED" {
					wantStatus = http.StatusBadRequest
					wantMessage = "workspace is not active"
				} else if !reboot && status != "SUSPENDED" {
					wantStatus = http.StatusBadRequest
					wantMessage = "workspace is not suspended"
				}
				var answer map[string]string
				if wantStatus != http.StatusOK {
					if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
						_ = resp.Body.Close()
						t.Fatal(err)
					}
				}
				if err := resp.Body.Close(); err != nil {
					t.Fatal(err)
				}
				if resp.StatusCode != wantStatus || answer["message"] != wantMessage {
					t.Fatalf("PATCH answer = %d %#v, want %d %q", resp.StatusCode, answer, wantStatus, wantMessage)
				}
				wantMemory := "16Gi"
				if wantStatus != http.StatusOK {
					wantMemory = "8Gi"
				}
				if got := fake.getWorkspace(testWorkspaceID).Memory; got != wantMemory {
					t.Fatalf("memory after PATCH = %q, want %q", got, wantMemory)
				}
			})
		}
	}
}

func stringPointers(values *[]string) []string {
	if values == nil {
		return nil
	}
	return append([]string(nil), (*values)...)
}

func (f *fakeAPI) deleteWorkspaceHTTP(w http.ResponseWriter, r *http.Request, id string) {
	if f.workspaceOptions.forbidDelete {
		fakeWorkspaceError(w, http.StatusForbidden, "Forbidden")
		return
	}
	workspace := f.workspaces[id]
	if workspace == nil {
		fakeWorkspaceError(w, http.StatusNotFound, "workspace not found")
		return
	}
	if len(f.workspaceOptions.deleteErrors) > 0 {
		status := f.workspaceOptions.deleteErrors[0]
		f.workspaceOptions.deleteErrors = f.workspaceOptions.deleteErrors[1:]
		fakeWorkspaceError(w, status, "injected delete failure")
		return
	}

	permanent := r.URL.Query().Get("deleteOption") == "IMMEDIATE_DELETE"
	if permanent {
		delete(f.workspaces, id)
	} else {
		workspace.Status = "ARCHIVED"
	}
	if f.workspaceOptions.deleteDrops > 0 {
		f.workspaceOptions.deleteDrops--
		dropFakeConnection(w)
		return
	}
	_, _ = fmt.Fprint(w, `{}`)
}

func fakeWorkspaceJSON(workspace *fakeWorkspace, status string) map[string]any {
	result := map[string]any{
		"id":               workspace.ID,
		"uri":              workspace.URI,
		"description":      workspace.Name,
		"clientType":       "harness",
		"templateId":       workspace.TemplateID,
		"templateName":     "backend",
		"createTime":       "2026-01-02T03:04:05Z",
		"organizationId":   "org1",
		"creatorId":        "20000000-0000-0000-0000-000000000001",
		"cluster":          "test-cluster",
		"archiveRetention": "24h",
		"secretReferences": map[string]any{"secrets": map[string]string{"TOKEN": "secret-reference-marker"}},
		"spec": map[string]any{"resources": map[string]string{
			"cpu": workspace.CPU, "memory": workspace.Memory, "pvcSize": workspace.Storage,
		}},
		"status": status,
	}
	if workspace.IdleTimeout != "" {
		result["idleTimeout"] = workspace.IdleTimeout
	}
	if status == "ARCHIVED" {
		result["purgeTime"] = "2026-02-02T03:04:05Z"
	}
	return result
}

func fakeWorkspaceError(w http.ResponseWriter, status int, message string) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"message": message})
}

func dropFakeConnection(w http.ResponseWriter) {
	connection, _, err := w.(http.Hijacker).Hijack()
	if err == nil {
		_ = connection.Close()
	}
}

func (f *fakeAPI) setWorkspace(workspace *fakeWorkspace) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaces[workspace.ID] = workspace
}

func (f *fakeAPI) getWorkspace(id string) *fakeWorkspace {
	f.mu.Lock()
	defer f.mu.Unlock()
	workspace := f.workspaces[id]
	if workspace == nil {
		return nil
	}
	copy := *workspace
	copy.Network = copyFakeNetwork(workspace.Network)
	return &copy
}

func (f *fakeAPI) setTemplateReadErrors(statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.templateReadErrors = append([]int(nil), statuses...)
}

func (f *fakeAPI) setWorkspaceStatus(status string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaces[testWorkspaceID].Status = status
	f.workspaces[testWorkspaceID].initializingReads = 0
	f.workspaces[testWorkspaceID].activeAfterRestart = 0
}

func (f *fakeAPI) setWorkspaceRestartVisibility(id string, activeAnswers int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.statusScripts[id] = nil
	// A value of -1 keeps every answer ACTIVE until the deadline or the
	// provider's bounded restart-observation fallback.
	if activeAnswers < 0 {
		f.workspaceOptions.statusScripts[id] = repeatedWorkspaceStatus("ACTIVE", 1000)
	} else {
		if f.workspaceOptions.restartActive == nil {
			f.workspaceOptions.restartActive = map[string]int{}
		}
		f.workspaceOptions.restartActive[id] = activeAnswers
	}
}

func (f *fakeAPI) deleteWorkspace(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.workspaces, id)
}

func (f *fakeAPI) setWorkspaceDeleteAfterReads(id string, count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.workspaceOptions.deleteAfterReads == nil {
		f.workspaceOptions.deleteAfterReads = map[string]int{}
	}
	f.workspaceOptions.deleteAfterReads[id] = count
}

func (f *fakeAPI) setWorkspaceStatusScript(statuses []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.statusScripts[testWorkspaceID] = append([]string(nil), statuses...)
}

func (f *fakeAPI) setWorkspaceReadErrors(id string, statuses []int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.readErrors[id] = append([]int(nil), statuses...)
}

func (f *fakeAPI) setWorkspaceDropReads(id string, count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.workspaceOptions.dropReads == nil {
		f.workspaceOptions.dropReads = map[string]int{}
	}
	f.workspaceOptions.dropReads[id] = count
}

func (f *fakeAPI) setWorkspaceCreateErrors(statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.createErrors = append([]int(nil), statuses...)
}

func (f *fakeAPI) setWorkspaceCreateDrops(count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.createDrops = count
}

func (f *fakeAPI) setWorkspaceLimit(limit bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.limitCreate = limit
}

func (f *fakeAPI) setWorkspaceForbidCreate(forbid bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.forbidCreate = forbid
}

func (f *fakeAPI) setWorkspaceForbidRead(forbid bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.forbidRead = forbid
}

func (f *fakeAPI) setWorkspaceForbidDelete(forbid bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.forbidDelete = forbid
}

func (f *fakeAPI) setWorkspacePatchErrors(id string, statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.patchErrors[id] = append([]int(nil), statuses...)
}

func (f *fakeAPI) setWorkspacePatchRefusals(refusals ...fakeWorkspacePatchRefusal) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.patchRefusals[testWorkspaceID] = append([]fakeWorkspacePatchRefusal(nil), refusals...)
}

func (f *fakeAPI) changeWorkspaceBetweenPatchAttempts(change func(*fakeWorkspace)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.betweenPatchAttempts[testWorkspaceID] = change
}

func (f *fakeAPI) setWorkspaceDeleteErrors(statuses ...int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.deleteErrors = append([]int(nil), statuses...)
}

func (f *fakeAPI) setWorkspaceDeleteDrops(count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.workspaceOptions.deleteDrops = count
}

func (f *fakeAPI) recordedRequests() []fakeRecordedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make([]fakeRecordedRequest, len(f.requests))
	copy(result, f.requests)
	for i := range result {
		result[i].Body = append([]byte(nil), result[i].Body...)
		result[i].Header = result[i].Header.Clone()
	}
	return result
}

func (f *fakeAPI) clearRecordedRequests() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = nil
}

func workspaceRequests(requests []fakeRecordedRequest, method string) []fakeRecordedRequest {
	var result []fakeRecordedRequest
	for _, request := range requests {
		if request.Method == method && strings.Contains(request.Path, "/workspaces") {
			result = append(result, request)
		}
	}
	return result
}
