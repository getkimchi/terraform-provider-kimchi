terraform {
  required_providers {
    kimchi = {
      source = "getkimchi/kimchi"
    }
  }
}

# Cap an API key's monthly spend at 500 USD, with per-provider limits.
resource "kimchi_api_key_budget" "agent" {
  api_key_id       = "44444444-4444-4444-4444-444444444444"
  budget_limit_usd = "500.00"

  provider_budgets = [
    {
      provider         = "openai"
      limit_type       = "capped"
      budget_limit_usd = "400.00"
    },
    {
      provider    = "anthropic"
      limit_type  = "unlimited"
    },
  ]
}

output "agent_spend" {
  value = kimchi_api_key_budget.agent.total_spend_usd
}
