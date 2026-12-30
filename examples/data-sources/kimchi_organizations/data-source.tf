terraform {
  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}

# Lists every organization that the API key can access. Use an ID to set
# KIMCHI_ORGANIZATION_ID or the organization_id provider attribute.
data "kimchi_organizations" "all" {}

output "organization_ids" {
  description = "IDs of the organizations that the API key can access."
  value       = [for org in data.kimchi_organizations.all.organizations : org.id]
}
