# Lists the organizations and checks the shape of the result.

run "list_organizations" {
  command = apply

  assert {
    condition     = length(data.kimchi_organizations.all.organizations) > 0
    error_message = "The data source returned no organizations."
  }

  assert {
    condition     = data.kimchi_organizations.all.organizations[0].id != ""
    error_message = "The first organization has an empty ID."
  }

  assert {
    condition     = startswith(data.kimchi_organizations.all.organizations[0].id, "org")
    error_message = "The first organization ID does not look like a test org ID."
  }
}
