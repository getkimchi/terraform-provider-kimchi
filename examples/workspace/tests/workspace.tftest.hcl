# Creates a template and a workspace, exercises in-place changes, and deletes
# both permanently at the end. Run with `terraform test` from examples/workspace.
# This usually takes a few minutes because the workspace must start and restart.

variables {
  name               = "terraform-test-template"
  workspace_name     = "terraform-test-workspace"
  delete_permanently = true
}

run "create_workspace" {
  command = apply

  assert {
    condition     = kimchi_workspace.example.id != "" && kimchi_workspace_template.example.id != ""
    error_message = "Terraform did not create both the workspace and its template."
  }

  assert {
    condition     = kimchi_workspace.example.status == "ACTIVE"
    error_message = "The workspace did not become ACTIVE."
  }

  assert {
    condition = (
      kimchi_workspace.example.template.id == kimchi_workspace_template.example.id &&
      kimchi_workspace.example.template.cpu == "1" &&
      kimchi_workspace.example.template.memory == "2Gi" &&
      kimchi_workspace.example.template.storage == "10Gi"
    )
    error_message = "The workspace does not use the template or has a different size."
  }

  assert {
    condition     = kimchi_workspace.example.uri != "" && output.workspace_uri == kimchi_workspace.example.uri
    error_message = "The workspace has no address, or the workspace_uri output is wrong."
  }

  assert {
    condition     = output.template_id == kimchi_workspace_template.example.id
    error_message = "The template_id output does not match the created template."
  }
}

# The workspace's status is unknown while a plan still has something to
# change, so this run fails if anything is left after creation.
run "nothing_left_after_create" {
  command = plan

  assert {
    condition     = kimchi_workspace.example.status != ""
    error_message = "Terraform still wants to change the workspace right after creating it."
  }
}

run "update_template_memory" {
  command = apply

  variables {
    memory = "4Gi"
  }

  assert {
    condition     = kimchi_workspace.example.id == run.create_workspace.workspace_id
    error_message = "Changing template memory created a different workspace."
  }

  assert {
    condition     = kimchi_workspace.example.template.memory == "4Gi"
    error_message = "The new template memory did not reach the workspace."
  }

  assert {
    condition     = kimchi_workspace.example.status == "ACTIVE"
    error_message = "The workspace did not become ACTIVE again after its memory changed."
  }
}

run "nothing_left_after_update" {
  command = plan

  variables {
    memory = "4Gi"
  }

  assert {
    condition     = kimchi_workspace.example.status != ""
    error_message = "Terraform still wants to change the workspace right after updating its memory."
  }
}

run "change_template_packages" {
  command = apply

  variables {
    memory          = "4Gi"
    devkit_packages = ["python@3.12", "ruff"]
  }

  assert {
    condition     = kimchi_workspace.example.id == run.create_workspace.workspace_id
    error_message = "Changing only template packages changed or replaced the workspace."
  }

  assert {
    condition     = kimchi_workspace.example.template.memory == "4Gi"
    error_message = "Changing packages unexpectedly changed the workspace memory."
  }
}

run "rename_workspace" {
  command = apply

  variables {
    workspace_name  = "terraform-test-workspace-renamed"
    memory          = "4Gi"
    devkit_packages = ["python@3.12", "ruff"]
  }

  assert {
    condition     = kimchi_workspace.example.id == run.create_workspace.workspace_id
    error_message = "Renaming replaced the workspace instead of keeping the same one."
  }

  assert {
    condition     = kimchi_workspace.example.name == "terraform-test-workspace-renamed"
    error_message = "The workspace does not have its new name."
  }
}
