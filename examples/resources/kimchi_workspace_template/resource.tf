terraform {
  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}

resource "kimchi_workspace_template" "backend" {
  name        = "backend"
  description = "Backend services"

  cpu             = "4"
  memory          = "8Gi"
  storage         = "20Gi"
  devkit_packages = ["python@3.12"]

  # Only github.com is reachable; everything else is denied.
  network = {
    default = "deny"
    allowed = ["github.com"]
  }

  keep_deleted_for = "168h"
}
