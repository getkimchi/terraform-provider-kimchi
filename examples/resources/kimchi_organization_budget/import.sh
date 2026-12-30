# The ID is the budget type: per_user or pooled. When the budget is in
# another organization than the provider's, put the organization ID and a
# slash in front: ORGANIZATION_ID/OWNER.
terraform import kimchi_organization_budget.pooled pooled
