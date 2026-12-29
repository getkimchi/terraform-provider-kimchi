terraform {
  required_providers {
    kimchi = {
      source = "getkimchi/kimchi"
    }
  }
}

# A shared 1000 USD pool for the platform team, with a 200 USD OpenAI cap.
resource "kimchi_team_budget" "platform" {
  team_id          = "55555555-5555-5555-5555-555555555555"
  budget_type      = "pooled"
  budget_limit_usd = "1000.00"

  provider_budgets = [
    {
      provider         = "openai"
      limit_type       = "capped"
      budget_limit_usd = "200.00"
    },
  ]
}
