package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testTemplateID = "00000000-0000-0000-0000-000000000001"
const testTemplateID2 = "00000000-0000-0000-0000-000000000002"

type templateCLIState struct {
	Version   int `json:"version"`
	Resources []struct {
		Type      string `json:"type"`
		Instances []struct {
			Status     string         `json:"status"`
			Attributes map[string]any `json:"attributes"`
		} `json:"instances"`
	} `json:"resources"`
}

func readTemplateCLIState(t *testing.T, dir string) (string, map[string]any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "terraform.tfstate"))
	if err != nil {
		t.Fatal(err)
	}
	var state templateCLIState
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	for _, stateResource := range state.Resources {
		if stateResource.Type == "kimchi_workspace_template" && len(stateResource.Instances) == 1 {
			return stateResource.Instances[0].Status, stateResource.Instances[0].Attributes
		}
	}
	t.Fatal("workspace template is missing from state")
	return "", nil
}

func workspaceTemplateRequests(requests []fakeRecordedRequest, method string) []fakeRecordedRequest {
	var result []fakeRecordedRequest
	for _, request := range requests {
		if request.Method == method && strings.Contains(request.Path, "/workspace-templates") {
			result = append(result, request)
		}
	}
	return result
}

func templateAndWorkspaceImageConfig(fake *fakeAPI, image string) string {
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "test" {
  name = "image-template"
  image = %q
}
resource "kimchi_workspace" "test" {
  name = "image workspace"
  template = kimchi_workspace_template.test
}
`, image)
}

func TestAccWorkspaceTemplateCLI_ImageReadinessOrdersWorkspaceAndIgnoresImageChange(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplateImageStatuses(fakeImageImporting, []string{fakeImageImporting, fakeImageReady}, "")
	cli := newWorkspaceCLI(t, templateAndWorkspaceImageConfig(fake, testTemplateImage))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	requests := fake.recordedRequests()
	if got := len(workspaceTemplateRequests(requests, "POST")); got != 1 {
		t.Fatalf("create POSTs = %d, want 1", got)
	}
	if got := len(workspaceTemplateRequests(requests, "GET")); got != 3 {
		t.Fatalf("template GETs = %d, want two image polls and one workspace template read", got)
	}
	lastTemplateSetup := -1
	workspaceCreate := -1
	for i, request := range requests {
		if (request.Method == "GET" || request.Method == "POST") && strings.Contains(request.Path, "/workspace-templates/") {
			lastTemplateSetup = i
		}
		if request.Method == "POST" && request.Path == "/ai-optimizer/v1beta/organizations/org1/workspaces" {
			workspaceCreate = i
		}
	}
	if workspaceCreate <= lastTemplateSetup {
		t.Fatalf("workspace was created before the image became ready: %#v", requests)
	}
	workspaceBefore := fake.getWorkspace(testWorkspaceID)
	if workspaceBefore == nil || workspaceBefore.ImageReference != testTemplateImage {
		t.Fatalf("workspace image = %#v", workspaceBefore)
	}

	secondImage := "registry.example.com/team/app:2.0"
	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	cli.write(templateAndWorkspaceImageConfig(fake, secondImage))
	fake.clearRecordedRequests()
	plan := cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
	normalized := strings.Join(strings.Fields(plan), " ")
	for _, text := range []string{"Warning: Template change only applies to new workspaces", "change to image", `~ image_status = "READY" -> (known after apply)`} {
		if !strings.Contains(normalized, text) {
			t.Errorf("image plan lacks %q:\n%s", text, plan)
		}
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	requests = fake.recordedRequests()
	if got := len(workspaceTemplateRequests(requests, "PATCH")); got != 1 {
		t.Fatalf("image update PATCHes = %d, want 1", got)
	}
	for _, method := range []string{"POST", "PUT", "PATCH"} {
		if got := len(workspaceRequests(requests, method)); got != 0 {
			t.Fatalf("image-only change made %d workspace %s requests", got, method)
		}
	}
	workspaceAfter := fake.getWorkspace(testWorkspaceID)
	if workspaceAfter == nil || workspaceAfter.ImageReference != testTemplateImage || workspaceAfter.Status != workspaceBefore.Status {
		t.Fatalf("existing workspace changed after image update: before = %#v, after = %#v", workspaceBefore, workspaceAfter)
	}
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("ready image update did not settle:\n%s", next)
	}
}

func TestAccWorkspaceTemplateCLI_CPUOnlyPlanLeavesImageStatusNull(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(cpu string) string {
		return imageTemplateConfig(fake, fmt.Sprintf("  cpu = %q", cpu))
	}
	cli := newWorkspaceCLI(t, config("1"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(config("2"))
	fake.clearRecordedRequests()

	plan := cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
	normalized := strings.Join(strings.Fields(plan), " ")
	if !strings.Contains(normalized, "~ cpu") || strings.Contains(normalized, "image_status") || strings.Contains(normalized, "~ image ") {
		t.Fatalf("CPU-only plan includes image changes:\n%s", plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	requests := fake.recordedRequests()
	patches := workspaceTemplateRequests(requests, "PATCH")
	if len(patches) != 1 || len(workspaceTemplateRequests(requests, "GET")) != 1 {
		t.Fatalf("saved CPU update requests = %#v", requests)
	}
	body := requestJSON(t, patches[0].Body)
	for _, name := range []string{"imageReference", "imageUser"} {
		if _, present := body["spec"].(map[string]any)[name]; present {
			t.Fatalf("image-free PATCH changed %s: %s", name, patches[0].Body)
		}
	}
	if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
		t.Fatalf("CPU-only update did not settle:\n%s", next)
	}
}

func TestAccWorkspaceTemplateCLI_LegacyStateWithoutImageAttributesPlansNoChanges(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, imageTemplateConfig(fake, ""))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	statePath := filepath.Join(cli.dir, "terraform.tfstate")
	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(data, &state); err != nil {
		t.Fatal(err)
	}
	removed := false
	for _, rawResource := range state["resources"].([]any) {
		stateResource := rawResource.(map[string]any)
		if stateResource["type"] != "kimchi_workspace_template" {
			continue
		}
		for _, rawInstance := range stateResource["instances"].([]any) {
			attributes := rawInstance.(map[string]any)["attributes"].(map[string]any)
			for _, name := range []string{"image", "image_user", "image_status", "timeouts"} {
				delete(attributes, name)
			}
			removed = true
		}
	}
	if !removed {
		t.Fatal("no template state to edit")
	}
	data, err = json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if plan := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(plan, "No changes.") {
		t.Fatalf("legacy state has changes:\n%s", plan)
	}
}

func TestAccWorkspaceTemplateCLI_ImageRemovalSendsEmptyReference(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	cli := newWorkspaceCLI(t, imageTemplateConfig(fake, "  image = \""+testTemplateImage+"\""))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(imageTemplateConfig(fake, ""))
	fake.clearRecordedRequests()

	plan := cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
	if !strings.Contains(strings.Join(strings.Fields(plan), " "), `- image_status = "READY" -> null`) {
		t.Fatalf("image removal status is not null:\n%s", plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	patches := workspaceTemplateRequests(fake.recordedRequests(), "PATCH")
	if len(patches) != 1 {
		t.Fatalf("removal PATCHes = %d", len(patches))
	}
	body := requestJSON(t, patches[0].Body)
	if got, present := body["spec"].(map[string]any)["imageReference"]; !present || got != "" {
		t.Fatalf("removal imageReference = %#v, present = %t", got, present)
	}
	_, attributes := readTemplateCLIState(t, cli.dir)
	if image, present := attributes["image"]; present && image != nil {
		t.Fatalf("removed image in state = %#v", image)
	}
	if status := attributes["image_status"]; status != nil {
		t.Fatalf("image_status after removal = %#v", status)
	}
}

func TestAccWorkspaceTemplateCLI_CreateImageFailureSavesTaintedStateAndReplaces(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplateImageStatuses(fakeImageFailed, nil, "")
	cli := newWorkspaceCLI(t, imageTemplateConfig(fake, "  image = \""+testTemplateImage+"\""))
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil {
		t.Fatalf("failed create succeeded:\n%s", output)
	}
	normalizedOutput := strings.Join(strings.Fields(output), " ")
	for _, text := range []string{"Image could not be prepared", "Kimchi gave no reason.", `Workspace template "image-template" was created`, "next apply replaces it", "Run `terraform untaint <address>` to keep it and only try the image again."} {
		if !strings.Contains(normalizedOutput, text) {
			t.Errorf("failed create error lacks %q: %v\n%s", text, err, output)
		}
	}
	status, attributes := readTemplateCLIState(t, cli.dir)
	if status != "tainted" || attributes["id"] != testTemplateID || attributes["image_status"] != "FAILED" || attributes["image"] != testTemplateImage {
		t.Fatalf("failed create state = %s %#v", status, attributes)
	}
	if got := len(workspaceTemplateRequests(fake.recordedRequests(), "POST")); got != 1 {
		t.Fatalf("failed create POSTs = %d", got)
	}
	if got := len(workspaceTemplateRequests(fake.recordedRequests(), "GET")); got != 0 {
		t.Fatalf("immediate FAILED response caused %d GETs", got)
	}

	plan := cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
	if !strings.Contains(strings.Join(strings.Fields(plan), " "), "must be replaced") {
		t.Fatalf("tainted template was not planned for replacement:\n%s", plan)
	}
	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	requests := fake.recordedRequests()
	if got := len(workspaceTemplateRequests(requests, "POST")); got != 1 || len(workspaceTemplateRequests(requests, "DELETE")) != 1 {
		t.Fatalf("replacement requests = %#v", requests)
	}
	_, attributes = readTemplateCLIState(t, cli.dir)
	if attributes["id"] != testTemplateID2 || attributes["image_status"] != "READY" {
		t.Fatalf("replacement state = %#v", attributes)
	}
}

func TestAccWorkspaceTemplateCLI_CreateImageTimeoutKeepsLastStatusAndDoesNotRepeatWrite(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplateImageStatuses(fakeImageImporting, repeatedWorkspaceStatus(fakeImageImporting, 1000), "")
	cli := newWorkspaceCLI(t, imageTemplateConfig(fake, "  image = \""+testTemplateImage+"\"\n  timeouts = { create = \"1s\" }"))
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil {
		t.Fatalf("timed out create succeeded:\n%s", output)
	}
	normalizedOutput := strings.Join(strings.Fields(output), " ")
	for _, text := range []string{"Image is not ready yet", "image-template", "IMPORTING", "was created, but Terraform marked it as tainted", "Raise `timeouts`", "Run `terraform untaint <address>` to keep it; the next apply then waits for the image again."} {
		if !strings.Contains(normalizedOutput, text) {
			t.Errorf("timeout message lacks %q:\n%s", text, output)
		}
	}
	if strings.Contains(normalizedOutput, "only try the image again") {
		t.Errorf("timeout message describes a failed image:\n%s", output)
	}
	status, attributes := readTemplateCLIState(t, cli.dir)
	if status != "tainted" || attributes["image_status"] != "IMPORTING" {
		t.Fatalf("timed out create state saved in = %s %#v", status, attributes)
	}
	if got := len(workspaceTemplateRequests(fake.recordedRequests(), "POST")); got != 1 {
		t.Fatalf("timed out create POSTs = %d", got)
	}

	cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	if got := len(workspaceTemplateRequests(fake.recordedRequests(), "POST")); got != 1 {
		t.Fatalf("replacement after timeout POSTs = %d", got)
	}
}

func TestAccWorkspaceTemplateCLI_UpdateImageFailureSavesStateAndRetriesSameAddress(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, imageTemplateConfig(fake, ""))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setTemplateImageStatuses(fakeImageImporting, []string{fakeImageFailed}, "image layers are unavailable")
	cli.write(imageTemplateConfig(fake, "  image = \""+testTemplateImage+"\""))
	fake.clearRecordedRequests()

	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil || !strings.Contains(output, "Image could not be prepared") || !strings.Contains(output, "image layers are unavailable") {
		t.Fatalf("failed update = %v\n%s", err, output)
	}
	normalizedOutput := strings.Join(strings.Fields(output), " ")
	for _, text := range []string{`Workspace template "image-template" was saved`, "New workspaces keep getting the last image of this template that worked, if there is one.", "The next apply tries again."} {
		if !strings.Contains(normalizedOutput, text) {
			t.Errorf("failed update message lacks %q:\n%s", text, output)
		}
	}
	status, attributes := readTemplateCLIState(t, cli.dir)
	if status == "tainted" || attributes["image_status"] != "FAILED" {
		t.Fatalf("failed update saved in = %s %#v", status, attributes)
	}
	if got := len(workspaceTemplateRequests(fake.recordedRequests(), "PATCH")); got != 1 {
		t.Fatalf("failed update PATCHes = %d", got)
	}

	plan := cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
	if strings.Contains(plan, "No changes.") || !strings.Contains(strings.Join(strings.Fields(plan), " "), `~ image_status = "FAILED" -> (known after apply)`) {
		t.Fatalf("failed update next plan = \n%s", plan)
	}
	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	patches := workspaceTemplateRequests(fake.recordedRequests(), "PATCH")
	if len(patches) != 1 || !strings.Contains(string(patches[0].Body), testTemplateImage) {
		t.Fatalf("retry did not send the same address once: %#v", fake.recordedRequests())
	}
	_, attributes = readTemplateCLIState(t, cli.dir)
	if attributes["image_status"] != "READY" {
		t.Fatalf("retry saved in = %#v", attributes)
	}
}

func TestAccWorkspaceTemplateCLI_UpdateImageTimeoutPlansAndWaitsAgain(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceCLI(t, imageTemplateConfig(fake, "  timeouts = { update = \"1s\" }"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setTemplateImageStatuses(fakeImageImporting, repeatedWorkspaceStatus(fakeImageImporting, 1000), "")
	cli.write(imageTemplateConfig(fake, "  image = \""+testTemplateImage+"\"\n  timeouts = { update = \"1s\" }"))
	fake.clearRecordedRequests()

	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil {
		t.Fatalf("timed out update succeeded:\n%s", output)
	}
	normalizedOutput := strings.Join(strings.Fields(output), " ")
	for _, text := range []string{"Image is not ready yet", "image-template", "last status was IMPORTING", "The template was saved.", "next apply waits again", "Raise `timeouts`"} {
		if !strings.Contains(normalizedOutput, text) {
			t.Errorf("update timeout message lacks %q:\n%s", text, output)
		}
	}
	status, attributes := readTemplateCLIState(t, cli.dir)
	if status == "tainted" || attributes["image_status"] != "IMPORTING" {
		t.Fatalf("timed out update saved in = %s %#v", status, attributes)
	}
	if got := len(workspaceTemplateRequests(fake.recordedRequests(), "PATCH")); got != 1 {
		t.Fatalf("timed out update PATCHes = %d", got)
	}

	plan := cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
	if strings.Contains(plan, "No changes.") || !strings.Contains(strings.Join(strings.Fields(plan), " "), `~ image_status = "IMPORTING" -> (known after apply)`) {
		t.Fatalf("timed out update next plan = \n%s", plan)
	}
	template := fake.getTemplate(testTemplateID)
	template.ImageStatusScript = []string{fakeImageReady}
	fake.setTemplate(template)
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	if got := len(workspaceTemplateRequests(fake.recordedRequests(), "PATCH")); got != 1 {
		t.Fatalf("update after timeout PATCHes = %d", got)
	}
	_, attributes = readTemplateCLIState(t, cli.dir)
	if attributes["image_status"] != "READY" {
		t.Fatalf("update after timeout saved in = %#v", attributes)
	}
}

func TestAccWorkspaceTemplateCLI_ConcurrentImageChangeIsReportedOnCreateAndUpdate(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"create", "update"} {
		t.Run(operation, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			config := imageTemplateConfig(fake, "  image = \""+testTemplateImage+"\"")
			cli := newWorkspaceCLI(t, config)
			if operation == "update" {
				cli.write(imageTemplateConfig(fake, ""))
				cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
				cli.write(config)
			}
			fake.setTemplateImageStatuses(fakeImageImporting, nil, "")
			fake.setTemplateImageConcurrentReference("registry.example.com/team/concurrent:9")
			fake.clearRecordedRequests()
			output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
			if err == nil || !strings.Contains(output, "image changed during apply") || !strings.Contains(output, "Run Terraform again") {
				t.Fatalf("concurrent change = %v\n%s", err, output)
			}
			_, attributes := readTemplateCLIState(t, cli.dir)
			if attributes["image"] != testTemplateImage || attributes["image_status"] != "IMPORTING" {
				t.Fatalf("polled response overwrote more than image_status: %#v", attributes)
			}
			method := "POST"
			if operation == "update" {
				method = "PATCH"
			}
			if got := len(workspaceTemplateRequests(fake.recordedRequests(), method)); got != 1 {
				t.Fatalf("concurrent %s writes = %d", operation, got)
			}
		})
	}
}

func TestAccWorkspaceTemplateCLI_ImagePollingReadFailures(t *testing.T) {
	t.Parallel()
	for _, statusCode := range []int{500, 401, 403} {
		t.Run(fmt.Sprint(statusCode), func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.setTemplateImageStatuses(fakeImageImporting, []string{fakeImageReady}, "")
			fake.setTemplateReadErrors(statusCode)
			cli := newWorkspaceCLI(t, imageTemplateConfig(fake, "  image = \""+testTemplateImage+"\""))
			output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
			if statusCode == 500 {
				if err != nil {
					t.Fatalf("temporary read failure ended waiting: %v\n%s", err, output)
				}
			} else if err == nil || !strings.Contains(output, "Unable to check the image") {
				t.Fatalf("fatal read failure = %v\n%s", err, output)
			} else {
				help := map[int]string{401: "KIMCHI_API_KEY", 403: "may not read workspace template"}[statusCode]
				normalized := strings.Join(strings.Fields(output), " ")
				if !strings.Contains(normalized, help) || !strings.Contains(normalized, "image-template") {
					t.Fatalf("fatal read failure lacks helpful text: %s", output)
				}
				followUp := "Run `terraform untaint <address>` to keep it; the next apply then waits for the image again."
				if !strings.Contains(normalized, followUp) || strings.Contains(normalized, "only try the image again") {
					t.Fatalf("fatal read failure has the wrong create follow-up: %s", output)
				}
			}
			if got := len(workspaceTemplateRequests(fake.recordedRequests(), "POST")); got != 1 {
				t.Fatalf("read failure caused %d POSTs", got)
			}
		})
	}
}

func TestAccWorkspaceTemplateCLI_ImagePollingNotFoundOnCreateAndUpdate(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"create", "update"} {
		t.Run(operation, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			config := imageTemplateConfig(fake, "  image = \""+testTemplateImage+"\"")
			cli := newWorkspaceCLI(t, config)
			method := "POST"
			applyArgs := []string{"apply", "-auto-approve", "-no-color", "-input=false"}
			if operation == "update" {
				cli.write(imageTemplateConfig(fake, ""))
				cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
				cli.write(config)
				cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
				method = "PATCH"
				applyArgs = append(applyArgs, cli.plan)
			}
			fake.setTemplateImageStatuses(fakeImageImporting, []string{fakeImageReady}, "")
			fake.setTemplateReadErrors(404)
			fake.clearRecordedRequests()

			output, err := cli.run(context.Background(), applyArgs...)
			if err == nil || !strings.Contains(output, "Unable to check the image") {
				t.Fatalf("not-found read failure = %v\n%s", err, output)
			}
			normalized := strings.Join(strings.Fields(output), " ")
			const expected = `Workspace template "image-template" was deleted outside Terraform while Terraform waited for its image. Run Terraform again so it can create a new one.`
			if !strings.Contains(normalized, expected) {
				t.Fatalf("not-found read failure lacks %q:\n%s", expected, output)
			}
			if strings.Contains(strings.ToLower(normalized), "saved") {
				t.Fatalf("not-found read failure says the template was saved:\n%s", output)
			}
			if got := len(workspaceTemplateRequests(fake.recordedRequests(), method)); got != 1 {
				t.Fatalf("not-found %s writes = %d", operation, got)
			}
		})
	}
}

func TestAccWorkspaceTemplateCLI_UntaintAfterCreateFailureRetriesUpdate(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplateImageStatuses(fakeImageFailed, nil, "not available")
	cli := newWorkspaceCLI(t, imageTemplateConfig(fake, "  image = \""+testTemplateImage+"\""))
	if output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false"); err == nil {
		t.Fatalf("failed create succeeded:\n%s", output)
	}
	cli.mustRun("untaint", testResourceAddress)
	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := len(workspaceTemplateRequests(fake.recordedRequests(), "PATCH")); got != 1 {
		t.Fatalf("untainted apply PATCHes = %d, want 1", got)
	}
	if got := len(workspaceTemplateRequests(fake.recordedRequests(), "POST")); got != 0 {
		t.Fatalf("untainted apply replaced template with %d POSTs", got)
	}
}

func TestAccWorkspaceTemplateCLI_InterruptImageWaitOnCreateAndUpdate(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"create", "update"} {
		t.Run(operation, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			config := imageTemplateConfig(fake, "  image = \""+testTemplateImage+"\"")
			cli := newWorkspaceCLI(t, config)
			method := "POST"
			if operation == "update" {
				cli.write(imageTemplateConfig(fake, ""))
				cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
				cli.write(config)
				method = "PATCH"
			}
			fake.setTemplateImageStatuses(fakeImageImporting, repeatedWorkspaceStatus(fakeImageImporting, 1000), "")
			fake.clearRecordedRequests()

			cmd := cli.command("apply", "-auto-approve", "-no-color", "-input=false")
			var output bytes.Buffer
			cmd.Stdout = &output
			cmd.Stderr = &output
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			deadline := time.Now().Add(30 * time.Second)
			waiting := false
			for time.Now().Before(deadline) && !waiting {
				requests := fake.recordedRequests()
				waiting = len(workspaceTemplateRequests(requests, method)) == 1 && len(workspaceTemplateRequests(requests, "GET")) > 0
				time.Sleep(10 * time.Millisecond)
			}
			if !waiting {
				_ = cmd.Process.Kill()
				t.Fatal("terraform did not start waiting for the image")
			}
			if err := cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("interrupted apply unexpectedly succeeded")
				}
			case <-time.After(30 * time.Second):
				_ = cmd.Process.Kill()
				t.Fatal("interrupted apply did not stop promptly")
			}

			normalized := strings.Join(strings.Fields(output.String()), " ")
			if !strings.Contains(normalized, "Stopped waiting for the image") || !strings.Contains(normalized, "last status was IMPORTING") {
				t.Fatalf("interrupt error = %s", output.String())
			}
			status, attributes := readTemplateCLIState(t, cli.dir)
			wantStatus := ""
			if operation == "create" {
				wantStatus = "tainted"
				followUp := "Run `terraform untaint <address>` to keep it; the next apply then waits for the image again."
				if !strings.Contains(normalized, "was created, but Terraform marked it as tainted") || !strings.Contains(normalized, followUp) || strings.Contains(normalized, "only try the image again") {
					t.Fatalf("create interrupt lacks create follow-up: %s", output.String())
				}
			} else if !strings.Contains(normalized, "The template was saved. The next apply waits again.") {
				t.Fatalf("update interrupt lacks update follow-up: %s", output.String())
			}
			if status != wantStatus || attributes["image_status"] != "IMPORTING" {
				t.Fatalf("interrupted %s saved in = %s %#v", operation, status, attributes)
			}
			if got := len(workspaceTemplateRequests(fake.recordedRequests(), method)); got != 1 {
				t.Fatalf("interrupted %s writes = %d", operation, got)
			}
		})
	}
}
