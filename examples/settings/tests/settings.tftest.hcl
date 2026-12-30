# Sets organization-wide deletion settings, changes them, and restores the
# platform defaults at the end. Run with `terraform test` from examples/settings.
#
# Warning: on a real organization this test replaces the organization's
# workspace settings and leaves the platform defaults, not the earlier values,
# at the end. Run it only on a test organization or against the fake API.

variables {
  keep_deleted_for                = "720h"
  allow_template_keep_deleted_for = false
}

run "create" {
  command = apply

  assert {
    condition = (
      kimchi_workspace_settings.company.id != "" &&
      kimchi_workspace_settings.company.keep_deleted_for == "720h" &&
      kimchi_workspace_settings.company.allow_template_keep_deleted_for == false &&
      output.organization_id == kimchi_workspace_settings.company.id
    )
    error_message = "The organization settings were not saved with the expected ID and values."
  }
}

run "nothing_left_after_create" {
  command = plan

  assert {
    condition     = kimchi_workspace_settings.company.keep_deleted_for == "720h"
    error_message = "Terraform still wants to change the settings right after saving them."
  }
}

run "change" {
  command = apply

  variables {
    keep_deleted_for                = "168h0m0s"
    allow_template_keep_deleted_for = true
  }

  assert {
    condition = (
      kimchi_workspace_settings.company.id == run.create.organization_id &&
      kimchi_workspace_settings.company.keep_deleted_for == "168h0m0s" &&
      kimchi_workspace_settings.company.allow_template_keep_deleted_for == true
    )
    error_message = "Changing the settings replaced the singleton or did not save both values."
  }
}

run "nothing_left_after_change" {
  command = plan

  variables {
    keep_deleted_for                = "168h0m0s"
    allow_template_keep_deleted_for = true
  }

  assert {
    condition     = kimchi_workspace_settings.company.keep_deleted_for == "168h0m0s"
    error_message = "Terraform still wants to change the settings after the update."
  }
}
