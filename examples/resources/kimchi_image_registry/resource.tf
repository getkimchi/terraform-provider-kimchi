terraform {
  required_version = ">= 1.11"

  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}

# The token comes from a sensitive, ephemeral variable, so it never lands in
# the state or in a saved plan file.
variable "registry_token" {
  description = "Token for the registry at registry.example.com."
  type        = string
  sensitive   = true
  ephemeral   = true
}

resource "kimchi_image_registry" "company" {
  name     = "Company registry"
  host     = "registry.example.com"
  username = "robot"
  token    = var.registry_token
}
