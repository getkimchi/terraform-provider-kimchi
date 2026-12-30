terraform {
  required_version = ">= 1.6"

  required_providers {
    kimchi = {
      source = "getkimchi/kimchi"
    }
  }
}

# Reads KIMCHI_API_KEY, KIMCHI_ORGANIZATION_ID (optional when the key sees
# exactly one organization) and KIMCHI_API_URL (optional).
provider "kimchi" {}

variable "people" {
  description = "Map from each person's email address to owner, member or viewer."
  type        = map(string)
  default = {
    "ana@example.com" = "member"
    "bea@example.com" = "viewer"
  }
}

resource "kimchi_member" "people" {
  for_each = var.people

  email = each.key
  role  = each.value
}

output "people" {
  description = "Managed people and their current invitation or membership state."
  value = {
    for email, member in kimchi_member.people : email => {
      id      = member.id
      status  = member.status
      role    = member.role
      user_id = member.user_id
    }
  }
}
