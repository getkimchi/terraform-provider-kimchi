terraform {
  required_providers {
    kimchi = {
      source = "getkimchi/kimchi"
    }
  }
}

# Lists all organizations the API key can access. It also works when the key
# can see several organizations and none is chosen; set organization_id on
# the provider when a resource needs one.
data "kimchi_organizations" "all" {}

# Pick an organization by its name and use its ID in the provider block.
# Names are not unique, so the result can hold more than one ID.
output "organization_ids_by_name" {
  description = "IDs of the organizations named My organization, empty when there is none."
  value       = [for org in data.kimchi_organizations.all.organizations : org.id if org.name == "My organization"]
}
