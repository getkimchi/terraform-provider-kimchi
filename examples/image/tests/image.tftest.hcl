# Creates a registry and a template with an image, changes the image and the
# registry token, and deletes both at the end. Run with `terraform test` from
# examples/image. This usually takes seconds and uses only test values.

variables {
  registry_host     = "registry.example.com"
  registry_username = "robot"
  registry_token    = "first-token"
  image             = "team/app:1.2"
  template_name     = "terraform-test-image-template"
}

run "create" {
  command = apply

  assert {
    condition = (
      kimchi_image_registry.company.id != "" &&
      kimchi_image_registry.company.token_updated_at != "" &&
      kimchi_workspace_template.app.id != ""
    )
    error_message = "The registry or template was created without its ID or token update time."
  }

  assert {
    condition = (
      kimchi_workspace_template.app.image == "registry.example.com/team/app:1.2" &&
      kimchi_workspace_template.app.image_status == "READY" &&
      output.template_id == kimchi_workspace_template.app.id &&
      output.image_status == "READY"
    )
    error_message = "The template does not have the configured image, a ready status, or matching outputs."
  }
}

run "nothing_left_after_create" {
  command = plan

  assert {
    condition     = kimchi_workspace_template.app.image_status == "READY"
    error_message = "Terraform still wants to change the registry or template right after creating them."
  }
}

run "change_image" {
  command = apply

  variables {
    image = "team/app:2.0"
  }

  assert {
    condition = (
      kimchi_workspace_template.app.id == run.create.template_id &&
      kimchi_workspace_template.app.image == "registry.example.com/team/app:2.0" &&
      kimchi_workspace_template.app.image_status == "READY"
    )
    error_message = "Changing the image replaced the template or did not make the new image ready."
  }
}

run "change_token" {
  command = apply

  variables {
    registry_token = "second-token"
    image          = "team/app:2.0"
  }

  assert {
    condition = (
      kimchi_image_registry.company.token_updated_at != "" &&
      kimchi_workspace_template.app.id == run.create.template_id &&
      kimchi_workspace_template.app.image_status == run.change_image.image_status
    )
    error_message = "Changing the registry token changed the template or left the registry without a token update time."
  }
}

run "nothing_left_after_changes" {
  command = plan

  variables {
    registry_token = "second-token"
    image          = "team/app:2.0"
  }

  assert {
    condition = (
      kimchi_image_registry.company.token_updated_at != "" &&
      kimchi_workspace_template.app.image_status == "READY"
    )
    error_message = "Terraform still wants to change the registry or template after the updates."
  }
}
