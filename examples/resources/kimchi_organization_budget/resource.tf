terraform {
  required_providers {
    kimchi = {
      source = "getkimchi/kimchi"
    }
  }
}

# One organization-wide pooled budget of 10000 USD per month.
resource "kimchi_organization_budget" "pooled" {
  budget_type      = "pooled"
  budget_limit_usd = "10000.00"
}

output "org_usage" {
  value = kimchi_organization_budget.pooled.usage_pct
}
