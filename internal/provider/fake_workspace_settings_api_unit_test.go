package provider

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"
)

func TestFakeWorkspaceSettingsValidationAndDefaults(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	client := fake.server.Client()
	getRequest, err := http.NewRequest(http.MethodGet, fake.server.URL+"/ai-optimizer/v1beta/organizations/org1/workspace-settings", nil)
	if err != nil {
		t.Fatal(err)
	}
	getRequest.Header.Set("X-API-Key", "test-key")
	response, err := client.Do(getRequest)
	if err != nil {
		t.Fatal(err)
	}
	var initial struct {
		UpdateTime *string `json:"updateTime"`
	}
	if err := json.NewDecoder(response.Body).Decode(&initial); err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	if response.StatusCode != http.StatusOK || initial.UpdateTime != nil {
		t.Fatalf("initial GET = %d, updateTime %v", response.StatusCode, initial.UpdateTime)
	}

	for _, test := range []struct {
		name string
		body string
	}{
		{name: "missing deletion", body: `{}`},
		{name: "missing retention", body: `{"deletion":{"templateArchiveRetentionEnabled":true}}`},
		{name: "missing permission", body: `{"deletion":{"archiveRetention":"3600s"}}`},
		{name: "zero", body: `{"deletion":{"archiveRetention":"0s","templateArchiveRetentionEnabled":true}}`},
		{name: "partial hours", body: `{"deletion":{"archiveRetention":"5400s","templateArchiveRetentionEnabled":true}}`},
		{name: "minutes", body: `{"deletion":{"archiveRetention":"90m","templateArchiveRetentionEnabled":true}}`},
		{name: "too long", body: `{"deletion":{"archiveRetention":"7776001s","templateArchiveRetentionEnabled":true}}`},
		{name: "too many hours", body: `{"deletion":{"archiveRetention":"2161h","templateArchiveRetentionEnabled":true}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			status, _ := putFakeWorkspaceSettings(t, client, fake.server.URL, test.body)
			if status != http.StatusBadRequest {
				t.Fatalf("PUT status = %d, want 400", status)
			}
		})
	}
	if got := fake.getWorkspaceSettings(); got.UpdateTime != nil || got.ArchiveRetention != fakeWorkspaceSettingsDefaultRetention {
		t.Fatalf("refused writes changed defaults: %#v", got)
	}

	status, body := putFakeWorkspaceSettings(t, client, fake.server.URL, `{"deletion":{"archiveRetention":"3600s","templateArchiveRetentionEnabled":false}}`)
	if status != http.StatusOK {
		t.Fatalf("valid PUT = %d: %s", status, body)
	}
	if got := fake.getWorkspaceSettings(); got.UpdateTime == nil || got.ArchiveRetention != "3600s" || got.TemplateArchiveRetentionEnabled {
		t.Fatalf("valid settings were not saved: %#v", got)
	}
	firstUpdate := *fake.getWorkspaceSettings().UpdateTime
	status, _ = putFakeWorkspaceSettings(t, client, fake.server.URL, `{"deletion":{"archiveRetention":"3600s","templateArchiveRetentionEnabled":false}}`)
	if status != http.StatusOK || *fake.getWorkspaceSettings().UpdateTime == firstUpdate {
		t.Fatalf("same-value PUT did not move updateTime: status %d, before %q, after %#v", status, firstUpdate, fake.getWorkspaceSettings().UpdateTime)
	}

	status, body = putFakeWorkspaceSettings(t, client, fake.server.URL, `{"deletion":{"archiveRetention":"7776000s","templateArchiveRetentionEnabled":true}}`)
	if status != http.StatusOK {
		t.Fatalf("90-day PUT = %d: %s", status, body)
	}
}

func TestFakeWorkspaceSettingsForbiddenWriteIsHTML(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setWorkspaceSettingsForbidWrite(true)
	request, err := http.NewRequest(http.MethodPut, fake.server.URL+"/ai-optimizer/v1beta/organizations/org1/workspace-settings", bytes.NewBufferString(`{"deletion":{"archiveRetention":"3600s","templateArchiveRetentionEnabled":true}}`))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-API-Key", "test-key")
	response, err := fake.server.Client().Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusForbidden || response.Header.Get("Content-Type") != "text/html" {
		t.Fatalf("forbidden response = %d, %q", response.StatusCode, response.Header.Get("Content-Type"))
	}
}

func putFakeWorkspaceSettings(t *testing.T, client *http.Client, baseURL, body string) (int, []byte) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPut, baseURL+"/ai-optimizer/v1beta/organizations/org1/workspace-settings", bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("X-API-Key", "test-key")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = response.Body.Close() }()
	var buffer bytes.Buffer
	if _, err := buffer.ReadFrom(response.Body); err != nil {
		t.Fatal(err)
	}
	return response.StatusCode, buffer.Bytes()
}
