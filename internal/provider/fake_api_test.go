package provider

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

type emptyMode int

const (
	emptyOmitted emptyMode = iota
	emptyNull
	emptyValue
)

func (m emptyMode) String() string {
	switch m {
	case emptyOmitted:
		return "omitted"
	case emptyNull:
		return "null"
	case emptyValue:
		return "empty"
	default:
		return "unknown"
	}
}

type fakeNetwork struct {
	DenyByDefault bool
	Allowed       []string
	Denied        []string
}

type fakeTemplate struct {
	ID                      string
	Name                    string
	Description             string
	CPU                     string
	Memory                  string
	Storage                 string
	Packages                []string
	Network                 *fakeNetwork
	StartupScript           string
	Files                   map[string]string
	KeepDeletedFor          string
	ImageReference          string
	ImageStatus             string
	ImageErrorMessage       string
	LastReadyImageReference string
	ImageStatusScript       []string
	ImageUser               *kimchiapi.ImageUser
	ImageUsersByReference   map[string]*kimchiapi.ImageUser
}

type fakeTemplateRequest struct {
	Name        *string          `json:"name"`
	Description *string          `json:"description"`
	Spec        *fakeSpecRequest `json:"spec"`
}

type fakeSpecRequest struct {
	ArchiveRetention *string               `json:"archiveRetention"`
	Dependencies     *[]string             `json:"dependencies"`
	EgressPolicy     *fakeEgressRequest    `json:"egressPolicy"`
	Files            *map[string]string    `json:"files"`
	InitScript       *string               `json:"initScript"`
	Resources        *fakeResourcesRequest `json:"resources"`
	ImageReference   *string               `json:"imageReference"`
	ImageUser        *kimchiapi.ImageUser  `json:"imageUser"`
}

type fakeEgressRequest struct {
	DenyByDefault *bool     `json:"denyByDefault"`
	Allowed       *[]string `json:"allowed"`
	Denied        *[]string `json:"denied"`
}

type fakeResourcesRequest struct {
	CPU     *string `json:"cpu"`
	Memory  *string `json:"memory"`
	PvcSize *string `json:"pvcSize"`
}

type fakeAPI struct {
	t      *testing.T
	server *httptest.Server

	mu                        sync.Mutex
	templates                 map[string]*fakeTemplate
	workspaces                map[string]*fakeWorkspace
	secrets                   map[string]*fakeSecret
	imageRegistries           map[string]*fakeImageRegistry
	budgets                   map[string]*fakeBudget
	budgetConnectedProviders  map[string]bool
	budgetRegisteredProviders map[string]fakeRegisteredProvider
	secretOptions             fakeSecretOptions
	imageRegistryOptions      fakeImageRegistryOptions
	workspaceOptions          fakeWorkspaceOptions
	workspaceSettings         *fakeWorkspaceSettings
	workspaceSettingsOptions  fakeWorkspaceSettingsOptions
	members                   map[string]*fakeMemberOrganization
	memberOptions             fakeMemberOptions
	requests                  []fakeRecordedRequest
	nextID                    int
	nextWorkspaceID           int
	nextSecretID              int
	nextImageRegistryID       int
	mode                      emptyMode
	orgs                      []kimchiapi.Organization
	apiKey                    string

	listCalled           bool
	failGetCount         int
	templateReadErrors   []int
	deleteReturns404     bool
	forbidUpdate         bool
	forbidDelete         bool
	forbidCreate         bool
	rejectCreate400      bool
	rewriteQuantities    bool
	emptyNetworkResponse bool
	templateImageOptions fakeTemplateImageOptions
	templateWriteErrors  []fakeTemplateWriteError
}

func newFakeAPI(t *testing.T, mode emptyMode) *fakeAPI {
	t.Helper()

	f := &fakeAPI{
		t:               t,
		templates:       map[string]*fakeTemplate{},
		workspaces:      map[string]*fakeWorkspace{},
		secrets:         map[string]*fakeSecret{},
		imageRegistries: map[string]*fakeImageRegistry{},
		workspaceSettings: &fakeWorkspaceSettings{
			ArchiveRetention:                fakeWorkspaceSettingsDefaultRetention,
			TemplateArchiveRetentionEnabled: true,
		},
		workspaceOptions: fakeWorkspaceOptions{
			readErrors:           map[string][]int{},
			statusScripts:        map[string][]string{},
			patchErrors:          map[string][]int{},
			patchRefusals:        map[string][]fakeWorkspacePatchRefusal{},
			patchRefusalPending:  map[string]bool{},
			betweenPatchAttempts: map[string]func(*fakeWorkspace){},
		},
		budgetConnectedProviders: map[string]bool{"openai": true, "anthropic": true},
		budgetRegisteredProviders: map[string]fakeRegisteredProvider{
			fakeRegisteredProviderID: {organizationID: "org1", name: "Registered provider"},
		},
		mode:   mode,
		orgs:   []kimchiapi.Organization{{ID: "org1", Name: "Org One"}},
		apiKey: "test-key",
	}
	f.members = newFakeMemberOrganizations()
	f.memberOptions.meID = fakeMemberOwnerID
	f.server = httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeAPI) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	body, err := io.ReadAll(r.Body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"message":%q}`, err.Error())
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	f.requests = append(f.requests, fakeRecordedRequest{
		Method: r.Method,
		Path:   r.URL.Path,
		Query:  r.URL.RawQuery,
		Header: r.Header.Clone(),
		Body:   append([]byte(nil), body...),
	})

	w.Header().Set("Content-Type", "application/json")

	if f.apiKey != "" && r.Header.Get("X-API-Key") != f.apiKey {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = fmt.Fprint(w, `{"message":"invalid API key"}`)
		return
	}

	if r.URL.Path == "/v1/organizations" && r.Method == http.MethodGet {
		_ = json.NewEncoder(w).Encode(map[string]any{"organizations": f.orgs})
		return
	}
	if f.serveMemberAPI(w, r) {
		return
	}

	const base = "/ai-optimizer/v1beta/organizations/"
	if !strings.HasPrefix(r.URL.Path, base) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"message":"not found"}`)
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, base)
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) >= 2 && parts[1] == "workspaces" {
		f.serveWorkspaces(w, r, parts)
		return
	}
	if len(parts) >= 2 && parts[1] == "secrets" {
		f.serveSecrets(w, r, parts)
		return
	}
	if len(parts) >= 2 && parts[1] == "image-registries" {
		f.serveImageRegistries(w, r, parts)
		return
	}
	if len(parts) >= 2 && parts[1] == "workspace-settings" {
		f.serveWorkspaceSettings(w, r, parts)
		return
	}
	// Budget endpoints: api-keys/{id}/budget, users/{id}/budget,
	// teams/{id}/budget, and the org-level budget.
	if key := budgetOwnerKey(r); key != "" {
		f.serveBudgets(w, r, key)
		return
	}
	if len(parts) < 2 || parts[1] != "workspace-templates" {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"message":"not found"}`)
		return
	}

	if len(parts) == 2 {
		switch r.Method {
		case http.MethodGet:
			f.listCalled = true
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = fmt.Fprint(w, `{"message":"list must not be called"}`)
		case http.MethodPost:
			f.create(w, r)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}

	id := parts[2]
	switch r.Method {
	case http.MethodGet:
		f.get(w, id)
	case http.MethodPatch:
		f.update(w, r, id)
	case http.MethodDelete:
		f.delete(w, id)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (f *fakeAPI) create(w http.ResponseWriter, r *http.Request) {
	if f.forbidCreate {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"message":"Forbidden"}`)
		return
	}
	if len(f.templateWriteErrors) > 0 {
		f.writeTemplateError(w)
		return
	}
	if f.rejectCreate400 {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, `{"message":"invalid template","fieldViolations":[{"field":"spec.cpu","description":"must be positive"},{"field":"spec.files","description":"too many entries"}]}`)
		return
	}

	var request fakeTemplateRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"message":%q}`, err.Error())
		return
	}

	if request.Name == nil || *request.Name == "" {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, `{"message":"name is required","fieldViolations":[{"field":"name","description":"must not be empty"}]}`)
		return
	}
	if f.findByName(*request.Name) != nil {
		w.WriteHeader(http.StatusConflict)
		_, _ = fmt.Fprint(w, `{"message":"workspace template name already in use"}`)
		return
	}

	template := templateFromRequest("", &request)
	if !f.prepareCreatedTemplateImage(w, template, &request) {
		return
	}
	f.nextID++
	id := fmt.Sprintf("00000000-0000-0000-0000-%012d", f.nextID)
	template.ID = id
	f.normalizeQuantities(template)
	f.templates[id] = template

	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(f.templateJSON(template))
}

func (f *fakeAPI) get(w http.ResponseWriter, id string) {
	if len(f.templateReadErrors) > 0 {
		status := f.templateReadErrors[0]
		f.templateReadErrors = f.templateReadErrors[1:]
		fakeWorkspaceError(w, status, "injected template read failure")
		return
	}
	if f.failGetCount > 0 {
		f.failGetCount--
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprint(w, `{"message":"injected get failure"}`)
		return
	}

	template := f.templates[id]
	if template == nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"message":"workspace template not found"}`)
		return
	}

	f.applyTemplateImageRead(template)
	_ = json.NewEncoder(w).Encode(f.templateJSON(template))
}

func (f *fakeAPI) update(w http.ResponseWriter, r *http.Request, id string) {
	if f.forbidUpdate {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"message":"Forbidden"}`)
		return
	}
	if len(f.templateWriteErrors) > 0 {
		f.writeTemplateError(w)
		return
	}

	template := f.templates[id]
	if template == nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"message":"workspace template not found"}`)
		return
	}

	var request fakeTemplateRequest
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"message":%q}`, err.Error())
		return
	}
	if request.Name == nil || *request.Name != template.Name {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, `{"message":"name is immutable","fieldViolations":[{"field":"name","description":"cannot be changed"}]}`)
		return
	}

	updated := templateFromRequest(id, &request)
	if !f.prepareUpdatedTemplateImage(w, template, updated, &request) {
		return
	}
	f.normalizeQuantities(updated)
	f.templates[id] = updated

	_ = json.NewEncoder(w).Encode(f.templateJSON(updated))
}

func (f *fakeAPI) delete(w http.ResponseWriter, id string) {
	if f.forbidDelete {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprint(w, `{"message":"Forbidden"}`)
		return
	}
	if f.deleteReturns404 {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"message":"workspace template not found"}`)
		return
	}
	if f.templates[id] == nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"message":"workspace template not found"}`)
		return
	}

	delete(f.templates, id)
	_, _ = fmt.Fprint(w, `{}`)
}

func templateFromRequest(id string, request *fakeTemplateRequest) *fakeTemplate {
	template := &fakeTemplate{ID: id}
	if request.Name != nil {
		template.Name = *request.Name
	}
	if request.Description != nil {
		template.Description = *request.Description
	}
	if request.Spec == nil {
		return template
	}

	spec := request.Spec
	template.ImageUser = spec.ImageUser
	if spec.ArchiveRetention != nil {
		template.KeepDeletedFor = *spec.ArchiveRetention
	}
	if spec.Dependencies != nil {
		template.Packages = append([]string(nil), (*spec.Dependencies)...)
	}
	if spec.InitScript != nil {
		template.StartupScript = *spec.InitScript
	}
	if spec.Files != nil {
		template.Files = map[string]string{}
		for key, value := range *spec.Files {
			template.Files[key] = value
		}
	}
	if spec.Resources != nil {
		if spec.Resources.CPU != nil {
			template.CPU = *spec.Resources.CPU
		}
		if spec.Resources.Memory != nil {
			template.Memory = *spec.Resources.Memory
		}
		if spec.Resources.PvcSize != nil {
			template.Storage = *spec.Resources.PvcSize
		}
	}
	if spec.EgressPolicy != nil {
		egress := spec.EgressPolicy
		if egress.DenyByDefault != nil || !isEmptyStringSlice(egress.Allowed) || !isEmptyStringSlice(egress.Denied) {
			network := &fakeNetwork{DenyByDefault: true}
			if egress.DenyByDefault != nil {
				network.DenyByDefault = *egress.DenyByDefault
			}
			if egress.Allowed != nil {
				network.Allowed = append([]string(nil), (*egress.Allowed)...)
			}
			if egress.Denied != nil {
				network.Denied = append([]string(nil), (*egress.Denied)...)
			}
			template.Network = network
		}
	}

	return template
}

func (f *fakeAPI) normalizeQuantities(template *fakeTemplate) {
	if !f.rewriteQuantities {
		return
	}
	if template.CPU == "2" {
		template.CPU = "2000m"
	}
	if template.Memory == "512Mi" {
		template.Memory = "0.5Gi"
	}
	if template.Storage == "4096Mi" {
		template.Storage = "4Gi"
	}
}

func isEmptyStringSlice(value *[]string) bool {
	return value == nil || len(*value) == 0
}

func (f *fakeAPI) templateJSON(template *fakeTemplate) map[string]any {
	result := map[string]any{
		"id":   template.ID,
		"name": template.Name,
	}

	if template.Description != "" {
		result["description"] = template.Description
	} else {
		f.putEmpty(result, "description", "")
	}

	spec := map[string]any{}
	if template.KeepDeletedFor != "" {
		spec["archiveRetention"] = template.KeepDeletedFor
	} else {
		f.putEmpty(spec, "archiveRetention", "")
	}

	if len(template.Packages) > 0 {
		spec["dependencies"] = template.Packages
	} else {
		f.putEmpty(spec, "dependencies", []string{})
	}

	if len(template.Files) > 0 {
		spec["files"] = template.Files
	} else {
		f.putEmpty(spec, "files", map[string]string{})
	}

	if template.StartupScript != "" {
		spec["initScript"] = template.StartupScript
	} else {
		f.putEmpty(spec, "initScript", "")
	}

	if template.CPU != "" || template.Memory != "" || template.Storage != "" {
		resources := map[string]any{}
		if template.CPU != "" {
			resources["cpu"] = template.CPU
		} else {
			f.putEmpty(resources, "cpu", "")
		}
		if template.Memory != "" {
			resources["memory"] = template.Memory
		} else {
			f.putEmpty(resources, "memory", "")
		}
		if template.Storage != "" {
			resources["pvcSize"] = template.Storage
		} else {
			f.putEmpty(resources, "pvcSize", "")
		}
		spec["resources"] = resources
	} else {
		f.putEmpty(spec, "resources", map[string]any{})
	}

	if f.emptyNetworkResponse && template.Network != nil {
		f.putEmpty(spec, "egressPolicy", map[string]any{})
	} else if template.Network != nil {
		network := map[string]any{
			"denyByDefault": template.Network.DenyByDefault,
		}
		if len(template.Network.Allowed) > 0 {
			network["allowed"] = template.Network.Allowed
		} else {
			f.putEmpty(network, "allowed", []string{})
		}
		if len(template.Network.Denied) > 0 {
			network["denied"] = template.Network.Denied
		} else {
			f.putEmpty(network, "denied", []string{})
		}
		spec["egressPolicy"] = network
	} else {
		f.putEmpty(spec, "egressPolicy", map[string]any{})
	}

	f.addTemplateImageJSON(spec, template)

	if len(spec) > 0 {
		result["spec"] = spec
	} else {
		f.putEmpty(result, "spec", map[string]any{})
	}

	return result
}

func (f *fakeAPI) putEmpty(target map[string]any, key string, emptyValue any) {
	switch f.mode {
	case emptyOmitted:
	case emptyNull:
		target[key] = nil
	case emptyValue:
		target[key] = emptyValue
	}
}

func (f *fakeAPI) findByName(name string) *fakeTemplate {
	for _, template := range f.templates {
		if template.Name == name {
			return template
		}
	}
	return nil
}

func (f *fakeAPI) setTemplate(template *fakeTemplate) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.templates[template.ID] = template
}

func (f *fakeAPI) getTemplate(id string) *fakeTemplate {
	f.mu.Lock()
	defer f.mu.Unlock()

	template := f.templates[id]
	if template == nil {
		return nil
	}
	copy := *template
	copy.ImageUser = fakeCopyImageUser(template.ImageUser)
	copy.ImageUsersByReference = fakeCopyImageUsers(template.ImageUsersByReference)
	return &copy
}

func (f *fakeAPI) deleteTemplate(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.templates, id)
}

func (f *fakeAPI) templateCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.templates)
}

func (f *fakeAPI) setFailNextGet(count int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failGetCount = count
}

func (f *fakeAPI) setForbidCreate(value bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forbidCreate = value
}

func (f *fakeAPI) setRewriteQuantities(value bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rewriteQuantities = value
}

func (f *fakeAPI) setEmptyNetworkResponse(value bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.emptyNetworkResponse = value
}

func (f *fakeAPI) setForbidUpdate(value bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forbidUpdate = value
}

func (f *fakeAPI) setForbidDelete(value bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.forbidDelete = value
}

func (f *fakeAPI) setDeleteReturns404(value bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleteReturns404 = value
}

func (f *fakeAPI) setRejectCreate400(value bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rejectCreate400 = value
}

func (f *fakeAPI) wasListCalled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.listCalled
}

func (f *fakeAPI) setOrgs(orgs []kimchiapi.Organization) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orgs = orgs
}
