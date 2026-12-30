package provider

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestWorkspaceSettingsRetentionValidation(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"1h", "168h", "168h0m0s", "2160h"} {
		if err := validateWorkspaceSettingsKeepDeletedFor(value); err != nil {
			t.Errorf("%q was refused: %v", value, err)
		}
	}
	for _, test := range []struct {
		value string
		want  string
	}{
		{value: "0s", want: "organization-wide keep_deleted_for value cannot be zero; a workspace template may use"},
		{value: "0h", want: "organization-wide keep_deleted_for value cannot be zero"},
		{value: "90m", want: "whole number of hours between 1h and 2160h"},
		{value: "2161h", want: "whole number of hours between 1h and 2160h"},
		{value: "week", want: "must be a Go duration"},
	} {
		t.Run(test.value, func(t *testing.T) {
			if err := validateWorkspaceSettingsKeepDeletedFor(test.value); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("validation error = %v, want text %q", err, test.want)
			}
		})
	}
}

func TestWorkspaceSettingsConversionKeepsDurationSpelling(t *testing.T) {
	t.Parallel()
	prior := workspaceSettingsModel{
		ID:                          types.StringValue("org1"),
		KeepDeletedFor:              types.StringValue("168h0m0s"),
		AllowTemplateKeepDeletedFor: types.BoolValue(true),
	}
	api, err := workspaceSettingsToAPI(prior)
	if err != nil || api.Deletion.ArchiveRetention != "604800s" || !api.Deletion.TemplateArchiveRetentionEnabled {
		t.Fatalf("API settings = %#v, %v", api, err)
	}
	model := workspaceSettingsModelFromAPI(&api, prior)
	if model.KeepDeletedFor.ValueString() != "168h0m0s" {
		t.Fatalf("spelling changed to %q", model.KeepDeletedFor.ValueString())
	}

	api.Deletion.ArchiveRetention = "86400s"
	model = workspaceSettingsModelFromAPI(&api, prior)
	if model.KeepDeletedFor.ValueString() != "24h" {
		t.Fatalf("changed retention = %q, want canonical 24h", model.KeepDeletedFor.ValueString())
	}
}

func TestWorkspaceSettingsEquality(t *testing.T) {
	t.Parallel()
	first := &kimchiapi.WorkspaceSettings{Deletion: kimchiapi.WorkspaceDeletionSettings{ArchiveRetention: "604800s", TemplateArchiveRetentionEnabled: true}}
	second := &kimchiapi.WorkspaceSettings{Deletion: kimchiapi.WorkspaceDeletionSettings{ArchiveRetention: "168h", TemplateArchiveRetentionEnabled: true}}
	if !workspaceSettingsEqual(first, second) {
		t.Fatal("equal durations were considered different")
	}
	second.Deletion.TemplateArchiveRetentionEnabled = false
	if workspaceSettingsEqual(first, second) {
		t.Fatal("different template permissions were considered equal")
	}
	second.Deletion.TemplateArchiveRetentionEnabled = true
	defaultRetention := "2592000s"
	first.Deletion.DefaultArchiveRetention = &defaultRetention
	if workspaceSettingsMatchPlatformDefaults(first) {
		t.Fatal("non-default values matched the platform defaults")
	}
	first.Deletion.ArchiveRetention = defaultRetention
	if !workspaceSettingsMatchPlatformDefaults(first) {
		t.Fatal("default values did not match the platform defaults")
	}
}

func TestWorkspaceSettingsPlatformDefaultMatch(t *testing.T) {
	t.Parallel()
	settings := &kimchiapi.WorkspaceSettings{Deletion: kimchiapi.WorkspaceDeletionSettings{
		ArchiveRetention:                "604800s",
		TemplateArchiveRetentionEnabled: true,
	}}
	if workspaceSettingsMatchPlatformDefaults(settings) {
		t.Fatal("settings without an API default were treated as the platform defaults")
	}
	settings.Deletion.ArchiveRetention = fakeWorkspaceSettingsDefaultRetention
	if workspaceSettingsMatchPlatformDefaults(settings) {
		t.Fatal("retention alone matched the platform defaults without template permission")
	}
	settings.Deletion.TemplateArchiveRetentionEnabled = true
	defaultRetention := fakeWorkspaceSettingsDefaultRetention
	settings.Deletion.DefaultArchiveRetention = &defaultRetention
	if !workspaceSettingsMatchPlatformDefaults(settings) {
		t.Fatal("saved platform defaults were not recognized")
	}
}

func TestWorkspaceSettingsAPIErrors(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name        string
		action      string
		status      int
		wantSummary string
		wantDetail  string
	}{
		{name: "unauthorized", action: "change", status: http.StatusUnauthorized, wantSummary: "Kimchi API key was not accepted", wantDetail: apiUnauthorizedDetail},
		{name: "forbidden change", action: "change", status: http.StatusForbidden, wantSummary: "Not allowed to change workspace settings", wantDetail: workspaceSettingsForbiddenDetail},
		{name: "forbidden read", action: "read", status: http.StatusForbidden, wantSummary: "Not allowed to read workspace settings", wantDetail: workspaceSettingsReadForbiddenDetail},
		{name: "rate limited", action: "change", status: http.StatusTooManyRequests, wantSummary: "Too many workspace settings requests", wantDetail: "try later"},
		{name: "other", action: "change", status: http.StatusConflict, wantSummary: "Kimchi API error (status 409)", wantDetail: "conflict"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var diags diag.Diagnostics
			message := test.wantDetail
			if test.status == http.StatusConflict {
				message = "conflict"
			}
			addWorkspaceSettingsAPIError(&diags, test.action, &kimchiapi.APIError{StatusCode: test.status, Message: message})
			if len(diags) != 1 || diags[0].Summary() != test.wantSummary || !strings.Contains(diags[0].Detail(), test.wantDetail) {
				t.Fatalf("diagnostics = %#v", diags)
			}
		})
	}

	var diags diag.Diagnostics
	addWorkspaceSettingsAPIError(&diags, "change", &kimchiapi.APIError{
		StatusCode: http.StatusBadRequest,
		Message:    "invalid deletion settings",
		FieldViolations: []kimchiapi.FieldViolation{
			{Field: "deletion.archiveRetention", Description: "must be a whole number of hours"},
		},
	})
	if len(diags) != 1 || !strings.Contains(diags[0].Detail(), "invalid deletion settings") || !strings.Contains(diags[0].Detail(), "deletion.archiveRetention: must be a whole number of hours") {
		t.Fatalf("bad request diagnostics = %#v", diags)
	}

	diags = nil
	addWorkspaceSettingsUnclearWriteError(&diags, errors.New("connection lost"))
	if len(diags) != 1 || !strings.Contains(diags[0].Summary(), "may have been applied") || !strings.Contains(diags[0].Detail(), "Only one update request was sent") {
		t.Fatalf("unclear write diagnostics = %#v", diags)
	}
}
