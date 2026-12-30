terraform {
  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}

# One organization has one set of settings; the ID is the organization ID.
resource "kimchi_workspace_settings" "company" {
  keep_deleted_for                = "720h"
  allow_template_keep_deleted_for = false
}
