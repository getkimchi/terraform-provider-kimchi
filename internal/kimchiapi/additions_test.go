package kimchiapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRequestsRejectRedirectsWithoutForwardingKey(t *testing.T) {
	var redirectedCalls atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectedCalls.Add(1)
		if key := r.Header.Get("X-API-Key"); key != "" {
			t.Errorf("redirected request received API key %q", key)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"id":"tpl-1","name":"template"}`)
	}))
	defer target.Close()

	responseBody := ""
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", target.URL)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTemporaryRedirect)
		_, _ = fmt.Fprint(w, responseBody)
	}))
	defer redirect.Close()

	calls := map[string]func(*Client) error{
		"organizations": func(c *Client) error {
			_, err := c.ResolveOrganization(context.Background(), "")
			return err
		},
		"create": func(c *Client) error {
			_, err := c.CreateWorkspaceTemplate(context.Background(), "org1", WorkspaceTemplate{})
			return err
		},
		"get": func(c *Client) error {
			_, err := c.GetWorkspaceTemplate(context.Background(), "org1", "tpl-1")
			return err
		},
		"update": func(c *Client) error {
			_, err := c.UpdateWorkspaceTemplate(context.Background(), "org1", "tpl-1", WorkspaceTemplate{})
			return err
		},
		"delete": func(c *Client) error {
			return c.DeleteWorkspaceTemplate(context.Background(), "org1", "tpl-1")
		},
	}

	for _, response := range []struct {
		name string
		body string
	}{
		{name: "without_body"},
		{name: "with_body", body: "not-json"},
	} {
		t.Run(response.name, func(t *testing.T) {
			responseBody = response.body
			for name, call := range calls {
				t.Run(name, func(t *testing.T) {
					before := redirectedCalls.Load()
					client := newTestClient(t, redirect.URL, "redirect-secret")
					err := call(client)
					if err == nil || !strings.Contains(err.Error(), "answered with a redirect") || !strings.Contains(err.Error(), "api_url may be wrong") {
						t.Fatalf("error = %v, want redirect and api_url guidance", err)
					}
					if strings.Contains(err.Error(), "redirect-secret") {
						t.Fatalf("API key leaked in error: %v", err)
					}
					if got := redirectedCalls.Load() - before; got != 0 {
						t.Fatalf("redirect target received %d requests, want 0", got)
					}
				})
			}
		})
	}
}

func TestEveryRedirectStatusIsAnError(t *testing.T) {
	for _, status := range []int{300, 301, 302, 303, 307, 308} {
		t.Run(fmt.Sprintf("status_%d", status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(status)
			}))
			defer server.Close()

			client := newTestClient(t, server.URL, "secret")
			_, err := client.GetWorkspaceTemplate(context.Background(), "org1", "tpl-1")
			if err == nil || !strings.Contains(err.Error(), fmt.Sprintf("redirect (status %d)", status)) {
				t.Fatalf("error = %v, want redirect status %d", err, status)
			}
		})
	}
}

func TestResponseBodyTransportLimit(t *testing.T) {
	for _, tc := range []struct {
		name     string
		bodySize int
		wantErr  bool
	}{
		{name: "at_limit", bodySize: maxResponseBodySize},
		{name: "over_limit", bodySize: maxResponseBodySize + 1, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := responsePolicyTransport{base: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(strings.Repeat("x", tc.bodySize))),
				}, nil
			})}

			resp, err := transport.RoundTrip(&http.Request{})
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "response is larger than the 10 MiB limit") {
					t.Fatalf("error = %v, want explicit body limit error", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if len(body) != maxResponseBodySize {
				t.Fatalf("read %d bytes, want limit %d", len(body), maxResponseBodySize)
			}
		})
	}
}

func TestEveryCallRejectsOversizedBodies(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, strings.Repeat("x", maxResponseBodySize+4096))
	}))
	defer server.Close()

	requestCalls := map[string]func(*Client) error{
		"organizations": func(c *Client) error {
			_, err := c.ResolveOrganization(context.Background(), "")
			return err
		},
		"create": func(c *Client) error {
			_, err := c.CreateWorkspaceTemplate(context.Background(), "org1", WorkspaceTemplate{})
			return err
		},
		"get": func(c *Client) error {
			_, err := c.GetWorkspaceTemplate(context.Background(), "org1", "tpl-1")
			return err
		},
		"update": func(c *Client) error {
			_, err := c.UpdateWorkspaceTemplate(context.Background(), "org1", "tpl-1", WorkspaceTemplate{})
			return err
		},
		"delete": func(c *Client) error {
			return c.DeleteWorkspaceTemplate(context.Background(), "org1", "tpl-1")
		},
	}

	for name, call := range requestCalls {
		t.Run(name, func(t *testing.T) {
			before := calls.Load()
			client := newTestClient(t, server.URL, "secret")
			err := call(client)
			if err == nil || !strings.Contains(err.Error(), "response is larger than the 10 MiB limit") {
				t.Fatalf("error = %v, want explicit body limit error", err)
			}
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				t.Fatalf("error = %v, must not be parsed as an API error", err)
			}
			if got := calls.Load() - before; got != 1 {
				t.Fatalf("oversized response caused %d requests, want 1", got)
			}
		})
	}
}

func TestJSONErrorTextIsLimited(t *testing.T) {
	client := newTestClient(t, "http://127.0.0.1:1", "secret")
	body := []byte(fmt.Sprintf(`{"message":%q,"fieldViolations":[{"field":%q,"description":%q}]}`,
		strings.Repeat("m", maxServerTextSize+100),
		strings.Repeat("f", maxServerTextSize+100),
		strings.Repeat("d", maxServerTextSize+100),
	))
	err := client.apiError(http.StatusBadRequest, body)
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %T, want *APIError", err)
	}
	if len(apiErr.Message) != maxServerTextSize || len(apiErr.FieldViolations) != 1 ||
		len(apiErr.FieldViolations[0].Field) != maxServerTextSize || len(apiErr.FieldViolations[0].Description) != maxServerTextSize {
		t.Fatalf("server text was not limited to %d bytes", maxServerTextSize)
	}
}

func TestIDsAreValidatedBeforeRequests(t *testing.T) {
	var transportCalls atomic.Int32
	client := newTestClient(t, "http://127.0.0.1:1", "secret")
	client.http.Transport = roundTripFunc(func(*http.Request) (*http.Response, error) {
		transportCalls.Add(1)
		return nil, errors.New("request must not be sent")
	})

	calls := map[string]func() error{
		"configured organization empty": func() error {
			_, err := client.ResolveOrganization(context.Background(), "")
			return err
		},
		"configured organization invalid": func() error {
			_, err := client.ResolveOrganization(context.Background(), "bad/org")
			return err
		},
		"create organization invalid": func() error {
			_, err := client.CreateWorkspaceTemplate(context.Background(), "bad/org", WorkspaceTemplate{})
			return err
		},
		"get organization invalid": func() error {
			_, err := client.GetWorkspaceTemplate(context.Background(), "bad/org", "tpl-1")
			return err
		},
		"get template empty": func() error {
			_, err := client.GetWorkspaceTemplate(context.Background(), "org1", "")
			return err
		},
		"get template invalid": func() error {
			_, err := client.GetWorkspaceTemplate(context.Background(), "org1", "tpl/1")
			return err
		},
		"update template invalid": func() error {
			_, err := client.UpdateWorkspaceTemplate(context.Background(), "org1", "tpl/1", WorkspaceTemplate{})
			return err
		},
		"delete template empty": func() error {
			return client.DeleteWorkspaceTemplate(context.Background(), "org1", "")
		},
	}

	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			before := transportCalls.Load()
			err := call()
			if name == "configured organization empty" {
				if err == nil || transportCalls.Load() != before+maxAttempts {
					t.Fatalf("empty configured organization means lookup: err = %v, calls = %d", err, transportCalls.Load()-before)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), "must be non-empty and contain only letters, digits, '-' and '_'") {
				t.Fatalf("error = %v, want ID validation", err)
			}
			if got := transportCalls.Load() - before; got != 0 {
				t.Fatalf("invalid ID caused %d requests, want 0", got)
			}
		})
	}

	for _, valid := range []string{"a", "ORG-1_name", "123"} {
		if err := ValidateID("id", valid); err != nil {
			t.Errorf("ValidateID(%q) = %v", valid, err)
		}
	}
}
