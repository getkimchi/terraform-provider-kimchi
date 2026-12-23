package provider

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestWorkspaceWaitErrorDeadlineMentionsConsoleLogs(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()

	err := workspaceWaitError(ctx, "x", "id", "INITIALIZING", errors.New("last read failed"), false)
	expected := `workspace "x" (id) did not become ready before the deadline; last status was INITIALIZING; last error: last read failed. The Logs tab of the workspace in the Kimchi console shows what it was doing. The workspace still exists; run Terraform again to check its current status`
	if err.Error() != expected {
		t.Fatalf("wait error = %q, want %q", err, expected)
	}
}
