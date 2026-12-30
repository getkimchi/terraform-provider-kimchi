terraform {
  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}

# The provider reads the API key from KIMCHI_API_KEY. Set
# KIMCHI_ORGANIZATION_ID (or organization_id below) when the key can see
# several organizations, and KIMCHI_API_URL for the EU address
# (https://api.eu.cast.ai). Keep the key out of .tf files.
provider "kimchi" {}
