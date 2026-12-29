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

variable "api_token" {
  description = "Token that Kimchi sends to api.example.com."
  type        = string
  sensitive   = true
  ephemeral   = true
}

variable "secret_name" {
  description = "Name of the secret shown in the Kimchi console."
  type        = string
  default     = "api-token"
}

variable "available_to" {
  description = "Who may use the secret: organization or me."
  type        = string
  default     = "me"
}

resource "kimchi_secret" "api" {
  name         = var.secret_name
  host         = "api.example.com"
  value        = var.api_token
  available_to = var.available_to

  header = { name = "Authorization" }
}

output "secret_id" {
  description = "ID of the secret."
  value       = kimchi_secret.api.id
}

output "value_updated_at" {
  description = "Time at which Terraform last sent the secret value."
  value       = kimchi_secret.api.value_updated_at
}
