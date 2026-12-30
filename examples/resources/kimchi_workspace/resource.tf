terraform {
  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}

resource "kimchi_workspace_template" "backend" {
  name    = "backend"
  cpu     = "4"
  memory  = "8Gi"
  storage = "20Gi"
}

# The workspace follows the template's size and network rules.
resource "kimchi_workspace" "dev" {
  name     = "backend-dev"
  template = kimchi_workspace_template.backend

  idle_timeout = "4h"
  # Let Terraform restart a running workspace for size or network changes.
  allow_restart = true

  timeouts = { create = "15m" }
}
