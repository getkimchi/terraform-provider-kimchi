package kimchiapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkspaceWritesHaveTwoMinuteClientLimit(t *testing.T) {
	t.Parallel()
	client := newTestClient(t, "http://127.0.0.1:1", "secret")
	if client.writeHTTP.Timeout != 2*time.Minute {
		t.Fatalf("workspace write timeout = %v, want 2m", client.writeHTTP.Timeout)
	}
}

func TestWorkspaceWriteHonorsEarlierCallerDeadline(t *testing.T) {
	t.Parallel()
	requestStarted := make(chan struct{})
	releaseHandler := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		<-releaseHandler
	}))
	defer server.Close()
	defer close(releaseHandler)
	client := newTestClient(t, server.URL, "secret")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	_, err := client.CreateWorkspace(ctx, "org1", Workspace{})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("error = %v, want caller's deadline", err)
	}
	select {
	case <-requestStarted:
	default:
		t.Fatal("deadline ended the call before the request started")
	}
}

func TestWorkspaceWritesAreNotRetried(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		call func(*Client) error
	}{
		{name: "create", call: func(c *Client) error {
			_, err := c.CreateWorkspace(context.Background(), "org1", Workspace{})
			return err
		}},
		{name: "rename", call: func(c *Client) error {
			_, err := c.RenameWorkspace(context.Background(), "org1", "10000000-0000-0000-0000-000000000001", "name")
			return err
		}},
		{name: "patch", call: func(c *Client) error {
			_, err := c.UpdateWorkspace(context.Background(), "org1", "10000000-0000-0000-0000-000000000001", UpdateWorkspaceRequest{})
			return err
		}},
		{name: "delete", call: func(c *Client) error {
			return c.DeleteWorkspace(context.Background(), "org1", "10000000-0000-0000-0000-000000000001", false)
		}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"message":"unavailable"}`))
			}))
			defer server.Close()
			client := newTestClient(t, server.URL, "secret")
			err := test.call(client)
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("error = %v, want API 503", err)
			}
			if calls.Load() != 1 {
				t.Fatalf("request was sent %d times, want 1", calls.Load())
			}
		})
	}
}
