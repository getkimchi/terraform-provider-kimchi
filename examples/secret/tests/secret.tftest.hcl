# Creates a secret, changes its value, name and availability, and deletes it at
# the end. Run with `terraform test` from examples/secret. This usually takes
# seconds and uses only placeholder tokens.

variables {
  api_token   = "terraform-test-token-one"
  secret_name = "terraform-test-secret"
}

run "create_secret" {
  command = apply

  assert {
    condition     = kimchi_secret.api.id != "" && kimchi_secret.api.value_updated_at != ""
    error_message = "The secret was created without an ID or value update time."
  }

  assert {
    condition = (
      kimchi_secret.api.name == "terraform-test-secret" &&
      kimchi_secret.api.host == "api.example.com" &&
      kimchi_secret.api.available_to == "me"
    )
    error_message = "The secret does not have the configured name, host, or availability."
  }

  assert {
    condition     = output.secret_id == kimchi_secret.api.id
    error_message = "The secret_id output does not match the created secret."
  }
}

# The value update time is unknown while a plan still has a value to send.
run "nothing_left_after_create" {
  command = plan

  assert {
    condition     = kimchi_secret.api.value_updated_at != ""
    error_message = "Terraform still wants to change the secret right after creating it."
  }
}

run "update_value" {
  command = apply

  variables {
    api_token = "terraform-test-token-two"
  }

  assert {
    condition     = kimchi_secret.api.id == run.create_secret.secret_id
    error_message = "Changing the value replaced the secret instead of updating the same one."
  }

  assert {
    condition     = kimchi_secret.api.value_updated_at != run.create_secret.value_updated_at
    error_message = "Changing the value did not change value_updated_at."
  }
}

run "rename_secret" {
  command = apply

  variables {
    api_token   = "terraform-test-token-two"
    secret_name = "terraform-test-secret-renamed"
  }

  assert {
    condition     = kimchi_secret.api.id == run.create_secret.secret_id
    error_message = "Renaming replaced the secret instead of keeping the same one."
  }

  assert {
    condition     = kimchi_secret.api.name == "terraform-test-secret-renamed"
    error_message = "Renaming did not apply the new name."
  }
}

run "available_to_organization" {
  command = apply

  variables {
    api_token    = "terraform-test-token-two"
    secret_name  = "terraform-test-secret-renamed"
    available_to = "organization"
  }

  assert {
    condition = (
      kimchi_secret.api.id == run.create_secret.secret_id &&
      kimchi_secret.api.available_to == "organization"
    )
    error_message = "Changing availability replaced the secret or did not apply."
  }

  assert {
    condition     = kimchi_secret.api.value_updated_at == run.rename_secret.value_updated_at
    error_message = "Changing availability changed the value update time."
  }
}
