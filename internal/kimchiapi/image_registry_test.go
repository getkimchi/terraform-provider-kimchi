package kimchiapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestImageRegistryRequests(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var methods, paths []string
	var bodies [][]byte
	getErrors := 2
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		encoded, _ := json.Marshal(body)
		mu.Lock()
		methods = append(methods, r.Method)
		paths = append(paths, r.URL.Path)
		bodies = append(bodies, encoded)
		getErrorsForResponse := getErrors
		if r.Method == http.MethodGet && getErrors > 0 {
			getErrors--
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && getErrorsForResponse > 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"message":"try again"}`))
			return
		}
		if r.Method == http.MethodDelete {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"registry1","name":"company","host":"index.docker.io","username":"robot","type":"TYPE_GENERIC_OCI","updateTime":"2026-01-02T03:04:05Z"}`))
	}))
	defer server.Close()
	client := newTestClient(t, server.URL, "key")
	if client.writeHTTP.Timeout < 45*time.Second {
		t.Fatalf("write timeout = %s, cannot cover registry login", client.writeHTTP.Timeout)
	}

	name, host, username, token := "company", "docker.io", "robot", "token"
	registryType := TYPEGENERICOCI
	created, err := client.CreateImageRegistry(context.Background(), "org1", ImageRegistry{
		Name: &name, Host: &host, Username: &username, Token: &token, Type: &registryType,
	})
	if err != nil || created.Id == nil || *created.Id != "registry1" || created.UpdateTime == nil {
		t.Fatalf("create = %#v, %v", created, err)
	}
	read, err := client.GetImageRegistry(context.Background(), "org1", "registry1")
	if err != nil || read.Host == nil || *read.Host != "index.docker.io" {
		t.Fatalf("get = %#v, %v", read, err)
	}
	updated, err := client.UpdateImageRegistry(context.Background(), "org1", "registry1", ImageRegistry{Name: &name})
	if err != nil || updated.Id == nil || *updated.Id != "registry1" {
		t.Fatalf("update = %#v, %v", updated, err)
	}
	if err := client.DeleteImageRegistry(context.Background(), "org1", "registry1"); err != nil {
		t.Fatalf("delete: %v", err)
	}

	wantMethods := []string{http.MethodPost, http.MethodGet, http.MethodGet, http.MethodGet, http.MethodPatch, http.MethodDelete}
	wantPaths := []string{
		"/ai-optimizer/v1beta/organizations/org1/image-registries",
		"/ai-optimizer/v1beta/organizations/org1/image-registries/registry1",
		"/ai-optimizer/v1beta/organizations/org1/image-registries/registry1",
		"/ai-optimizer/v1beta/organizations/org1/image-registries/registry1",
		"/ai-optimizer/v1beta/organizations/org1/image-registries/registry1",
		"/ai-optimizer/v1beta/organizations/org1/image-registries/registry1",
	}
	if !reflect.DeepEqual(methods, wantMethods) || !reflect.DeepEqual(paths, wantPaths) {
		t.Fatalf("requests = %v %v", methods, paths)
	}
	var createBody map[string]any
	if err := json.Unmarshal(bodies[0], &createBody); err != nil {
		t.Fatal(err)
	}
	wantCreate := map[string]any{"name": name, "host": host, "username": username, "token": token, "type": "TYPE_GENERIC_OCI"}
	if !reflect.DeepEqual(createBody, wantCreate) {
		t.Fatalf("create body = %#v, want %#v", createBody, wantCreate)
	}
	if string(bodies[4]) != `{"name":"company"}` {
		t.Fatalf("partial update body = %s", bodies[4])
	}
}

func TestImageRegistryHTMLErrors(t *testing.T) {
	t.Parallel()
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(status)
				_, _ = w.Write([]byte("<html><body>not JSON</body></html>"))
			}))
			defer server.Close()
			client := newTestClient(t, server.URL, "key")
			_, err := client.GetImageRegistry(context.Background(), "org1", "registry1")
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != status || apiErr.Message != http.StatusText(status) || strings.Contains(apiErr.Message, "not JSON") {
				t.Fatalf("error = %#v", err)
			}
		})
	}
}

func TestImageRegistryRejectsInvalidIDsWithoutRequest(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, "http://127.0.0.1:1", "key")
	calls := []func() error{
		func() error {
			_, err := client.CreateImageRegistry(context.Background(), "bad/org", ImageRegistry{})
			return err
		},
		func() error { _, err := client.GetImageRegistry(context.Background(), "org1", "bad/id"); return err },
		func() error {
			_, err := client.UpdateImageRegistry(context.Background(), "org1", "", ImageRegistry{})
			return err
		},
		func() error { return client.DeleteImageRegistry(context.Background(), "bad/org", "registry1") },
	}
	for i, call := range calls {
		if err := call(); err == nil || !strings.Contains(err.Error(), "must be non-empty") {
			t.Fatalf("call %d error = %v", i, err)
		}
	}
}
