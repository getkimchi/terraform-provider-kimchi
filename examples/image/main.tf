terraform {
  required_version = ">= 1.11"

  required_providers {
    kimchi = {
      source = "getkimchi/kimchi"
    }
  }
}

# Reads KIMCHI_API_KEY, KIMCHI_ORGANIZATION_ID (optional when the key sees
# exactly one organization) and KIMCHI_API_URL (optional).
provider "kimchi" {}

variable "registry_host" {
  description = "Registry host without a scheme or path."
  type        = string
  default     = "registry.example.com"
}

variable "registry_username" {
  description = "User name used to log in to the registry."
  type        = string
  default     = "robot"
}

variable "registry_token" {
  description = "Token used to log in to the registry."
  type        = string
  sensitive   = true
  ephemeral   = true
}

variable "image" {
  description = "Image repository and tag, without the registry host."
  type        = string
  default     = "team/app:1.2"
}

variable "template_name" {
  description = "Name of the workspace template."
  type        = string
  default     = "custom-image"
}

resource "kimchi_image_registry" "company" {
  name     = "Company registry"
  host     = var.registry_host
  username = var.registry_username
  token    = var.registry_token
}

resource "kimchi_workspace_template" "app" {
  name  = var.template_name
  image = "${kimchi_image_registry.company.host}/${var.image}"
}

output "template_id" {
  description = "ID of the workspace template."
  value       = kimchi_workspace_template.app.id
}

output "image_status" {
  description = "Image preparation status of the workspace template."
  value       = kimchi_workspace_template.app.image_status
}
