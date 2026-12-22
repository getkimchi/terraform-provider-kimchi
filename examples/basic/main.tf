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

resource "kimchi_workspace_template" "backend" {
  name        = "backend"
  description = "Backend services"

  cpu     = "4"
  memory  = "8Gi"
  storage = "20Gi"

  packages = ["python@3.12.4", "node@22.11.0"]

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
