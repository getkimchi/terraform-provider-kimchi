terraform {
  required_providers {
    kimchi = {
      source = "getkimchi/kimchi"
    }
  }
}

# Cap one user's monthly spend at 100 USD.
resource "kimchi_user_budget" "alice" {
  user_id          = "alice@example.com"
  limit_type       = "capped"
  budget_limit_usd = "100.00"
}
