terraform {
  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}

resource "kimchi_api_key_budget" "ci" {
  api_key_id       = "66666666-6666-6666-6666-666666666666"
  budget_limit_usd = "100.00"
}
