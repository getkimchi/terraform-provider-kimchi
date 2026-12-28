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

func TestWorkspaceReadsDecodePublishedJSON(t *testing.T) {
	t.Parallel()
	const workspaceAnswer = `{
		"id":"10000000-0000-0000-0000-000000000001",
		"organizationId":"org1",
		"description":"Backend development",
		"templateId":"00000000-0000-0000-0000-000000000001",
		"templateName":"backend",
		"clientType":"harness",
		"status":"ACTIVE",
		"uri":"wss://workspace.example.test",
		"cluster":"cluster-1",
		"creatorId":"20000000-0000-0000-0000-000000000001",
		"createTime":"2026-12-28T08:00:00.123456789Z",
		"purgeTime":"2027-01-28T08:00:00.123456789Z",
		"hostIdentityPublicKey":"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIHdvcmtzcGFjZS1ob3N0LWtleQ==",
		"idleTimeout":"3600s",
		"archiveRetention":"7200s",
		"options":{"agentApiKey":"example-agent-key"},
		"secretReferences":{"secrets":{"mappings":{"TOKEN":"30000000-0000-0000-0000-000000000001"}}},
		"spec":{
			"dependencies":["jq","node@22"],
			"egressPolicy":{"allowed":["packages.example:443"],"denied":["blocked.example:443"],"denyByDefault":true},
			"files":{".config/settings.toml":"enabled = true\n"},
			"initScript":"#!/bin/sh\necho ready\n",
			"resources":{"cpu":"2000m","memory":"8Gi","pvcSize":"20Gi"},
			"secretMappings":{"TOKEN":"30000000-0000-0000-0000-000000000001"},
			"secretMappingsSet":true,
			"snapshotId":"snapshot-1"
		}
	}`
	const templateAnswer = `{
		"id":"00000000-0000-0000-0000-000000000001",
		"organizationId":"org1",
		"name":"backend",
		"description":"Backend development",
		"createdBy":"20000000-0000-0000-0000-000000000001",
		"updatedBy":"20000000-0000-0000-0000-000000000002",
		"createTime":"2026-12-28T08:00:00.123456789Z",
		"updateTime":"2026-12-28T09:00:00.123456789Z",
		"spec":{
			"archiveRetention":"3600s",
			"dependencies":["jq","node@22"],
			"egressPolicy":{"allowed":["packages.example:443"],"denied":["blocked.example:443"],"denyByDefault":true},
			"files":{".config/settings.toml":"enabled = true\n"},
			"initScript":"#!/bin/sh\necho ready\n",
			"resources":{"cpu":"2000m","memory":"8Gi","pvcSize":"20Gi"}
		}
	}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var answer string
		switch r.URL.Path {
		case "/ai-optimizer/v1beta/organizations/org1/workspaces/10000000-0000-0000-0000-000000000001":
			answer = workspaceAnswer
		case "/ai-optimizer/v1beta/organizations/org1/workspace-templates/00000000-0000-0000-0000-000000000001":
			answer = templateAnswer
		case "/ai-optimizer/v1beta/organizations/org1/workspaces/10000000-0000-0000-0000-000000000002":
			answer = `{"id":"10000000-0000-0000-0000-000000000002","status":"FUTURE_STATUS","unknownFutureField":{"enabled":true}}`
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(answer))
	}))
	defer server.Close()
	client := newTestClient(t, server.URL, "secret")

	workspace, err := client.GetWorkspace(context.Background(), "org1", "10000000-0000-0000-0000-000000000001")
	if err != nil {
		t.Fatalf("get workspace: %v", err)
	}
	wantedCreateTime := time.Date(2026, 12, 28, 8, 0, 0, 123456789, time.UTC)
	if workspace.CreateTime == nil || !workspace.CreateTime.Equal(wantedCreateTime) {
		t.Errorf("workspace createTime = %v, want %v", workspace.CreateTime, wantedCreateTime)
	}
	if workspace.Options == nil || workspace.Options.AgentApiKey == nil || *workspace.Options.AgentApiKey != "example-agent-key" {
		t.Errorf("workspace options = %#v", workspace.Options)
	}
	if workspace.SecretReferences == nil || workspace.SecretReferences.Secrets == nil || workspace.SecretReferences.Secrets.Mappings == nil || (*workspace.SecretReferences.Secrets.Mappings)["TOKEN"] != "30000000-0000-0000-0000-000000000001" {
		t.Errorf("workspace secret references = %#v", workspace.SecretReferences)
	}
	if workspace.Spec == nil || workspace.Spec.Resources == nil || workspace.Spec.Resources.Memory == nil || *workspace.Spec.Resources.Memory != "8Gi" {
		t.Errorf("workspace resources = %#v", workspace.Spec)
	}
	if workspace.ArchiveRetention == nil || *workspace.ArchiveRetention != "7200s" {
		t.Errorf("workspace archiveRetention = %v", workspace.ArchiveRetention)
	}

	template, err := client.GetWorkspaceTemplate(context.Background(), "org1", "00000000-0000-0000-0000-000000000001")
	if err != nil {
		t.Fatalf("get workspace template: %v", err)
	}
	if template.UpdateTime == nil || template.UpdateTime.Nanosecond() != 123456789 {
		t.Errorf("template updateTime = %v", template.UpdateTime)
	}
	if template.Spec == nil || template.Spec.Resources == nil || template.Spec.Resources.Cpu == nil || *template.Spec.Resources.Cpu != "2000m" {
		t.Errorf("template resources = %#v", template.Spec)
	}
	if template.Spec == nil || template.Spec.ArchiveRetention == nil || *template.Spec.ArchiveRetention != "3600s" {
		t.Errorf("template archiveRetention = %#v", template.Spec)
	}

	unknown, err := client.GetWorkspace(context.Background(), "org1", "10000000-0000-0000-0000-000000000002")
	if err != nil {
		t.Fatalf("get workspace with future values: %v", err)
	}
	if unknown.Status == nil || *unknown.Status != WorkspaceStatus("FUTURE_STATUS") {
		t.Errorf("future workspace status = %v", unknown.Status)
	}
}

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
