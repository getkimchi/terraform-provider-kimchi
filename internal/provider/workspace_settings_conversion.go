package provider

import (
	"fmt"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

type workspaceSettingsModel struct {
	ID                          types.String `tfsdk:"id"`
	KeepDeletedFor              types.String `tfsdk:"keep_deleted_for"`
	AllowTemplateKeepDeletedFor types.Bool   `tfsdk:"allow_template_keep_deleted_for"`
}

func validateWorkspaceSettingsKeepDeletedFor(value string) error {
	duration, err := time.ParseDuration(value)
	if err != nil {
		return fmt.Errorf("must be a Go duration such as \"168h\"")
	}
	if duration == 0 {
		return fmt.Errorf("the organization-wide keep_deleted_for value cannot be zero; a workspace template may use \"0s\", but this value must be a whole number of hours from 1h to 2160h")
	}
	_, err = durationToAPI(value)
	return err
}

func workspaceSettingsToAPI(model workspaceSettingsModel) (kimchiapi.WorkspaceSettings, error) {
	retention, err := durationToAPI(model.KeepDeletedFor.ValueString())
	if err != nil {
		return kimchiapi.WorkspaceSettings{}, err
	}
	return kimchiapi.WorkspaceSettings{
		Deletion: kimchiapi.WorkspaceDeletionSettings{
			ArchiveRetention:                retention,
			TemplateArchiveRetentionEnabled: model.AllowTemplateKeepDeletedFor.ValueBool(),
		},
	}, nil
}

func workspaceSettingsModelFromAPI(settings *kimchiapi.WorkspaceSettings, prior workspaceSettingsModel) workspaceSettingsModel {
	model := prior
	model.KeepDeletedFor = keepDeletedForFromAPI(&settings.Deletion.ArchiveRetention, prior.KeepDeletedFor)
	model.AllowTemplateKeepDeletedFor = types.BoolValue(settings.Deletion.TemplateArchiveRetentionEnabled)
	return model
}

func workspaceSettingsEqual(first, second *kimchiapi.WorkspaceSettings) bool {
	firstDuration, firstErr := time.ParseDuration(first.Deletion.ArchiveRetention)
	secondDuration, secondErr := time.ParseDuration(second.Deletion.ArchiveRetention)
	return firstErr == nil && secondErr == nil && firstDuration == secondDuration &&
		first.Deletion.TemplateArchiveRetentionEnabled == second.Deletion.TemplateArchiveRetentionEnabled
}

func workspaceSettingsMatchPlatformDefaults(settings *kimchiapi.WorkspaceSettings) bool {
	defaultRetention := settings.Deletion.DefaultArchiveRetention
	if defaultRetention == nil {
		return false
	}
	defaults := &kimchiapi.WorkspaceSettings{Deletion: kimchiapi.WorkspaceDeletionSettings{
		ArchiveRetention:                *defaultRetention,
		TemplateArchiveRetentionEnabled: true,
	}}
	return workspaceSettingsEqual(settings, defaults)
}
