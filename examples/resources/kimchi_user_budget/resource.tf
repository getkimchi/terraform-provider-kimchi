terraform {
  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}

resource "kimchi_user_budget" "ana" {
  user_id          = "77777777-7777-7777-7777-777777777777"
  limit_type       = "capped"
  budget_limit_usd = "500.00"
}
