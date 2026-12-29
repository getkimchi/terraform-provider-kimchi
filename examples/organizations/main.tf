terraform {
  required_providers {
    kimchi = {
      source = "getkimchi/kimchi"
    }
  }
}

# Lists all organizations the API key can access. Use the IDs to set
# organization_id on org-scoped resources such as budgets.
data "kimchi_organizations" "all" {}

output "first_organization_id" {
  description = "ID of the first accessible organization."
  value       = data.kimchi_organizations.all.organizations[0].id
}
