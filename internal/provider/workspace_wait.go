package provider

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

// waitUntilReady requires two consecutive ready observations so one transient
// ACTIVE response cannot finish creation before startup has settled.
func (r *workspaceResource) waitUntilReady(ctx context.Context, name, id string, creating bool) (*kimchiapi.Workspace, error) {
	lastStatus := "UNKNOWN"
	var lastErr error
	readyAnswers := 0

	for {
		workspace, err := r.nextWorkspaceAnswer(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				return nil, workspaceWaitError(ctx, name, id, lastStatus, lastErr, creating)
			}
			lastErr = err
			readyAnswers = 0
			status := workspaceErrorStatus(err)
			if status == http.StatusNotFound || status == http.StatusUnauthorized || status == http.StatusForbidden {
				return nil, fmt.Errorf("workspace %q (%s) cannot become ready: %w", name, id, err)
			}
			continue
		}
		lastErr = nil

		status := workspaceStatus(workspace)
		lastStatus = status
		switch status {
		case "ACTIVE", "SUSPENDED":
			readyAnswers++
			if readyAnswers == 2 {
				return workspace, nil
			}
		case "TERMINATED", "ARCHIVED", "DELETING":
			return nil, fmt.Errorf("workspace %q (%s) cannot become ready because its status is %s", name, id, status)
		default:
			readyAnswers = 0
		}
	}
}

// waitUntilRestartReady does not mistake the API's initial ACTIVE answers for
// a completed restart. The bounded fallback avoids waiting forever when the
// status stream does not expose the transition.
func (r *workspaceResource) waitUntilRestartReady(ctx context.Context, name, id string) (*kimchiapi.Workspace, bool, error) {
	lastStatus := "UNKNOWN"
	var lastErr error
	for activeAnswers := 0; ; {
		workspace, err := r.nextWorkspaceAnswer(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				return nil, true, workspaceWaitError(ctx, name, id, lastStatus, lastErr, false)
			}
			lastErr = err
			status := workspaceErrorStatus(err)
			if status == http.StatusNotFound || status == http.StatusUnauthorized || status == http.StatusForbidden {
				return nil, true, fmt.Errorf("workspace %q (%s) cannot become ready: %w", name, id, err)
			}
			continue
		}
		lastErr = nil
		lastStatus = workspaceStatus(workspace)
		if lastStatus == "ACTIVE" {
			activeAnswers++
			if activeAnswers >= defaultRestartActiveAnswers {
				return workspace, false, nil
			}
			continue
		}
		if lastStatus == "TERMINATED" || lastStatus == "ARCHIVED" || lastStatus == "DELETING" {
			return nil, true, fmt.Errorf("workspace %q (%s) cannot become ready because its status is %s", name, id, lastStatus)
		}
		ready, err := r.waitUntilReady(ctx, name, id, false)
		return ready, true, err
	}
}

func (r *workspaceResource) nextWorkspaceAnswer(ctx context.Context, id string) (*kimchiapi.Workspace, error) {
	timer := time.NewTimer(r.pollInterval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
	}
	return r.client.GetWorkspace(ctx, r.organizationID, id)
}

func workspaceStatus(workspace *kimchiapi.Workspace) string {
	if workspace == nil || workspace.Status == nil {
		return "UNKNOWN"
	}
	return string(*workspace.Status)
}

func workspaceWaitError(ctx context.Context, name, id, lastStatus string, lastErr error, creating bool) error {
	deadlineExceeded := errors.Is(ctx.Err(), context.DeadlineExceeded)
	if !deadlineExceeded && !creating {
		return fmt.Errorf("stopped waiting for workspace %q (%s): %w", name, id, ctx.Err())
	}

	var detail strings.Builder
	if deadlineExceeded {
		fmt.Fprintf(&detail, "workspace %q (%s) did not become ready before the deadline; last status was %s", name, id, lastStatus)
		if lastErr != nil {
			fmt.Fprintf(&detail, "; last error: %v", lastErr)
		}
		detail.WriteString(". The Logs tab of the workspace in the Kimchi console shows what it was doing")
	} else {
		fmt.Fprintf(&detail, "stopped waiting for workspace %q (%s): %v", name, id, ctx.Err())
	}
	if creating {
		detail.WriteString(". The workspace still exists. Terraform marked it as tainted and the next apply replaces it. Run `terraform untaint <address>` to keep it if it turns out fine")
	} else {
		detail.WriteString(". The workspace still exists; run Terraform again to check its current status")
	}
	return errors.New(detail.String())
}
