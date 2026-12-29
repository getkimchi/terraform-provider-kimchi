package kimchiapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestWorkspaceTemplateWritesUseLongClientAndAreNotRepeated(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"message":"unavailable"}`))
	}))
	defer server.Close()

	client := newTestClient(t, server.URL, "secret")
	var shortCalls, longCalls atomic.Int32
	client.http.Transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
		shortCalls.Add(1)
		return http.DefaultTransport.RoundTrip(request)
	})
	client.writeHTTP.Transport = roundTripFunc(func(request *http.Request) (*http.Response, error) {
		longCalls.Add(1)
		return http.DefaultTransport.RoundTrip(request)
	})

	_, _ = client.CreateWorkspaceTemplate(context.Background(), "org1", WorkspaceTemplate{})
	_, _ = client.UpdateWorkspaceTemplate(context.Background(), "org1", "00000000-0000-0000-0000-000000000001", WorkspaceTemplate{})
	if shortCalls.Load() != 0 || longCalls.Load() != 2 {
		t.Fatalf("short client calls = %d, long client calls = %d, want 0 and 2", shortCalls.Load(), longCalls.Load())
	}
}
