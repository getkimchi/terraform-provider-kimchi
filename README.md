# Terraform provider for Kimchi (early prototype)

This is a Terraform provider for [Kimchi](https://kimchi.dev) workspace
templates: saved recipes (size, tools, network rules) from which developers
create cloud workspaces.

**Status: early prototype.** Only `kimchi_workspace_template` is implemented.
There is no data source and no list operation. The provider deliberately never
calls the API's list endpoint because listing templates has a server-side side
effect (it creates a starter template in an empty organization).

## Requirements

- Go 1.27 or later (to build)
- Terraform 1.x (tested with 1.17.3)
- A Kimchi API key for real use; tests need no credentials and no network

## Build

```sh
make build
```

This produces `terraform-provider-kimchi` in the repository root. The version
reported to the API in the `User-Agent` header defaults to `dev`; override it
with `make build VERSION=0.1.0`.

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

4. Run Terraform from the example directory:

   ```sh
   cd examples/basic
   terraform plan
   terraform apply
   ```

   Terraform prints a warning that the provider is a dev override; that is
   expected. `terraform init` does not need to download anything in this mode.

## Provider configuration

```hcl
provider "kimchi" {
  organization_id = "..."                  # or KIMCHI_ORGANIZATION_ID (optional)
  api_url         = "https://api.cast.ai"  # or KIMCHI_API_URL (optional)
}
```

| Attribute | Environment fallback | Description |
|---|---|---|
| `api_key` | `KIMCHI_API_KEY` | Required. Sent as `X-API-Key`. Never logged or included in errors. |
| `organization_id` | `KIMCHI_ORGANIZATION_ID` | Optional. If omitted, the provider calls `GET {api_url}/v1/organizations`; exactly one organization must be visible to the key. |
| `api_url` | `KIMCHI_API_URL` | Optional, defaults to `https://api.cast.ai`. A trailing slash is accepted. Plain `http` is allowed only for `localhost`, `127.0.0.1` and `[::1]`. |

Explicit configuration wins over the environment. Configuration values that
are unknown at plan time produce an error.

**Keep the API key in `KIMCHI_API_KEY`, not in the provider block.** Terraform
copies configuration into saved plan files, so putting the key in a `.tf` file
can expose it to anyone who can read those files. The API key's role must allow
creating and changing workspace templates. Only a template's creator or an
organization owner can change it.

## Resource `kimchi_workspace_template`

```hcl
resource "kimchi_workspace_template" "backend" {
  name             = "backend"
  description      = "Backend services"
  cpu              = "4"
  memory           = "8Gi"
  storage          = "20Gi"
  packages         = ["python@3.12.4", "node@22.11.0"]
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
| `packages` | optional set of strings | At most 50 entries, each 1–128 chars, `[registry:]tool[@version]`. Sent sorted. |
| `network` | optional object | `default` is `"deny"` (the default) or `"allow"`; `allowed` and `denied` are optional sets of at most 100 lowercase destinations each. Sent sorted. When `network` is omitted, workspaces use the organization's network policy. |
| `startup_script` | optional string | At most 65536 bytes. Stored byte for byte. |
| `files` | optional map of strings | At most 32 entries, keyed by home-relative path. Stored byte for byte. |
| `keep_deleted_for` | optional string | `"0s"` or whole hours from `1h` to `2160h` (for example `"168h"`). Sent to the API as seconds. |

All optional attributes can be removed from configuration to clear them in the
API. Updates are full replacements; changing `name` is the only change that
replaces the resource.

Import an existing template by ID:

```sh
terraform import kimchi_workspace_template.backend <template-id>
```

## Tests

```sh
make test      # unit tests: conversion, validation, errors, retry
make testacc   # acceptance tests with the real Terraform binary
make lint      # go vet + gofmt check
make generate  # regenerate the API client from internal/kimchiapi/openapi.yaml
```

`make testacc` runs `terraform-plugin-testing` against an in-process fake
Kimchi API (`httptest`). It needs no internet access and no real credentials,
and it clears `KIMCHI_*` from the environment first. It uses the Terraform
binary at `~/.local/bin/terraform` by default; override it with:

```sh
make testacc TF_ACC_TERRAFORM_PATH=/path/to/terraform
```

The acceptance tests cover all three ways the API can return empty fields
(omitted, `null`, and empty values), plus drift, import, replacement,
error messages, and that create uses only the POST response even when an
immediate read would fail.

## Layout

- `main.go` – provider server entry point
- `internal/provider` – provider schema, resource, validators, plan modifiers,
  conversion, and tests
- `internal/kimchiapi` – generated client (`client_gen.go`) plus handwritten
  authentication, organization lookup, error and retry logic
- `internal/kimchiapi/openapi.yaml` – trimmed OpenAPI document (create, get,
  update, delete only)
- `examples/basic` – a complete example
