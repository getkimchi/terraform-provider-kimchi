package kimchiapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func newTestClient(t *testing.T, serverURL, apiKey string) *Client {
	t.Helper()

	client, err := New(serverURL, apiKey, "test")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client.retryBaseDelay = time.Millisecond
	return client
}

func TestResolveOrganization(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		payload          string
		wantID           string
		wantErr          []string
		wantExactErr     string
		wantSelectionErr bool
		wantCall         bool
	}{
		{
			name:     "configured skips lookup",
			payload:  `{"organizations":[{"id":"org-1","name":"One"}]}`,
			wantID:   "configured",
			wantCall: false,
		},
		{
			name:     "single organization",
			payload:  `{"organizations":[{"id":"org-1","name":"One"}]}`,
			wantID:   "org-1",
			wantCall: true,
		},
		{
			name:             "no organizations",
			payload:          `{"organizations":[]}`,
			wantErr:          []string{"not associated with any organization", "organization_id"},
			wantSelectionErr: true,
			wantCall:         true,
		},
		{
			name:             "multiple organizations",
			payload:          `{"organizations":[{"id":"org-1","name":"One"},{"id":"org-2","name":"Two"}]}`,
			wantErr:          []string{"One (id org-1)", "Two (id org-2)", "organization_id"},
			wantSelectionErr: true,
			wantCall:         true,
		},
		{
			name: "eleven organizations are sorted and capped",
			payload: `{"organizations":[
				{"id":"org-11","name":"Kilo"},{"id":"org-1","name":"Alpha"},
				{"id":"org-10","name":"Juliet"},{"id":"org-2","name":"Bravo"},
				{"id":"org-9","name":"India"},{"id":"org-3","name":"Charlie"},
				{"id":"org-8","name":"Hotel"},{"id":"org-4","name":"Delta"},
				{"id":"org-7","name":"Golf"},{"id":"org-5","name":"Echo"},
				{"id":"org-6","name":"Foxtrot"}
			]}`,
			wantExactErr: "the API key can access multiple organizations; set organization_id in the provider configuration or KIMCHI_ORGANIZATION_ID to choose one:\n" +
				"Alpha (id org-1)\nBravo (id org-2)\nCharlie (id org-3)\nDelta (id org-4)\nEcho (id org-5)\n" +
				"Foxtrot (id org-6)\nGolf (id org-7)\nHotel (id org-8)\nIndia (id org-9)\nJuliet (id org-10)\nand 1 more",
			wantCall: true,
		},
		{
			name:    "organization without a name",
			payload: `{"organizations":[{"id":"org-1","name":"One"},{"id":"org-2","name":""}]}`,
			wantExactErr: "the API key can access multiple organizations; set organization_id in the provider configuration or KIMCHI_ORGANIZATION_ID to choose one:\n" +
				"org-2\nOne (id org-1)",
			wantCall: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != "/v1/organizations" {
					t.Errorf("path = %s", r.URL.Path)
				}
				if r.Header.Get("X-API-Key") != "secret" {
					t.Errorf("X-API-Key = %q", r.Header.Get("X-API-Key"))
				}
				if r.Header.Get("User-Agent") != "terraform-provider-kimchi/test" {
					t.Errorf("User-Agent = %q", r.Header.Get("User-Agent"))
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, tc.payload)
			}))
			defer server.Close()

			client := newTestClient(t, server.URL, "secret")
			configured := ""
			if !tc.wantCall {
				configured = "configured"
			}
			id, err := client.ResolveOrganization(context.Background(), configured)
			if tc.wantErr != nil || tc.wantExactErr != "" {
				if err == nil {
					t.Fatal("expected error")
				}
				if tc.wantExactErr != "" && err.Error() != tc.wantExactErr {
					t.Errorf("error = %q, want %q", err, tc.wantExactErr)
				}
				for _, part := range tc.wantErr {
					if !strings.Contains(err.Error(), part) {
						t.Errorf("error %q does not contain %q", err, part)
					}
				}
				var selectionErr *OrganizationSelectionError
				if tc.wantSelectionErr && !errors.As(err, &selectionErr) {
					t.Errorf("error %v is not an *OrganizationSelectionError", err)
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if id != tc.wantID {
				t.Errorf("id = %q, want %q", id, tc.wantID)
			}
			if tc.wantCall && calls.Load() != 1 {
				t.Errorf("calls = %d, want 1", calls.Load())
			}
			if !tc.wantCall && calls.Load() != 0 {
				t.Errorf("calls = %d, want 0", calls.Load())
			}
		})
	}
}

func TestGetRetriesRetryableStatuses(t *testing.T) {
	t.Parallel()

	for _, status := range []int{429, 502, 503, 504} {
		t.Run(fmt.Sprintf("status_%d", status), func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if calls.Add(1) < 3 {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(status)
					_, _ = fmt.Fprint(w, `{"message":"try again"}`)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = fmt.Fprint(w, `{"id":"tpl-1","name":"backend"}`)
			}))
			defer server.Close()

			client := newTestClient(t, server.URL, "secret")
			template, err := client.GetWorkspaceTemplate(context.Background(), "org-1", "tpl-1")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if template.Id == nil || *template.Id != "tpl-1" {
				t.Fatalf("template = %#v", template)
			}
			if calls.Load() != 3 {
				t.Fatalf("calls = %d, want 3", calls.Load())
			}
		})
	}
}

func TestGetRetriesConnectionErrors(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	client := newTestClient(t, "http://127.0.0.1:1", "secret")
	client.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("connection refused")
	})

	_, err := client.GetWorkspaceTemplate(context.Background(), "org-1", "tpl-1")
	if err == nil {
		t.Fatal("expected error")
	}
	if calls.Load() != maxAttempts {
		t.Fatalf("calls = %d, want %d", calls.Load(), maxAttempts)
	}
}

func TestRetryStopsOnContextCancellation(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	client := newTestClient(t, "http://127.0.0.1:1", "secret")
	client.retryBaseDelay = 100 * time.Millisecond
	client.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, errors.New("connection refused")
	})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	_, err := client.GetWorkspaceTemplate(ctx, "org-1", "tpl-1")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("cancellation took too long: %v", elapsed)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestWritesAreNotRetried(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		call func(*Client) error
	}{
		{
			name: "create",
			call: func(c *Client) error {
				_, err := c.CreateWorkspaceTemplate(context.Background(), "org-1", WorkspaceTemplate{})
				return err
			},
		},
		{
			name: "update",
			call: func(c *Client) error {
				_, err := c.UpdateWorkspaceTemplate(context.Background(), "org-1", "tpl-1", WorkspaceTemplate{})
				return err
			},
		},
		{
			name: "delete",
			call: func(c *Client) error {
				return c.DeleteWorkspaceTemplate(context.Background(), "org-1", "tpl-1")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = fmt.Fprint(w, `{"message":"unavailable"}`)
			}))
			defer server.Close()

			client := newTestClient(t, server.URL, "secret")
			err := tc.call(client)
			if err == nil {
				t.Fatal("expected error")
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("error = %v, want APIError 503", err)
			}
			if calls.Load() != 1 {
				t.Fatalf("calls = %d, want 1", calls.Load())
			}
		})
	}
}

func TestAPIErrorParsingAndRedaction(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprint(w, `{"message":"bad secret-key","fieldViolations":[{"field":"spec.cpu","description":"too small secret-key"}]}`)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, "secret-key")
	_, err := client.CreateWorkspaceTemplate(context.Background(), "org-1", WorkspaceTemplate{})
	if err == nil {
		t.Fatal("expected error")
	}

	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %T, want *APIError", err)
	}
	if apiErr.Message != "bad [redacted]" {
		t.Errorf("message = %q", apiErr.Message)
	}
	if len(apiErr.FieldViolations) != 1 || apiErr.FieldViolations[0].Field != "spec.cpu" {
		t.Fatalf("violations = %#v", apiErr.FieldViolations)
	}
	if strings.Contains(apiErr.Error(), "secret-key") {
		t.Fatalf("API key leaked in error: %s", apiErr.Error())
	}
}

func TestClientHasRequestTimeout(t *testing.T) {
	t.Parallel()

	client := newTestClient(t, "http://127.0.0.1:1", "secret")
	if client.http.Timeout <= 0 {
		t.Fatal("http client has no timeout")
	}
}

func TestDeleteAcceptsEmptyBody(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, "secret")
	if err := client.DeleteWorkspaceTemplate(context.Background(), "org-1", "tpl-1"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
}
