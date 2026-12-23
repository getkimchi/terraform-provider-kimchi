# Creates a template, changes its memory, and deletes it permanently at the end.
# Run with `terraform test` from examples/template. This usually takes seconds.

variables {
  name = "terraform-test-template"
}

run "create_template" {
  command = apply

  assert {
    condition     = kimchi_workspace_template.backend.id != ""
    error_message = "The template was created without an ID."
  }

  assert {
    condition = (
      kimchi_workspace_template.backend.name == "terraform-test-template" &&
      kimchi_workspace_template.backend.cpu == "4" &&
      kimchi_workspace_template.backend.memory == "8Gi" &&
      kimchi_workspace_template.backend.storage == "20Gi" &&
      kimchi_workspace_template.backend.devkit_packages == toset(["python@3.12", "node@24"])
    )
    error_message = "The template does not have the configured name, size, or packages."
  }

  assert {
    condition     = output.template_id == kimchi_workspace_template.backend.id
    error_message = "The template_id output does not match the created template."
  }
}

run "update_memory" {
  command = apply

  variables {
    memory = "12Gi"
  }

  assert {
    condition     = kimchi_workspace_template.backend.id == run.create_template.template_id
    error_message = "Changing memory replaced the template instead of updating the same one."
  }

  assert {
    condition     = kimchi_workspace_template.backend.memory == "12Gi"
    error_message = "The template does not have its new memory size."
  }
}
