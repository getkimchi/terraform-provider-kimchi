terraform {
  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}

resource "kimchi_team_budget" "platform" {
  team_id          = "88888888-8888-8888-8888-888888888888"
  budget_type      = "pooled"
  budget_limit_usd = "1000.00"
}
