terraform {
  required_providers {
    kimchi = {
      source = "getkimchi/kimchi"
    }
  }
}

variable "api_key_id" {
  description = "API key ID for the budget."
  type        = string
  default     = "44444444-4444-4444-4444-444444444444"
}

variable "user_id" {
  description = "Lower-case user UUID for the budget."
  type        = string
  default     = "77777777-7777-7777-7777-777777777777"
}

variable "team_id" {
  description = "Team ID for the budget."
  type        = string
  default     = "55555555-5555-5555-5555-555555555555"
}

variable "budget_limit_usd" {
  description = "Budget limit in USD."
  type        = string
  default     = "500.00"
}

resource "kimchi_api_key_budget" "test" {
  api_key_id       = var.api_key_id
  budget_limit_usd = var.budget_limit_usd
}

resource "kimchi_user_budget" "test" {
  user_id          = var.user_id
  limit_type       = "capped"
  budget_limit_usd = var.budget_limit_usd
}

resource "kimchi_team_budget" "test" {
  team_id          = var.team_id
  budget_type      = "pooled"
  budget_limit_usd = var.budget_limit_usd
}

resource "kimchi_organization_budget" "test" {
  budget_type      = "pooled"
  budget_limit_usd = "10000.00"
}

output "api_key_budget_id" {
  value = kimchi_api_key_budget.test.id
}

output "user_budget_limit" {
  value = kimchi_user_budget.test.budget_limit_usd
}

output "team_budget_type" {
  value = kimchi_team_budget.test.budget_type
}

output "org_budget_usage" {
  value = kimchi_organization_budget.test.usage_pct
}
