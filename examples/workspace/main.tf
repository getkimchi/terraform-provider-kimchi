# Creates a small workspace template and starts one workspace from it.
# A running workspace can cost money. `terraform destroy` removes both.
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
  default     = "terraform-example"
}

variable "workspace_name" {
  description = "Name of the workspace shown in the Kimchi console."
  type        = string
  default     = "terraform-example"
}

variable "memory" {
  description = "Memory for the workspace and its template."
  type        = string
  default     = "2Gi"
}

variable "devkit_packages" {
  description = "Command-line tools that Kimchi installs with devkit."
  type        = set(string)
  default     = ["python@3.12", "uv"]
}

variable "delete_permanently" {
  description = "Delete the workspace and its files permanently instead of archiving it."
  type        = bool
  default     = false
}

resource "kimchi_workspace_template" "example" {
  name = var.name

  cpu             = "1"
  memory          = var.memory
  storage         = "10Gi"
  devkit_packages = var.devkit_packages

  # Without network rules, workspaces have no internet access.
  network = { default = "allow" }
}

resource "kimchi_workspace" "example" {
  name     = var.workspace_name
  template = kimchi_workspace_template.example

  idle_timeout = "1h"

  # A changed template reaches a running workspace through a restart, which
  # stops running programs. Files in the home directory stay.
  allow_restart = true

  delete_permanently = var.delete_permanently
}

output "workspace_id" {
  description = "ID of the workspace."
  value       = kimchi_workspace.example.id
}

output "workspace_uri" {
  description = "Address of the workspace."
  value       = kimchi_workspace.example.uri
}

output "template_id" {
  description = "ID of the workspace template."
  value       = kimchi_workspace_template.example.id
}
