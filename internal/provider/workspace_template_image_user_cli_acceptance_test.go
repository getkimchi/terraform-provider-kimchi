package provider

import (
	"context"
	"strings"
	"testing"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func imageUserTemplateCLIConfig(fake *fakeAPI, image, user string, workspace bool) string {
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name  = "image-template"
  image = ` + quoteHCL(image) + `
` + user + `
}
`
	if workspace {
		config += `
resource "kimchi_workspace" "test" {
  name     = "image workspace"
  template = kimchi_workspace_template.test
}
`
	}
	return config
}

func quoteHCL(value string) string {
	return `"` + strings.ReplaceAll(value, `"`, `\"`) + `"`
}

func requireEmptyTemplateCLIPlan(t *testing.T, cli *workspaceCLI, step string) {
	t.Helper()
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("%s did not settle:\n%s", step, output)
	}
}

func TestAccWorkspaceTemplateCLI_ImageUserLifecycle(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	firstUser := `  image_user = {
    username    = "app"
    uid         = 1000
    gid         = 1000
    home        = "/home/app"
    working_dir = "/home/app/src"
    shell       = "/bin/sh"
  }`
	cli := newWorkspaceCLI(t, imageUserTemplateCLIConfig(fake, testTemplateImage, firstUser, true))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	_, attributes := readTemplateCLIState(t, cli.dir)
	if attributes["image_status"] != "READY" || attributes["image_user"].(map[string]any)["uid"] != float64(1000) {
		t.Fatalf("create state = %#v", attributes)
	}
	posts := workspaceTemplateRequests(fake.recordedRequests(), "POST")
	if len(posts) != 1 {
		t.Fatalf("create POSTs = %d", len(posts))
	}
	createUser := requestJSON(t, posts[0].Body)["spec"].(map[string]any)["imageUser"].(map[string]any)
	if len(createUser) != 6 || createUser["workingDir"] != "/home/app/src" {
		t.Fatalf("create imageUser = %#v", createUser)
	}
	requireEmptyTemplateCLIPlan(t, cli, "create with image_user")
	workspaceBefore := fake.getWorkspace(testWorkspaceID)

	secondUser := `  image_user = {
    username    = "app"
    uid         = 1001
    gid         = 1000
    home        = "/home/app"
    working_dir = "/home/app/src"
    shell       = "/bin/sh"
  }`
	cli.write(imageUserTemplateCLIConfig(fake, testTemplateImage, secondUser, true))
	fake.clearRecordedRequests()
	plan := cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
	normalized := strings.Join(strings.Fields(plan), " ")
	if !strings.Contains(normalized, "change to image_user") || strings.Contains(normalized, "~ image_status") {
		t.Fatalf("user-only plan changed image_status or omitted its warning:\n%s", plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	requests := fake.recordedRequests()
	patches := workspaceTemplateRequests(requests, "PATCH")
	if len(patches) != 1 {
		t.Fatalf("user update PATCHes = %d", len(patches))
	}
	patchedUser := requestJSON(t, patches[0].Body)["spec"].(map[string]any)["imageUser"].(map[string]any)
	if patchedUser["uid"] != float64(1001) {
		t.Fatalf("updated imageUser = %#v", patchedUser)
	}
	lastPatch := -1
	for index, request := range requests {
		if request.Method == "PATCH" && strings.Contains(request.Path, "/workspace-templates/") {
			lastPatch = index
		}
	}
	for _, request := range requests[lastPatch+1:] {
		if request.Method == "GET" && strings.Contains(request.Path, "/workspace-templates/") {
			t.Fatalf("user-only update polled the image: %#v", requests)
		}
	}
	for _, method := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		if got := len(workspaceRequests(requests, method)); got != 0 {
			t.Fatalf("user-only change made %d workspace %s requests", got, method)
		}
	}
	workspaceAfter := fake.getWorkspace(testWorkspaceID)
	if workspaceAfter.ImageReference != workspaceBefore.ImageReference || workspaceAfter.Status != workspaceBefore.Status {
		t.Fatalf("existing workspace changed: before = %#v, after = %#v", workspaceBefore, workspaceAfter)
	}
	_, attributes = readTemplateCLIState(t, cli.dir)
	if attributes["image_status"] != "READY" {
		t.Fatalf("user-only update changed image_status: %#v", attributes)
	}
	requireEmptyTemplateCLIPlan(t, cli, "image_user field update")

	cli.write(imageUserTemplateCLIConfig(fake, testTemplateImage, "", true))
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	patches = workspaceTemplateRequests(fake.recordedRequests(), "PATCH")
	if len(patches) != 1 {
		t.Fatalf("user removal PATCHes = %d", len(patches))
	}
	removedUser := requestJSON(t, patches[0].Body)["spec"].(map[string]any)["imageUser"].(map[string]any)
	if len(removedUser) != 0 {
		t.Fatalf("removed imageUser = %#v, want {}", removedUser)
	}
	_, attributes = readTemplateCLIState(t, cli.dir)
	if attributes["image_user"] != nil {
		t.Fatalf("removed image_user in state = %#v", attributes["image_user"])
	}
	requireEmptyTemplateCLIPlan(t, cli, "image_user removal")

	secondImage := "registry.example.com/team/app:2.0"
	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	imageAndUser := `  image_user = { username = "worker", uid = 2000, home = "/home/worker" }`
	cli.write(imageUserTemplateCLIConfig(fake, secondImage, imageAndUser, true))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	_, attributes = readTemplateCLIState(t, cli.dir)
	if attributes["image"] != secondImage || attributes["image_status"] != "READY" || attributes["image_user"].(map[string]any)["uid"] != float64(2000) {
		t.Fatalf("image and user update state = %#v", attributes)
	}
	requireEmptyTemplateCLIPlan(t, cli, "combined image and image_user update")

	failedImage := "registry.example.com/team/app:3.0"
	fake.setTemplateImageStatuses(fakeImageFailed, nil, "image layers are unavailable")
	cli.write(imageUserTemplateCLIConfig(fake, failedImage, imageAndUser, true))
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil || !strings.Contains(output, "Image could not be prepared") || !strings.Contains(output, "image layers are unavailable") {
		t.Fatalf("failed image update = %v\n%s", err, output)
	}
	failedPlan := cli.mustRun("plan", "-no-color", "-input=false")
	normalized = strings.Join(strings.Fields(failedPlan), " ")
	for _, text := range []string{"Warning: Image could not be prepared", "image layers are unavailable", "Workspace template \"image-template\" could not get the image " + failedImage + ". The next apply tries again."} {
		if !strings.Contains(normalized, text) {
			t.Errorf("failed-image plan lacks %q:\n%s", text, failedPlan)
		}
	}

	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	cli.write(imageUserTemplateCLIConfig(fake, testTemplateImage, "", true))
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	patches = workspaceTemplateRequests(fake.recordedRequests(), "PATCH")
	if len(patches) != 1 {
		t.Fatalf("rollback PATCHes = %d", len(patches))
	}
	rollbackUser := requestJSON(t, patches[0].Body)["spec"].(map[string]any)["imageUser"].(map[string]any)
	if len(rollbackUser) != 0 {
		t.Fatalf("rollback imageUser = %#v, want {}", rollbackUser)
	}
	_, attributes = readTemplateCLIState(t, cli.dir)
	if attributes["image"] != testTemplateImage || attributes["image_status"] != "READY" || attributes["image_user"] != nil {
		t.Fatalf("rollback state = %#v", attributes)
	}
	requireEmptyTemplateCLIPlan(t, cli, "rollback without image_user")
}

func TestAccWorkspaceTemplateCLI_ImageUserOnlyChangeWaitsForImage(t *testing.T) {
	t.Parallel()
	for _, priorStatus := range []string{"FAILED", "IMPORTING"} {
		t.Run(priorStatus, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.setTemplateImageStatuses(fakeImageReady, nil, "")
			firstUser := "  image_user = { username = \"first\" }\n  timeouts = { update = \"1s\" }"
			secondUser := "  image_user = { username = \"second\" }\n  timeouts = { update = \"1s\" }"
			secondImage := "registry.example.com/team/app:2.0"
			cli := newWorkspaceCLI(t, imageUserTemplateCLIConfig(fake, testTemplateImage, firstUser, false))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

			fakeStatus := fakeImageFailed
			following := []string(nil)
			if priorStatus == "IMPORTING" {
				fakeStatus = fakeImageImporting
				following = repeatedWorkspaceStatus(fakeImageImporting, 1000)
			}
			fake.setTemplateImageStatuses(fakeStatus, following, "image preparation stopped")
			cli.write(imageUserTemplateCLIConfig(fake, secondImage, firstUser, false))
			if output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false"); err == nil {
				t.Fatalf("update with %s image succeeded:\n%s", priorStatus, output)
			}
			_, attributes := readTemplateCLIState(t, cli.dir)
			if attributes["image_status"] != priorStatus {
				t.Fatalf("first update state = %#v", attributes)
			}

			fake.setTemplateImageStatuses(fakeImageImporting, []string{fakeImageImporting, fakeImageReady}, "")
			cli.write(imageUserTemplateCLIConfig(fake, secondImage, secondUser, false))
			plan := cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
			wantChange := `~ image_status = "` + priorStatus + `" -> (known after apply)`
			if !strings.Contains(strings.Join(strings.Fields(plan), " "), wantChange) {
				t.Errorf("image_user-only plan lacks %q:\n%s", wantChange, plan)
			}
			if priorStatus == "IMPORTING" {
				template := fake.getTemplate(testTemplateID)
				template.ImageStatusScript = []string{fakeImageImporting, fakeImageReady}
				fake.setTemplate(template)
			}
			fake.clearRecordedRequests()
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
			requests := fake.recordedRequests()
			if got := len(workspaceTemplateRequests(requests, "PATCH")); got != 1 {
				t.Fatalf("image_user-only update PATCHes = %d", got)
			}
			if got := len(workspaceTemplateRequests(requests, "GET")); got != 2 {
				t.Fatalf("image_user-only update image polls = %d, want 2", got)
			}
			_, attributes = readTemplateCLIState(t, cli.dir)
			if attributes["image_status"] != "READY" || attributes["image_user"].(map[string]any)["username"] != "second" {
				t.Fatalf("image_user-only update state = %#v", attributes)
			}
			requireEmptyTemplateCLIPlan(t, cli, priorStatus+" image_user-only update")
		})
	}
}

func TestAccWorkspaceTemplateCLI_ImageUserExternalChangeAndImport(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	configured := `  image_user = { username = "app", uid = 1000, home = "/home/app" }`
	cli := newWorkspaceCLI(t, imageUserTemplateCLIConfig(fake, testTemplateImage, "", false))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	externalUID := int32(3000)
	template := fake.getTemplate(testTemplateID)
	template.ImageUser = &kimchiapi.ImageUser{Uid: &externalUID}
	fake.setTemplate(template)
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, "image_user") || !strings.Contains(plan, "3000") {
		t.Fatalf("external image_user change is missing from plan:\n%s", plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requireEmptyTemplateCLIPlan(t, cli, "external image_user correction")

	cli.write(imageUserTemplateCLIConfig(fake, testTemplateImage, configured, false))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requireEmptyTemplateCLIPlan(t, cli, "configured image_user before import")

	cli.mustRun("state", "rm", testResourceAddress)
	cli.mustRun("import", "-no-color", "-input=false", testResourceAddress, testTemplateID)
	_, attributes := readTemplateCLIState(t, cli.dir)
	if attributes["image_user"].(map[string]any)["uid"] != float64(1000) {
		t.Fatalf("imported image_user = %#v", attributes["image_user"])
	}
	requireEmptyTemplateCLIPlan(t, cli, "image_user import")
}

func TestAccWorkspaceTemplateCLI_FailedImageReadWarning(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, imageUserTemplateCLIConfig(fake, testTemplateImage, "", false))
	fake.setTemplateImageStatuses(fakeImageFailed, nil, "image layers are unavailable")
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil {
		t.Fatalf("failed create succeeded:\n%s", output)
	}
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	normalized := strings.Join(strings.Fields(plan), " ")
	for _, text := range []string{"Warning: Image could not be prepared", "image layers are unavailable", "Workspace template \"image-template\" could not get the image " + testTemplateImage + ". The next apply tries again."} {
		if !strings.Contains(normalized, text) {
			t.Errorf("failed-image plan lacks %q:\n%s", text, plan)
		}
	}
}
