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

variable "keep_deleted_for" {
  description = "How long a deleted workspace can be restored, in whole hours from 1h to 2160h."
  type        = string
  default     = "720h"
}

variable "allow_template_keep_deleted_for" {
  description = "Whether new workspaces use the retention set by their template."
  type        = bool
  default     = true
}

resource "kimchi_workspace_settings" "company" {
  keep_deleted_for                = var.keep_deleted_for
  allow_template_keep_deleted_for = var.allow_template_keep_deleted_for
}

output "organization_id" {
  description = "Organization whose workspace settings are managed."
  value       = kimchi_workspace_settings.company.id
}
