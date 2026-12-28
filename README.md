# Terraform provider for Kimchi (early prototype)

This is a Terraform provider for [Kimchi](https://kimchi.dev). It manages
workspace templates and workspaces. A template is a saved recipe (size, tools,
network rules). A workspace is the cloud machine that a developer works in.

**Status: early prototype.** `kimchi_workspace_template` and `kimchi_workspace`
are implemented. There is no data source and no list operation.

Terraform compares your configuration with the resources that exist.
`terraform plan` previews a change. `terraform apply` makes it.
`terraform destroy` removes the resources managed by that configuration.

## Requirements

- Go 1.26.0 or later (to build)
- Terraform 1.6 or later (tested with 1.6.6, 1.9.8 and 1.17.3)
- A Kimchi API key for real use; tests with the fake API need no credentials
  and do not contact Kimchi

## Build

```sh
make build
```

This produces `terraform-provider-kimchi` in the repository root. The version
reported to the API in the `User-Agent` header defaults to `dev`; override it
with `make build VERSION=0.1.0`. Run `./terraform-provider-kimchi -debug` to
start the provider in debug mode.

## Try it locally (dev overrides)

Do **not** edit `~/.terraformrc`. Point Terraform at a temporary CLI config
with `TF_CLI_CONFIG_FILE` instead.

1. Build the provider:

   ```sh
   make build
   ```

2. Create a CLI config file, for example `dev.tfrc` in this repository root
   (this file is ignored by Git). Use an absolute path to the directory
   containing the binary:

   ```hcl
   provider_installation {
     dev_overrides {
       "getkimchi/kimchi" = "/absolute/path/to/this/repository"
     }
     direct {}
   }
   ```

3. Export the CLI config and your credentials:

   ```sh
   export TF_CLI_CONFIG_FILE=$PWD/dev.tfrc
   export KIMCHI_API_KEY=your-api-key
   # Optional when the key can see exactly one organization:
   export KIMCHI_ORGANIZATION_ID=your-organization-id
   ```

4. Run Terraform from the workspace example directory:

   ```sh
   cd examples/workspace
   terraform plan
   terraform apply
   ```

   This creates a template and starts a real workspace. A running workspace
   can cost money. Terraform prints a warning that the provider is a dev
   override; that is expected. `terraform init` does not need to download
   anything in this mode.

5. Remove the example when you are done:

   ```sh
   terraform destroy
   ```

   This deletes the template and archives the workspace. To delete the
   workspace and its files for good, apply the permanent-delete setting before
   destroying. The workspace example has a variable for it:

   ```sh
   terraform apply -var='delete_permanently=true'
   terraform destroy -var='delete_permanently=true'
   ```

   Destroy reads the setting saved by the last apply. Use
   `examples/template` instead to try only a template.

## Provider configuration

```hcl
provider "kimchi" {
  organization_id = "..."                 # or KIMCHI_ORGANIZATION_ID (optional)
  api_url         = "https://api.cast.ai" # or KIMCHI_API_URL (optional)
}
```

| Attribute | Environment fallback | Description |
|---|---|---|
| `api_key` | `KIMCHI_API_KEY` | Required. Sent as `X-API-Key`. Never logged or included in errors. |
| `organization_id` | `KIMCHI_ORGANIZATION_ID` | Optional. If omitted, the provider calls `GET {api_url}/v1/organizations`; exactly one organization must be visible to the key. |
| `api_url` | `KIMCHI_API_URL` | Optional, defaults to `https://api.cast.ai`; the EU address is `https://api.eu.cast.ai`. A trailing slash is accepted. Plain `http` is allowed only for `localhost`, `127.0.0.1` and `[::1]`. |

Explicit configuration wins over the environment. Configuration values that
are unknown at plan time produce an error.

**Keep the API key in `KIMCHI_API_KEY`, not in the provider block.** Terraform
copies configuration into saved plan files, so putting the key in a `.tf` file
can expose it to anyone who can read those files.

For a pipeline, use a service account with the Owner role. A new service
account is a Viewer and can neither create nor change anything; change its
role in the console under Access control > Service accounts.

## Resource `kimchi_workspace_template`

```hcl
resource "kimchi_workspace_template" "backend" {
  name             = "backend"
  description      = "Backend services"
  cpu              = "4"
  memory           = "8Gi"
  storage          = "20Gi"
  devkit_packages  = ["python@3.12", "node@24"]
  network = {
    default = "deny"
    allowed = ["github.com"]
    denied  = []
  }
  startup_script   = "echo hello\n"
  files            = { ".config/tool.toml" = "a = 1\n" }
  keep_deleted_for = "168h"
}
```

| Attribute | Type | Description |
|---|---|---|
| `id` | computed string | Stable identifier. |
| `name` | required string | 1–63 chars; lowercase letters, digits, dots and dashes; must start and end with a letter or digit. Changing it replaces the template. |
| `description` | optional string | At most 1024 characters. |
| `cpu` | optional string | Kubernetes quantity, must be greater than 0 (for example `"500m"`, `"4"`). |
| `memory` | optional string | Kubernetes quantity, at least `1Mi`. |
| `storage` | optional string | Kubernetes quantity, at least `4Gi`. |
| `devkit_packages` | optional set of strings | Command-line tools that Kimchi installs with devkit. At most 50 entries, each 1–128 chars, in `[registry:]tool[@version]` format. Sent sorted. Only new workspaces get a later change. A package that cannot be installed does not stop the apply; see "When is it ready?". |
| `network` | optional object | `default` is `"deny"` (the default) or `"allow"`; `allowed` and `denied` are optional sets of at most 100 lowercase destinations each. Sent sorted. When `network` is omitted, workspaces have no internet access; `default = "allow"` opens it. |
| `startup_script` | optional string | At most 65536 bytes. Stored byte for byte. Only new workspaces get a later change. |
| `files` | optional map of strings | At most 32 entries, keyed by home-relative path. Stored byte for byte. Only new workspaces get a later change. |
| `keep_deleted_for` | optional string | `"0s"` or whole hours from `1h` to `2160h` (for example `"168h"`). Sent to the API as seconds. It only has an effect if the organization allows templates to set it. |

All optional attributes can be removed from configuration to clear them in the
API. Updates are full replacements; changing `name` is the only change that
replaces the resource.

Import an existing template by ID:

```sh
terraform import kimchi_workspace_template.backend <template-id>
```

## Resource `kimchi_workspace`

```hcl
resource "kimchi_workspace" "dev" {
  name                = "backend-dev"
  template            = kimchi_workspace_template.backend
  idle_timeout        = "4h"
  allow_restart       = true
  delete_permanently  = false

  timeouts = { create = "15m" }
}
```

| Attribute | Type | Description |
|---|---|---|
| `id` | computed string | Stable workspace identifier. It does not change during an update. |
| `name` | required string | Any text with at least one non-space character. Shown in the console and stored exactly as written. It does not have to be unique. Changing it renames the workspace. |
| `template` | required object | The template the workspace is created from and keeps following. See below. |
| `idle_timeout` | optional, computed string | How long the workspace may sit unused before Kimchi hibernates it. A Go duration in whole seconds: `"0s"` (never) or from `1h` to `876000h`. Omitting it preserves the current value. Equal durations in another spelling, such as `"240m"` and `"4h"`, do not cause a change. Set it when you create the workspace: Kimchi currently refuses a new value for an existing one. |
| `allow_restart` | optional, computed bool | Defaults to `false`. Lets Terraform restart a running workspace when a size or network change needs it. |
| `delete_permanently` | optional, computed bool | Defaults to `false`. When true, destroying removes the workspace and its files for good instead of archiving it. |
| `timeouts` | optional object | `create` and `update` timeouts. Both default to 10 minutes. |
| `status` | computed string | Last status seen, as the API spells it. Status changes by itself and does not cause a plan on its own. |
| `uri` | computed string | The workspace's address. It is set at creation and does not change. |

The `template` object has these attributes:

| Attribute | Type | Description |
|---|---|---|
| `id` | required string | UUID of the template. A template name is not accepted. |
| `cpu` | optional, computed string | CPU quantity. A value that is passed is managed by Terraform. |
| `memory` | optional, computed string | Memory quantity. A value that is passed is managed by Terraform. |
| `storage` | optional, computed string | Storage quantity. A value that is passed is managed by Terraform, but storage cannot shrink. |
| `network` | optional object | Network rules in the same form as the template's `network`. The API does not return a workspace's network rules. Removing a previously set value warns and sends the template's current rules during apply; if the template has none, the workspace has no internet access. |

Use `template = kimchi_workspace_template.backend` to pass the whole template.
Terraform ignores the template attributes that the workspace does not use. To
use a template managed elsewhere, pass only its ID:

```hcl
template = { id = "00000000-0000-0000-0000-000000000001" }
```

With only an ID, the template's size is not managed. More generally, a null
size value in this object is not managed. When size or network values are
passed, they must be the same as those in the template. Pass the values as they
are; equivalent quantities in another spelling count as equal.

Import a workspace that was created from a template by its ID:

```sh
terraform import kimchi_workspace.dev <workspace-id>
```

A workspace without a template cannot be imported. The API does not return a
workspace's network rules, so the first apply after an import sends the rules
that you pass in `template`. A running workspace restarts for that, which needs
`allow_restart = true`. If the imported state and configuration both have no
network rules, no network change is planned or sent.

## What Terraform does to a workspace

| When | What changes | What Terraform does |
|---|---|---|
| You edit the template | `cpu`, `memory`, `storage` or network rules | Updates the workspace in the same apply. Files stay. A running workspace must restart, which needs `allow_restart = true`. Without it, the plan warns and the apply stops at this workspace after changing the template. |
| You edit the template | Smaller `storage` | Keeps the current storage and warns that it cannot shrink. |
| You edit the template | `devkit_packages`, `startup_script`, `files` or `keep_deleted_for` | Leaves existing workspaces alone; only new workspaces get them. The plan says so. `terraform apply -replace=kimchi_workspace.dev` rebuilds the workspace, empty. See the lifecycle example below to do this on every package change. |
| You choose another template or rename the template | Template ID | The same workspace follows the new template's size and network rules. It keeps the packages, startup script and files it already has. |
| You remove `template.network` | Network rules | Applies the template's current rules. Without template rules, the workspace has no internet access. |
| Kimchi reports `TERMINATED` | Workspace lifecycle | Warns on every plan. Replace it for a new, empty one, or destroy it. |
| You edit the workspace | `name` | Renames the same workspace in place. |
| You edit the workspace | `idle_timeout` | Kimchi currently refuses this for an existing workspace, so the apply stops with an error. Put the old value back, or remove `idle_timeout` to keep the current one. |
| It hibernates by itself | Status | Nothing. Terraform never wakes it just because it is hibernated. |
| Someone changes it elsewhere | Name or size | The next plan shows the difference, and the apply puts back the configured value. |
| Someone changes it elsewhere | Network rules | Terraform cannot notice because the API does not return a workspace's network rules. |
| Someone deletes it elsewhere | Existence | The next apply creates a new, empty workspace. |
| You run `terraform destroy` | Default deletion | Archives the workspace. How long it can be restored depends on the organization's settings. The template is deleted too when Terraform manages it. |
| You run `terraform destroy` | `delete_permanently = true` | Deletes the workspace and its files for good. |
| You try to destroy it | `lifecycle { prevent_destroy = true }` | Terraform refuses to destroy it while this protection is present. |

A restart stops running programs and sessions. Files in the home directory
stay. A rebuild deletes the old workspace with its files and creates a new,
empty one. To rebuild whenever the packages change, use:

```hcl
lifecycle {
  replace_triggered_by = [kimchi_workspace_template.backend.devkit_packages]
}
```

## Whose workspace is it?

The workspace belongs to the owner of the API key. It gets that person's saved
secrets, exactly as if they had created it in the console. Terraform cannot
create a workspace for somebody else. Only its creator or an organization owner
can read, change or delete it. Organizations limit how many workspaces a person
can run at once and how big they are.

Workspaces that a service account creates belong to that service account.

## When is it ready?

Apply waits until Kimchi says twice in a row that the workspace is ready
(`ACTIVE`, or `SUSPENDED` when it is hibernated). That does not prove that every
package was installed or that the startup script succeeded. The **Logs** tab on
the workspace's page in the Kimchi console shows that.

## Tests

```sh
make test      # unit tests: conversion, validation, errors, retry
make testacc   # acceptance tests with the real Terraform binary
make lint      # go vet, gofmt check and golangci-lint
make generate  # regenerate the API client from the published API description
```

`make generate` downloads the API description that the client is generated
from (`https://api.cast.ai/spec/ai-optimizer/openapi.yaml`) and needs
network access. The list operations are left out on purpose. A weekly
workflow regenerates the client and fails when the published description
changed something in it.

`make testacc` runs `terraform-plugin-testing` and the examples' Terraform
tests against an in-process fake Kimchi API (`httptest`). It needs no internet
access and no real credentials. Tests that run Terraform clear `KIMCHI_*` and
`TF_*` from its environment and run without `terraform init`. They find
Terraform in this order:

1. `TF_ACC_TERRAFORM_PATH`, when set.
2. `terraform` on `PATH`.
3. `~/.local/bin/terraform`.

If none is available, install Terraform or set its path explicitly:

```sh
make testacc TF_ACC_TERRAFORM_PATH=/path/to/terraform
```

The acceptance tests cover empty API fields, drift, import, replacement,
network removal, ended workspaces, restart rules, deletion, error messages,
and workspace readiness.

### Test with Terraform

The examples also contain tests in Terraform's own format. To run the workspace
tests against a real organization, first build the provider and set up dev
overrides as above. Then set the CLI config and credentials and run:

```sh
export TF_CLI_CONFIG_FILE=/absolute/path/to/dev.tfrc
export KIMCHI_API_KEY=your-api-key
export KIMCHI_ORGANIZATION_ID=your-organization-id
cd examples/workspace
terraform test
```

The test uses the names `terraform-test-template` and
`terraform-test-workspace`, so it does not collide with an applied example. It
has six runs: create, change memory, change packages and rename the workspace,
plus two runs that check that nothing is left to change after creating and
after changing the memory. The test also checks that memory updates and
renaming keep the same workspace, and that package-only template changes leave
it alone. The template example has its own test suite in
`examples/template`.

The workspace test starts a real machine for a few minutes, which may cost
money. At the end it deletes its workspace and template for good. If a test was
interrupted, delete anything with those test names in the Kimchi console.

## Layout

- `main.go` – provider server entry point
- `internal/provider` – provider schema, resources, validators, plan modifiers,
  conversion, and tests, including the fake API
- `internal/kimchiapi` – generated client (`client_gen.go`) plus handwritten
  authentication, organization lookup, error and retry logic
- `examples/template` – a workspace template and its Terraform tests
- `examples/workspace` – a template, a workspace, and their Terraform tests

## License

Apache License 2.0; see [LICENSE](LICENSE).
