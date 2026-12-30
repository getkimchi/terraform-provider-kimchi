---
subcategory: ""
page_title: "Kimchi Provider"
description: |-
  The Kimchi provider manages workspace templates, workspaces, organization-wide workspace settings, secrets, image registries, organization members and budgets.
---

# Kimchi Provider

The Kimchi provider manages workspace templates, workspaces, organization-wide
workspace settings, secrets, image registries, organization members and
budgets. It also lists the organizations that the API key can access with the
`kimchi_organizations` data source.

Use the navigation to the left to read about the available resources.

## Example Usage

```terraform
provider "kimchi" {
  api_key         = var.kimchi_api_key
  organization_id = "11111111-1111-1111-1111-111111111111"
}

resource "kimchi_workspace_template" "backend" {
  name = "backend"
}
```
