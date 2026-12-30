terraform {
  required_version = ">= 1.11"

  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}

# The value comes from a sensitive, ephemeral variable, so it never lands in
# the state or in a saved plan file.
variable "api_token" {
  description = "Token that Kimchi sends to api.example.com."
  type        = string
  sensitive   = true
  ephemeral   = true
}

resource "kimchi_secret" "api" {
  name         = "api-token"
  host         = "api.example.com"
  value        = var.api_token
  available_to = "me"

  header = { name = "Authorization" }
}
