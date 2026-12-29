package provider

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestFakeImageRegistrySemantics(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	client, err := kimchiapi.New(fake.server.URL, "test-key", "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	name, host, username, token := " Company ", "docker.io", " robot ", " token "
	created, err := client.CreateImageRegistry(ctx, "org1", kimchiapi.ImageRegistry{Name: &name, Host: &host, Username: &username, Token: &token})
	if err != nil || created.Name == nil || *created.Name != "Company" || created.Host == nil || *created.Host != "index.docker.io" || created.Token != nil {
		t.Fatalf("create = %#v, %v", created, err)
	}
	if created.UpdateTime == nil || created.UpdateTime.Format(time.RFC3339Nano) != testImageRegistryCreateResponseTime {
		t.Fatalf("create updateTime = %v", created.UpdateTime)
	}
	id := *created.Id
	original := fake.getImageRegistry(id)
	if original.UpdateTime != testImageRegistryStoredUpdateTime {
		t.Fatalf("stored updateTime = %q", original.UpdateTime)
	}

	updated, err := client.UpdateImageRegistry(ctx, "org1", id, kimchiapi.ImageRegistry{Name: created.Name})
	if err != nil || updated.UpdateTime == nil || updated.UpdateTime.Format(time.RFC3339Nano) != original.UpdateTime {
		t.Fatalf("no-op PATCH changed updateTime: %#v, %v", updated, err)
	}
	updated, err = client.UpdateImageRegistry(ctx, "org1", id, kimchiapi.ImageRegistry{Token: &token})
	if err != nil || updated.UpdateTime == nil || updated.UpdateTime.Format(time.RFC3339Nano) == original.UpdateTime || fake.getImageRegistry(id).Token != "token" {
		t.Fatalf("same-token PATCH did not save: %#v, %v", updated, err)
	}
	afterSameToken := fake.getImageRegistry(id).UpdateTime

	fake.setImageRegistryRejectCredentials(true)
	otherName, otherUsername := "changed must not save", "other"
	_, err = client.UpdateImageRegistry(ctx, "org1", id, kimchiapi.ImageRegistry{Name: &otherName, Username: &otherUsername})
	if apiErrorStatus(err) != http.StatusBadRequest {
		t.Fatalf("credential refusal = %v", err)
	}
	afterRefusal := fake.getImageRegistry(id)
	if afterRefusal.Name != original.Name || afterRefusal.Username != original.Username || afterRefusal.UpdateTime != afterSameToken {
		t.Fatalf("failed login changed registry: %#v", afterRefusal)
	}
	if got := len(fake.imageRegistries); got != 1 {
		t.Fatalf("registry count = %d", got)
	}

	fake.setImageRegistryRejectCredentials(false)
	otherHost := "other.example.com"
	_, err = client.CreateImageRegistry(ctx, "org1", kimchiapi.ImageRegistry{Name: &otherName, Host: &otherHost, Username: &username, Token: &token})
	if err != nil {
		t.Fatal(err)
	}
	upperName := "COMPANY"
	_, err = client.CreateImageRegistry(ctx, "org1", kimchiapi.ImageRegistry{Name: &upperName, Host: &host, Username: &username, Token: &token})
	if apiErrorStatus(err) != http.StatusConflict {
		t.Fatalf("case-insensitive duplicate error = %v", err)
	}
	if got := len(fake.imageRegistries); got != 2 {
		t.Fatalf("duplicate was saved; count = %d", got)
	}
}
