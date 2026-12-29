# Creates all four budget types, updates the limit, and deletes them at the end.

run "create_budgets" {
  command = apply

  assert {
    condition     = kimchi_api_key_budget.test.id != ""
    error_message = "The API key budget was created without an ID."
  }

  assert {
    condition     = kimchi_api_key_budget.test.budget_limit_usd == "500.00"
    error_message = "The API key budget does not have the configured limit."
  }

  assert {
    condition     = kimchi_user_budget.test.limit_type == "capped"
    error_message = "The user budget does not have the capped limit type."
  }

  assert {
    condition     = kimchi_team_budget.test.budget_type == "pooled"
    error_message = "The team budget does not have the pooled tracking mode."
  }

  assert {
    condition     = kimchi_organization_budget.test.total_spend_usd != ""
    error_message = "The organization budget does not have a computed spend."
  }
}

run "update_limit" {
  command = apply

  variables {
    budget_limit_usd = "750.00"
  }

  assert {
    condition     = kimchi_api_key_budget.test.budget_limit_usd == "750.00"
    error_message = "The API key budget was not updated to the new limit."
  }

  assert {
    condition     = kimchi_api_key_budget.test.id == run.create_budgets.outputs.api_key_budget_id
    error_message = "Updating the limit replaced the budget instead of updating in place."
  }
}
