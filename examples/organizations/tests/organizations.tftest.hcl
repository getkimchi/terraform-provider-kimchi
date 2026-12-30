# Lists the organizations and checks the shape of the result.

run "list_organizations" {
  command = apply

  assert {
    condition     = length(data.kimchi_organizations.all.organizations) > 0
    error_message = "The data source returned no organizations."
  }

  assert {
    condition     = alltrue([for org in data.kimchi_organizations.all.organizations : org.id != ""])
    error_message = "An organization has an empty ID."
  }
}
