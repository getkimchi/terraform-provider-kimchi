terraform {
  required_providers {
    kimchi = {
      source = "getkimchi/kimchi"
    }
  }
}

# Reads KIMCHI_API_KEY, KIMCHI_ORGANIZATION_ID (optional when the key sees
# exactly one organization) and KIMCHI_API_URL (optional).
provider "kimchi" {}

variable "name" {
  description = "Name of the workspace template."
  type        = string
  default     = "backend"
}

variable "memory" {
  description = "Memory for workspaces created from this template."
  type        = string
  default     = "8Gi"
}

resource "kimchi_workspace_template" "backend" {
  name        = var.name
  description = "Backend services"

  cpu     = "4"
  memory  = var.memory
  storage = "20Gi"

  devkit_packages = ["python@3.12", "node@24"]

  network = {
    default = "deny"
    allowed = ["github.com"]
    denied  = []
  }

  startup_script = "echo hello\n"

  files = {
    ".config/tool.toml" = "a = 1\n"
  }

  keep_deleted_for = "168h"
}

output "template_id" {
  description = "ID of the workspace template."
  value       = kimchi_workspace_template.backend.id
}
