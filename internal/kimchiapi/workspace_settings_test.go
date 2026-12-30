package kimchiapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

func TestWorkspaceSettingsRequests(t *testing.T) {
	t.Parallel()
	var methods, paths []string
	var putBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		paths = append(paths, r.URL.Path)
		if r.Method == http.MethodPut {
			if err := json.NewDecoder(r.Body).Decode(&putBody); err != nil {
				t.Error(err)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"deletion":{"archiveRetention":"604800s","defaultArchiveRetention":"2592000s","templateArchiveRetentionEnabled":false},"updateTime":null}`))
	}))
	defer server.Close()
	client := newTestClient(t, server.URL, "key")
	ctx := context.Background()

	settings, err := client.GetWorkspaceSettings(ctx, "org1")
	if err != nil || settings.Deletion.ArchiveRetention != "604800s" || settings.Deletion.DefaultArchiveRetention == nil || settings.UpdateTime != nil {
		t.Fatalf("GET settings = %#v, %v", settings, err)
	}
	updated, err := client.UpdateWorkspaceSettings(ctx, "org1", WorkspaceSettings{Deletion: WorkspaceDeletionSettings{
		ArchiveRetention: "604800s", TemplateArchiveRetentionEnabled: false,
	}})
	if err != nil || updated.Deletion.TemplateArchiveRetentionEnabled {
		t.Fatalf("PUT settings = %#v, %v", updated, err)
	}
	if !reflect.DeepEqual(methods, []string{http.MethodGet, http.MethodPut}) {
		t.Fatalf("methods = %v", methods)
	}
	path := "/ai-optimizer/v1beta/organizations/org1/workspace-settings"
	if !reflect.DeepEqual(paths, []string{path, path}) {
		t.Fatalf("paths = %v", paths)
	}
	wantBody := map[string]any{"deletion": map[string]any{"archiveRetention": "604800s", "templateArchiveRetentionEnabled": false}}
	if !reflect.DeepEqual(putBody, wantBody) {
		t.Fatalf("PUT body = %#v, want %#v", putBody, wantBody)
	}
}

func TestWorkspaceSettingsPutIsNotRetried(t *testing.T) {
	t.Parallel()
	puts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		puts++
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"message":"unavailable"}`))
	}))
	defer server.Close()
	client := newTestClient(t, server.URL, "key")
	_, err := client.UpdateWorkspaceSettings(context.Background(), "org1", WorkspaceSettings{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable || puts != 1 {
		t.Fatalf("PUT error = %v, request count = %d", err, puts)
	}
}

func TestWorkspaceSettingsRejectsInvalidOrganizationWithoutRequest(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, "http://127.0.0.1:1", "key")
	_, err := client.GetWorkspaceSettings(context.Background(), "bad/org")
	if err == nil || !strings.Contains(err.Error(), "organization id must be non-empty") {
		t.Fatalf("GET error = %v", err)
	}
	_, err = client.UpdateWorkspaceSettings(context.Background(), "", WorkspaceSettings{})
	if err == nil || !strings.Contains(err.Error(), "organization id must be non-empty") {
		t.Fatalf("PUT error = %v", err)
	}
}
