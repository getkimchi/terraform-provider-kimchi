terraform {
  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}

# An organization holds one budget per budget type.
resource "kimchi_organization_budget" "pooled" {
  budget_type      = "pooled"
  budget_limit_usd = "10000.00"
}
