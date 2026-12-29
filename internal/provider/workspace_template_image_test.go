package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const testTemplateImage = "registry.example.com/team/app:1.2"

func TestValidateTemplateImage(t *testing.T) {
	t.Parallel()
	valid := []string{testTemplateImage, "registry.example.com/team/app", "registry.example.com/team/app:latest", "registry.example.com:5000/team/app:1.2"}
	for _, value := range valid {
		if err := validateTemplateImage(value); err != nil {
			t.Errorf("validateTemplateImage(%q) = %v", value, err)
		}
	}
	invalid := map[string]string{
		"":                                 "default image",
		strings.Repeat("a", 1025):          "1024 characters",
		"registry.example.com/a b:1":       "white space",
		"registry.example.com/a\u00a0b:1":  "white space",
		"https://registry.example.com/a:1": "://",
	}
	for value, message := range invalid {
		if err := validateTemplateImage(value); err == nil || !strings.Contains(err.Error(), message) {
			t.Errorf("validateTemplateImage(%q) = %v, want %q", value, err, message)
		}
	}
	if err := validateTemplateImage(testTemplateImage + strings.Repeat("a", 1024-len(testTemplateImage))); err != nil {
		t.Errorf("1024-character image refused: %v", err)
	}
}

func TestPlannedTemplateImageStatus(t *testing.T) {
	t.Parallel()
	unknown := types.StringUnknown()
	ready := types.StringValue("READY")
	image := types.StringValue(testTemplateImage)
	other := types.StringValue("registry.example.com/team/other:2")
	tests := []struct {
		name     string
		plan     types.String
		state    types.String
		status   types.String
		creating bool
		want     types.String
	}{
		{name: "create_without_image", plan: types.StringNull(), creating: true, want: types.StringNull()},
		{name: "create_with_image", plan: image, creating: true, want: unknown},
		{name: "create_with_unknown_image", plan: unknown, creating: true, want: unknown},
		{name: "remove_image", plan: types.StringNull(), state: image, status: ready, want: types.StringNull()},
		{name: "unchanged_ready", plan: image, state: image, status: ready, want: ready},
		{name: "unchanged_failed", plan: image, state: image, status: types.StringValue("FAILED"), want: unknown},
		{name: "unchanged_importing", plan: image, state: image, status: types.StringValue("IMPORTING"), want: unknown},
		{name: "new_image", plan: image, status: types.StringNull(), want: unknown},
		{name: "changed_image", plan: other, state: image, status: ready, want: unknown},
		{name: "unknown_image", plan: unknown, state: image, status: ready, want: unknown},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := plannedTemplateImageStatus(workspaceTemplateModel{Image: test.plan}, workspaceTemplateModel{Image: test.state, ImageStatus: test.status}, test.creating)
			if !got.Equal(test.want) {
				t.Fatalf("image_status = %v, want %v", got, test.want)
			}
		})
	}
}

func TestTemplateImageConversion(t *testing.T) {
	t.Parallel()
	model := workspaceTemplateModel{Image: types.StringValue(testTemplateImage)}
	template, diags := apiTemplateFromModel(context.Background(), &model)
	if diags.HasError() || template.Spec.ImageReference == nil || *template.Spec.ImageReference != testTemplateImage {
		t.Fatalf("create image = %#v, diagnostics = %v", template.Spec.ImageReference, diags)
	}
	model.Image = types.StringNull()
	template, diags = apiTemplateFromModel(context.Background(), &model)
	if diags.HasError() || template.Spec.ImageReference != nil {
		t.Fatalf("omitted image = %#v, diagnostics = %v", template.Spec.ImageReference, diags)
	}

	status := kimchiapi.TemplateImageStatusSTATUSFAILED
	message := "registry denied the image"
	template.Spec.ImageReference = stringPointer(testTemplateImage)
	template.Spec.Image = &kimchiapi.TemplateImage{Status: &status, ErrorMessage: &message}
	model, diags = modelFromAPI(context.Background(), &template, workspaceTemplateModel{}, true)
	if diags.HasError() || model.Image.ValueString() != testTemplateImage || model.ImageStatus.ValueString() != "FAILED" {
		t.Fatalf("API model = %#v, diagnostics = %v", model, diags)
	}
	template.Spec.ImageReference = stringPointer("")
	template.Spec.Image = nil
	model, diags = modelFromAPI(context.Background(), &template, model, true)
	if diags.HasError() || !model.Image.IsNull() || !model.ImageStatus.IsNull() {
		t.Fatalf("default image model = %#v, diagnostics = %v", model, diags)
	}

	template.Spec = nil
	model, diags = modelFromAPI(context.Background(), &template, workspaceTemplateModel{Image: types.StringValue(testTemplateImage), ImageStatus: types.StringValue("READY")}, false)
	if diags.HasError() || !model.Image.IsNull() || !model.ImageStatus.IsNull() {
		t.Fatalf("missing spec model = %#v, diagnostics = %v", model, diags)
	}
}

func TestTemplateImageWarningChanges(t *testing.T) {
	t.Parallel()
	changes := templateCreationOnlyChanges(
		workspaceTemplateModel{Image: types.StringValue(testTemplateImage), ImageStatus: types.StringUnknown(), Packages: types.SetNull(types.StringType), Files: types.MapNull(types.StringType)},
		workspaceTemplateModel{Image: types.StringValue("registry.example.com/team/old:1"), ImageStatus: types.StringValue("IMPORTING"), Packages: types.SetNull(types.StringType), Files: types.MapNull(types.StringType)},
	)
	if len(changes) != 1 || changes[0] != "image" {
		t.Fatalf("changes = %v, want only image", changes)
	}
	changes = templateCreationOnlyChanges(
		workspaceTemplateModel{Image: types.StringValue(testTemplateImage), ImageStatus: types.StringValue("READY"), Packages: types.SetNull(types.StringType), Files: types.MapNull(types.StringType)},
		workspaceTemplateModel{Image: types.StringValue(testTemplateImage), ImageStatus: types.StringValue("IMPORTING"), Packages: types.SetNull(types.StringType), Files: types.MapNull(types.StringType)},
	)
	if len(changes) != 0 {
		t.Fatalf("status-only changes = %v", changes)
	}
}

func TestAddTemplateImageErrors(t *testing.T) {
	t.Parallel()
	var diags diag.Diagnostics
	addAPIError(&diags, "create", "backend", &kimchiapi.APIError{
		StatusCode: http.StatusBadRequest,
		Message:    "registry refused the image",
		FieldViolations: []kimchiapi.FieldViolation{
			{Field: "error_code", Description: "IMAGE_ERROR_CODE_IMAGE_NOT_FOUND"},
			{Field: "spec.imageReference", Description: "check the image address"},
		},
	})
	text := fmt.Sprint(diags)
	if !strings.Contains(text, "registry refused the image") || !strings.Contains(text, "spec.imageReference") || strings.Contains(text, "IMAGE_ERROR_CODE") {
		t.Fatalf("filtered bad request = %s", text)
	}

	diags = nil
	addAPIError(&diags, "update", "backend", &kimchiapi.APIError{StatusCode: http.StatusTooManyRequests, Message: "too many templates with an image"})
	if !strings.Contains(fmt.Sprint(diags), "too many templates with an image") {
		t.Fatalf("429 error = %v", diags)
	}
}

func TestFakeTemplateImagePatchAndWorkspaceRules(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	client, err := kimchiapi.New(fake.server.URL, "test-key", "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	created, err := client.CreateWorkspaceTemplate(ctx, "org1", kimchiapi.WorkspaceTemplate{
		Name: stringPointer("images"), Spec: &kimchiapi.TemplateSpec{ImageReference: stringPointer(testTemplateImage)},
	})
	if err != nil || created.Spec.Image.Status == nil || *created.Spec.Image.Status != kimchiapi.TemplateImageStatusSTATUSREADY {
		t.Fatalf("create = %#v, %v", created, err)
	}
	id := *created.Id
	name := stringPointer("images")

	secondImage := "registry.example.com/team/app:2.0"
	fake.setTemplateImageStatuses(fakeImageImporting, []string{fakeImageFailed}, "registry denied the image")
	updated, err := client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{
		Name: name, Spec: &kimchiapi.TemplateSpec{ImageReference: stringPointer(secondImage)},
	})
	if err != nil || updated.Spec.Image.Status == nil || *updated.Spec.Image.Status != kimchiapi.TemplateImageStatusSTATUSIMPORTING {
		t.Fatalf("change image = %#v, %v", updated, err)
	}
	oldWorkspace, err := client.CreateWorkspace(ctx, "org1", kimchiapi.Workspace{TemplateId: stringPointer(id)})
	if err != nil {
		t.Fatalf("workspace with last ready image: %v", err)
	}
	if got := fake.getWorkspace(*oldWorkspace.Id).ImageReference; got != testTemplateImage {
		t.Fatalf("workspace image = %q, want last ready %q", got, testTemplateImage)
	}
	failed, err := client.GetWorkspaceTemplate(ctx, "org1", id)
	if err != nil || failed.Spec.Image.Status == nil || *failed.Spec.Image.Status != kimchiapi.TemplateImageStatusSTATUSFAILED || failed.Spec.Image.ErrorMessage == nil {
		t.Fatalf("failed image = %#v, %v", failed.Spec.Image, err)
	}

	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	updated, err = client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{
		Name: name, Spec: &kimchiapi.TemplateSpec{ImageReference: stringPointer(secondImage)},
	})
	if err != nil || *updated.Spec.Image.Status != kimchiapi.TemplateImageStatusSTATUSREADY {
		t.Fatalf("same image after failure = %#v, %v", updated.Spec.Image, err)
	}
	updated, err = client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{Name: name, Spec: &kimchiapi.TemplateSpec{ImageReference: stringPointer(secondImage)}})
	if err != nil || *updated.Spec.Image.Status != kimchiapi.TemplateImageStatusSTATUSREADY {
		t.Fatalf("same ready image was restarted = %#v, %v", updated.Spec.Image, err)
	}
	updated, err = client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{Name: name, Spec: &kimchiapi.TemplateSpec{}})
	if err != nil || updated.Spec.ImageReference == nil || *updated.Spec.ImageReference != secondImage || *updated.Spec.Image.Status != kimchiapi.TemplateImageStatusSTATUSREADY {
		t.Fatalf("omitted image was removed = %#v, %v", updated.Spec, err)
	}
	newWorkspace, err := client.CreateWorkspace(ctx, "org1", kimchiapi.Workspace{TemplateId: stringPointer(id)})
	if err != nil || fake.getWorkspace(*oldWorkspace.Id).ImageReference != testTemplateImage || fake.getWorkspace(*newWorkspace.Id).ImageReference != secondImage {
		t.Fatalf("workspace images changed: old = %#v, new = %#v, err = %v", fake.getWorkspace(*oldWorkspace.Id), fake.getWorkspace(*newWorkspace.Id), err)
	}

	packages := []string{"jq"}
	_, err = client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{Name: name, Spec: &kimchiapi.TemplateSpec{Dependencies: &packages}})
	if apiErrorStatus(err) != http.StatusBadRequest || fake.getTemplate(id).ImageReference != secondImage {
		t.Fatalf("dependencies with stored image = %v, stored = %#v", err, fake.getTemplate(id))
	}
	empty := ""
	updated, err = client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{Name: name, Spec: &kimchiapi.TemplateSpec{ImageReference: &empty, Dependencies: &packages}})
	if err != nil || updated.Spec.ImageReference != nil || updated.Spec.Image != nil {
		t.Fatalf("remove image with dependencies = %#v, %v", updated.Spec, err)
	}

	thirdImage := "registry.example.com/team/third:3"
	fake.setTemplateImageStatuses(fakeImageImporting, nil, "")
	third, err := client.CreateWorkspaceTemplate(ctx, "org1", kimchiapi.WorkspaceTemplate{Name: stringPointer("importing"), Spec: &kimchiapi.TemplateSpec{ImageReference: stringPointer(thirdImage)}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.CreateWorkspace(ctx, "org1", kimchiapi.Workspace{TemplateId: third.Id})
	if apiErrorStatus(err) != http.StatusBadRequest {
		t.Fatalf("workspace without any ready image error = %v", err)
	}

	for _, test := range []struct {
		name      string
		reference string
		message   string
	}{
		{name: "missing_tag", reference: "registry.example.com/team/app", message: "must include a tag"},
		{name: "latest", reference: "registry.example.com/team/app:latest", message: "must not be latest"},
		{name: "registry", reference: "registry.example.com/team/missing:1", message: "registry not connected"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.name == "registry" {
				fake.setTemplateImageRefusal(test.reference, test.message, true)
			}
			before := fake.templateCount()
			_, err := client.CreateWorkspaceTemplate(ctx, "org1", kimchiapi.WorkspaceTemplate{
				Name: stringPointer("refused-" + test.name), Spec: &kimchiapi.TemplateSpec{ImageReference: stringPointer(test.reference)},
			})
			if apiErrorStatus(err) != http.StatusBadRequest || !strings.Contains(err.Error(), test.message) || fake.templateCount() != before {
				t.Fatalf("refusal = %v, count = %d, want %d", err, fake.templateCount(), before)
			}
			if test.name == "registry" {
				var apiErr *kimchiapi.APIError
				if !errors.As(err, &apiErr) || len(apiErr.FieldViolations) != 1 || apiErr.FieldViolations[0].Field != "error_code" {
					t.Fatalf("registry field violations = %#v", apiErr)
				}
			}
		})
	}
}

func requestJSON(t *testing.T, request []byte) map[string]any {
	t.Helper()
	var value map[string]any
	if err := json.Unmarshal(request, &value); err != nil {
		t.Fatal(err)
	}
	return value
}
