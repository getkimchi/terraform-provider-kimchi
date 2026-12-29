package provider

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func testImageUserObject(values map[string]attr.Value) types.Object {
	attributes := map[string]attr.Value{
		"uid":         types.Int64Null(),
		"gid":         types.Int64Null(),
		"username":    types.StringNull(),
		"home":        types.StringNull(),
		"working_dir": types.StringNull(),
		"shell":       types.StringNull(),
	}
	for name, value := range values {
		attributes[name] = value
	}
	return types.ObjectValueMust(imageUserAttrTypes, attributes)
}

func TestTemplateImageUserConversion(t *testing.T) {
	t.Parallel()
	object := testImageUserObject(map[string]attr.Value{
		"uid":         types.Int64Value(1000),
		"gid":         types.Int64Value(2000),
		"username":    types.StringValue("app"),
		"home":        types.StringValue("/home/app"),
		"working_dir": types.StringValue("/home/app/src"),
		"shell":       types.StringValue("/bin/sh"),
	})
	model := workspaceTemplateModel{Image: types.StringValue(testTemplateImage), ImageUser: object}
	template, diags := apiTemplateFromModel(context.Background(), &model)
	user := template.Spec.ImageUser
	if diags.HasError() || user == nil || *user.Uid != 1000 || *user.Gid != 2000 || *user.Username != "app" || *user.Home != "/home/app" || *user.WorkingDir != "/home/app/src" || *user.Shell != "/bin/sh" {
		t.Fatalf("imageUser = %#v, diagnostics = %v", user, diags)
	}

	model.ImageUser = types.ObjectNull(imageUserAttrTypes)
	template, diags = apiTemplateFromModel(context.Background(), &model)
	if diags.HasError() || template.Spec.ImageUser != nil {
		t.Fatalf("omitted imageUser = %#v, diagnostics = %v", template.Spec.ImageUser, diags)
	}

	fromAPI := templateImageUserFromAPI(user)
	if !fromAPI.Equal(object) {
		t.Fatalf("from API = %#v, want %#v", fromAPI, object)
	}
	emptyStrings := ""
	for _, apiUser := range []*kimchiapi.ImageUser{nil, {}, {Username: &emptyStrings}} {
		if got := templateImageUserFromAPI(apiUser); !got.IsNull() {
			t.Errorf("empty API user = %#v, want null", got)
		}
	}
}

func TestValidateTemplateImageUser(t *testing.T) {
	t.Parallel()
	valid := testImageUserObject(map[string]attr.Value{"username": types.StringValue("app")})
	tests := []struct {
		name    string
		image   types.String
		user    types.Object
		message string
	}{
		{name: "valid", image: types.StringValue(testTemplateImage), user: valid},
		{name: "without_image", image: types.StringNull(), user: valid, message: "image_user only works with a custom image. Set image, or remove image_user."},
		{name: "unknown_image", image: types.StringUnknown(), user: valid},
		{name: "unknown_object", image: types.StringValue(testTemplateImage), user: types.ObjectUnknown(imageUserAttrTypes)},
		{name: "empty_object", image: types.StringValue(testTemplateImage), user: testImageUserObject(nil), message: "Set at least one field, or remove image_user."},
		{name: "only_unknown_fields", image: types.StringValue(testTemplateImage), user: testImageUserObject(map[string]attr.Value{"uid": types.Int64Unknown(), "username": types.StringUnknown()})},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			var diags diag.Diagnostics
			validateTemplateImageUser(workspaceTemplateModel{Image: test.image, ImageUser: test.user}, &diags)
			if test.message == "" && diags.HasError() {
				t.Fatalf("unexpected diagnostics: %v", diags)
			}
			if test.message != "" && !strings.Contains(fmt.Sprint(diags), test.message) {
				t.Fatalf("diagnostics = %v, want %q", diags, test.message)
			}
		})
	}
}

func TestAddTemplateImageReadWarning(t *testing.T) {
	t.Parallel()
	message := "registry denied the image"
	template := &kimchiapi.WorkspaceTemplate{Spec: &kimchiapi.TemplateSpec{
		ImageReference: stringPointer(testTemplateImage),
		Image:          &kimchiapi.TemplateImage{ErrorMessage: &message},
	}}
	for _, test := range []struct {
		name    string
		status  string
		message *string
		want    string
	}{
		{name: "ready", status: "READY", message: &message},
		{name: "importing", status: "IMPORTING", message: &message},
		{name: "failed", status: "FAILED", message: &message, want: "registry denied the image\n\nWorkspace template \"image-template\" could not get the image " + testTemplateImage + ". The next apply tries again."},
		{name: "without_reason", status: "FAILED", want: "Kimchi gave no reason.\n\nWorkspace template \"image-template\" could not get the image " + testTemplateImage + ". The next apply tries again."},
	} {
		t.Run(test.name, func(t *testing.T) {
			template.Spec.Image.ErrorMessage = test.message
			var diags diag.Diagnostics
			addTemplateImageReadWarning(&diags, workspaceTemplateModel{Name: types.StringValue("image-template"), Image: types.StringValue(testTemplateImage), ImageStatus: types.StringValue(test.status)}, template)
			if test.want == "" && len(diags) != 0 {
				t.Fatalf("unexpected warning: %v", diags)
			}
			if test.want != "" && (len(diags) != 1 || diags[0].Summary() != "Image could not be prepared" || diags[0].Detail() != test.want) {
				t.Fatalf("warning = %v, want detail %q", diags, test.want)
			}
		})
	}
}

func TestFakeTemplateImageUserValidationDoesNotSave(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	client, err := kimchiapi.New(fake.server.URL, "test-key", "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	one, zero := int32(1000), int32(0)
	username, relative, outside, shell := "bad user", "relative", "/elsewhere", "sh"
	home := "/home/app"
	tests := []struct {
		name string
		user *kimchiapi.ImageUser
		want string
	}{
		{name: "uid", user: &kimchiapi.ImageUser{Uid: &zero}, want: "spec.imageUser.uid"},
		{name: "gid", user: &kimchiapi.ImageUser{Gid: &zero}, want: "spec.imageUser.gid"},
		{name: "username", user: &kimchiapi.ImageUser{Username: &username}, want: "spec.imageUser.username"},
		{name: "home", user: &kimchiapi.ImageUser{Home: &relative}, want: "spec.imageUser.home"},
		{name: "working_dir_without_home", user: &kimchiapi.ImageUser{WorkingDir: &home}, want: "workingDir requires home"},
		{name: "working_dir_outside_home", user: &kimchiapi.ImageUser{Home: &home, WorkingDir: &outside}, want: "workingDir must be inside home"},
		{name: "shell", user: &kimchiapi.ImageUser{Shell: &shell}, want: "spec.imageUser.shell"},
		{name: "without_image", user: &kimchiapi.ImageUser{Uid: &one}, want: "requires spec.imageReference"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			before := fake.templateCount()
			spec := &kimchiapi.TemplateSpec{ImageReference: stringPointer(testTemplateImage), ImageUser: test.user}
			if test.name == "without_image" {
				spec.ImageReference = nil
			}
			_, err := client.CreateWorkspaceTemplate(ctx, "org1", kimchiapi.WorkspaceTemplate{Name: stringPointer("invalid-" + test.name), Spec: spec})
			if apiErrorStatus(err) != http.StatusBadRequest || !strings.Contains(err.Error(), test.want) || fake.templateCount() != before {
				t.Fatalf("refusal = %v, count = %d, want %d", err, fake.templateCount(), before)
			}
		})
	}
}

func TestFakeTemplateImageUserPatchAndHistory(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplateImageStatuses(fakeImageReady, nil, "")
	client, err := kimchiapi.New(fake.server.URL, "test-key", "test")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	oldUID, newUID := int32(1000), int32(1001)
	created, err := client.CreateWorkspaceTemplate(ctx, "org1", kimchiapi.WorkspaceTemplate{
		Name: stringPointer("image-user"),
		Spec: &kimchiapi.TemplateSpec{ImageReference: stringPointer(testTemplateImage), ImageUser: &kimchiapi.ImageUser{Uid: &oldUID}},
	})
	if err != nil || created.Spec.ImageUser == nil || *created.Spec.ImageUser.Uid != oldUID {
		t.Fatalf("create = %#v, %v", created, err)
	}
	id, name := *created.Id, created.Name
	zero := int32(0)
	_, err = client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{
		Name: name, Spec: &kimchiapi.TemplateSpec{ImageReference: stringPointer(testTemplateImage), ImageUser: &kimchiapi.ImageUser{Uid: &zero}},
	})
	stored := fake.getTemplate(id)
	if apiErrorStatus(err) != http.StatusBadRequest || *stored.ImageUser.Uid != oldUID || stored.ImageStatus != fakeImageReady {
		t.Fatalf("invalid update was saved: err = %v, stored = %#v", err, stored)
	}

	carryImage := "registry.example.com/team/carry:1.5"
	fake.setTemplateImageStatuses(fakeImageFailed, nil, "carried image failed")
	updated, err := client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{
		Name: name, Spec: &kimchiapi.TemplateSpec{ImageReference: stringPointer(carryImage)},
	})
	if err != nil || *updated.Spec.ImageUser.Uid != oldUID || *updated.Spec.Image.Status != kimchiapi.TemplateImageStatusSTATUSFAILED {
		t.Fatalf("image change without image user = %#v, %v", updated, err)
	}

	secondImage := "registry.example.com/team/app:2.0"
	fake.setTemplateImageStatuses(fakeImageFailed, nil, "new image failed")
	updated, err = client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{
		Name: name, Spec: &kimchiapi.TemplateSpec{ImageReference: stringPointer(secondImage), ImageUser: &kimchiapi.ImageUser{Uid: &newUID}},
	})
	if err != nil || *updated.Spec.ImageUser.Uid != newUID || updated.Spec.Image.Status == nil || *updated.Spec.Image.Status != kimchiapi.TemplateImageStatusSTATUSFAILED {
		t.Fatalf("new image and user = %#v, %v", updated, err)
	}
	updated, err = client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{
		Name: name, Spec: &kimchiapi.TemplateSpec{ImageReference: stringPointer(testTemplateImage)},
	})
	if err != nil || *updated.Spec.ImageUser.Uid != oldUID || *updated.Spec.Image.Status != kimchiapi.TemplateImageStatusSTATUSREADY {
		t.Fatalf("last ready image did not restore its user = %#v, %v", updated, err)
	}

	userOnly := int32(1002)
	fake.setTemplateImageStatuses(fakeImageFailed, nil, "must not restart")
	updated, err = client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{
		Name: name, Spec: &kimchiapi.TemplateSpec{ImageReference: stringPointer(testTemplateImage), ImageUser: &kimchiapi.ImageUser{Uid: &userOnly}},
	})
	if err != nil || *updated.Spec.ImageUser.Uid != userOnly || *updated.Spec.Image.Status != kimchiapi.TemplateImageStatusSTATUSREADY {
		t.Fatalf("user-only update = %#v, %v", updated, err)
	}
	updated, err = client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{Name: name, Spec: &kimchiapi.TemplateSpec{}})
	if err != nil || *updated.Spec.ImageUser.Uid != userOnly {
		t.Fatalf("omitted image and user = %#v, %v", updated, err)
	}
	updated, err = client.UpdateWorkspaceTemplate(ctx, "org1", id, kimchiapi.WorkspaceTemplate{
		Name: name, Spec: &kimchiapi.TemplateSpec{ImageUser: &kimchiapi.ImageUser{}},
	})
	if err != nil || updated.Spec.ImageUser != nil {
		t.Fatalf("empty object did not remove image user = %#v, %v", updated, err)
	}
}
