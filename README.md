# Terraform provider for Kimchi

This is a Terraform provider for [Kimchi](https://kimchi.dev). It manages
workspace templates, workspaces, organization-wide workspace settings, secrets,
connections to image registries, people in an organization, and budgets. A
template is a saved recipe (size, tools, network rules). A workspace is the
cloud machine that a developer works in. Workspace settings control deletion
retention for new workspaces. A secret is a value that Kimchi adds to requests
to one host. An image registry stores container images. A budget is a monthly
spend limit (per API key, user, team or organization). The
`kimchi_organizations` data source lists the organizations the API key can
access.

**Status: early release (0.x).** The provider works and it is tested, but
attributes may still change between minor versions. Read the release notes
before upgrading. `kimchi_workspace_template`, `kimchi_workspace`,
`kimchi_workspace_settings`, `kimchi_secret`, `kimchi_image_registry`,
`kimchi_member`, `kimchi_api_key_budget`, `kimchi_user_budget`,
`kimchi_team_budget` and `kimchi_organization_budget` are implemented, as is
the `kimchi_organizations` data source.

Terraform compares your configuration with the resources that exist.
`terraform plan` previews a change. `terraform apply` makes it.
`terraform destroy` removes the resources managed by that configuration.

## Install

Declare the provider in your configuration:

```hcl
terraform {
  required_providers {
    kimchi = {
      source  = "getkimchi/kimchi"
      version = "~> 0.1"
    }
  }
}
```

Then run:

```sh
terraform init
```

Terraform downloads the provider from the Terraform Registry. Set the API key
and, when the key can see several organizations, the organization ID:

```sh
export KIMCHI_API_KEY=your-api-key
export KIMCHI_ORGANIZATION_ID=your-organization-id
```

The EU API address is selected with `KIMCHI_API_URL`
(`https://api.eu.cast.ai`). Then check what Terraform would do:

```sh
terraform plan
```

The reference documentation for every resource and data source lives at
[registry.terraform.io/providers/getkimchi/kimchi/latest/docs](https://registry.terraform.io/providers/getkimchi/kimchi/latest/docs).

## Requirements

- Go 1.26.0 or later (to build)
- Terraform 1.6 or later; `kimchi_secret` and `kimchi_image_registry` need
  1.11 or later (tested with 1.6.6, 1.9.8, 1.11.4 and 1.17.3)
- A Kimchi API key for real use; tests with the fake API need no credentials
  and do not contact Kimchi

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

For a pipeline, use a service account with the Member role. It can create
templates, workspaces and secrets, and change what it created itself. It
needs the Owner role only for templates and workspaces that somebody else
created. A new service account is a Viewer and can neither create nor change
anything; change its role in the console under Access control > Service
accounts. Connecting a registry, changing workspace settings or managing people
needs the API key of a person who is an organization owner, so keep these in a
configuration of their own when the rest is applied by a pipeline; the template
then uses the image address as plain text. A service account cannot invite
people, even when it is an owner.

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
| `devkit_packages` | optional set of strings | Command-line tools that Kimchi installs with devkit. At most 50 entries, each 1–128 chars, in `[registry:]tool[@version]` format. Sent sorted. Only new workspaces get a later change. A package that cannot be installed does not stop the apply; see "When is it ready?". Cannot be combined with `image`. |
| `image` | optional string | Container image address with a tag or digest, without a URL scheme. At most 1024 characters. Only new workspaces get a later change. |
| `image_user` | optional object | User and group for workspaces in the image: optional `uid`, `gid`, `username`, `home`, `working_dir` and `shell`. Unset fields are read from the image. Requires `image`; only new workspaces get a later change. |
| `image_status` | computed string | Image preparation status: `READY`, `IMPORTING` or `FAILED`. Empty without `image`. |
| `timeouts` | optional object | `create` and `update` timeouts for waiting for an image. Both default to 1 hour. |
| `network` | optional object | `default` is `"deny"` (the default) or `"allow"`; `allowed` and `denied` are optional sets of at most 100 lowercase destinations each. Sent sorted. When `network` is omitted, workspaces have no internet access; `default = "allow"` opens it. |
| `startup_script` | optional string | At most 65536 bytes. Stored byte for byte. Only new workspaces get a later change. |
| `files` | optional map of strings | At most 32 entries, keyed by home-relative path. Stored byte for byte. Only new workspaces get a later change. |
| `keep_deleted_for` | optional string | `"0s"` or whole hours from `1h` to `2160h` (for example `"168h"`). Sent to the API as seconds. The organization-wide `allow_template_keep_deleted_for` setting controls whether new workspaces may use it. |

All optional attributes can be removed from configuration to clear them in the
API. Updates are full replacements; changing `name` is the only change that
replaces the resource.

Import an existing template by ID:

```sh
terraform import kimchi_workspace_template.backend <template-id>
```

### Use your own image

A container image holds the system for a workspace.

What the image needs:

- It brings its own tools. Kimchi does not install coding agents, the Kimchi CLI or dependencies in it.
- Workspaces do not run as root.
- Files that the image has in the home folder are not visible in a workspace.
- It needs glibc 2.28 or newer, for example Debian 10, Ubuntu 20.04 or later. Alpine images are not supported.
- It has to be built for `linux/amd64`.

First connect its registry, then use its host in the image address:

```hcl
resource "kimchi_workspace_template" "app" {
  name  = "app"
  image = "${kimchi_image_registry.company.host}/team/app:1.2"
}
```

The reference makes Terraform connect the registry before saving the template
and remove the registry after removing the template. If you write the address
as plain text, use `depends_on = [kimchi_image_registry.company]` in the
template instead.

The address needs a tag, such as `:1.2`, or a digest, such as
`registry.example.com/team/app@sha256:...`. A tag names a version; a digest
identifies exact image content. The tag `latest` is refused. Kimchi resolves a
tag to an exact version once, when it saves the template. Pushing another image
to the same tag does not change the template. Use a new tag, or a digest, which
never changes.

Apply waits until the image is ready, for at most 1 hour. Set `timeouts` to
change that:

```hcl
timeouts = { create = "2h", update = "2h" }
```

When an image changes, new workspaces get the last image that worked until the
new one is ready. If preparation fails or the wait times out during creation,
the template still exists but Terraform taints it: the next apply replaces it.
Run `terraform untaint kimchi_workspace_template.app` to keep it instead; the
next apply then tries an update. After a failure or timeout during an update,
the template is not tainted and the next apply tries again. When preparing an
image failed, `terraform plan` shows a warning with the reason.

Usually `image_user` is not needed: Kimchi reads the user and its settings from
the image. It helps when the image names no user or names the wrong one:

```hcl
image_user = {
  username    = "app"
  uid         = 1000
  gid         = 1000
  home        = "/home/app"
  working_dir = "/home/app/src"
  shell       = "/bin/sh"
}
```

`username` is the account name; `uid` and `gid` are its numeric user and group
IDs (1 to 2147483647, not root); `home` is its home directory; `working_dir` is
the initial directory and must be inside `home`; and `shell` is the full path
to its shell. Leave fields that should come from the image out. `working_dir`
requires `home`. Only new workspaces get a change to these settings; existing
workspaces keep their user. With wrong values, a workspace may not start.

`image` and `devkit_packages` cannot be combined.
`startup_script`, `files`, `network`, `cpu`, `memory` and `storage` work as
before. Existing workspaces keep the image they were created with; only new
workspaces get another image. Use the lifecycle rule below to replace managed
workspaces when the image changes. Without `image`, workspaces use the default
image. Removing `image` returns new workspaces to it.

## Resource `kimchi_image_registry`

The console calls these connections **Container registries**. This resource
stores the login for one registry so that workspace templates can use its
images.

```hcl
resource "kimchi_image_registry" "company" {
  name     = "Company registry"
  host     = "registry.example.com"
  username = "robot"
  token    = var.registry_token
}

variable "registry_token" {
  type      = string
  sensitive = true
  ephemeral = true
}
```

| Attribute | Type | Description |
|---|---|---|
| `id` | computed string | Stable identifier. It does not change during an update. |
| `name` | required string | Unique name shown in the console. 1–255 characters, not blank, with no white space at either end. Changing it renames the same connection without sending the token again. |
| `host` | required string | Lowercase registry host without a scheme or path, such as `registry.example.com` or `docker.io`. At most 255 characters. Another host replaces the connection. `docker.io` and `index.docker.io` are the same registry; changing between them changes nothing. |
| `username` | required string | Registry user name. 1–255 characters, not blank, with no white space at either end. Changing it updates the same connection and sends the token again. |
| `token` | required, sensitive, write-only string | 1–8192 characters. White space around it is removed. Terraform 1.11 or later is required. Changing it updates the same connection. |
| `token_updated_at` | computed string | Time at which Terraform last sent a full login update: at creation, after a token or username change, after import, or after a change made elsewhere. |

Only an organization owner can connect, change or remove a registry. Run
Terraform with the API key of a person who is an owner.

The token is kept [as described for
`kimchi_secret`](#resource-kimchi_secret). That section also explains ephemeral
variables and saved plan files.

If the registry login stops working, the next plan warns **The registry login
does not work** but shows no change by itself. Check the username, set a new
token and run Terraform again. If somebody changes the registry elsewhere, the
next plan warns; the apply restores the configured name and username and sends
the configured token again, because Terraform cannot see whether that token
changed. If somebody deletes it elsewhere, the next apply creates it again.

Import an existing connection by ID:

```sh
terraform import kimchi_image_registry.company <registry-id>
```

The first apply after import sends the configured token.

Destroy removes the connection and its token from Kimchi. Template images that
are ready keep working; images still being prepared fail.

See `examples/image` for a complete example and its Terraform tests.

## Resource `kimchi_workspace_settings`

This resource manages the deletion settings of the configured organization.
One organization has one set of settings. These are the settings shown in the
console on the Workspace settings page: "Keep deleted data for" and "Allow
custom period per template". Applying changes the existing settings.

```hcl
resource "kimchi_workspace_settings" "company" {
  keep_deleted_for                = "720h"
  allow_template_keep_deleted_for = false
}
```

| Attribute | Type | Description |
|---|---|---|
| `id` | computed string | The organization ID. |
| `keep_deleted_for` | required string | Whole hours from `1h` to `2160h` (90 days), for example `"168h"`. Equal durations in another spelling do not cause a change. `"0s"` is not allowed here, but a template may use it. |
| `allow_template_keep_deleted_for` | optional, computed bool | Defaults to `true`. When false, a template's `keep_deleted_for` is ignored and the organization-wide value is used. |

A workspace gets these values when it is created. A change only affects
workspaces created later; existing workspaces keep their values.

Only an organization owner can change these settings. Run Terraform with the
API key of a person who is an owner. A Viewer can read them but cannot save
them.

If custom settings were saved before Terraform manages them and differ from
the configuration and the platform defaults, the plan warns and shows the
current values. Use those values in the configuration to keep them. Applying
replaces the current settings.

Import the settings with the configured organization ID:

```sh
terraform import kimchi_workspace_settings.company <organization-id>
```

An ID for another organization is refused.

Destroy puts the platform defaults back: at the moment, deleted data is kept
for 30 days and templates may set their own time. It stops without changing
anything if the API does not say what the default is.

See `examples/settings` for a complete example and its Terraform tests.

## Resource `kimchi_member`

This resource manages one person's access to the configured organization. A
person can have several roles in the console; the highest one counts. This
resource can invite the person or change their organization role. It never
changes another person's role. Roles for single clusters and roles that come
from a group or from single sign-on are not changed here.

```hcl
resource "kimchi_member" "ana" {
  email = "ana@example.com"
  role  = "member"
}
```

For several people, use a map from email addresses to roles:

```hcl
locals {
  people = {
    "ana@example.com" = "member"
    "bea@example.com" = "viewer"
  }
}

resource "kimchi_member" "people" {
  for_each = local.people

  email = each.key
  role  = each.value
}
```

| Attribute | Type | Description |
|---|---|---|
| `email` | required string | The person's plain email address. Letter case is ignored for matching and the configured spelling is kept. Requests use lower case. Changing to another person replaces the resource. |
| `role` | required string | `"owner"`, `"member"` or `"viewer"`. When a person has several roles, the highest one counts. Equivalent console role names are treated as the same role. |
| `id` | computed string | The email address in lower case. |
| `status` | computed string | `"invited"` or `"active"`. |
| `user_id` | computed string | The person's user ID after they join; `null` while invited. Two accounts with the same email and no existing `user_id` are refused. |

Each person belongs in one `kimchi_member` block only. A person without an
open invitation is invited once. A matching open invitation is taken over
without sending another email. A different role replaces the invitation and
older spellings of the address are cancelled. An invitation stays open for
up to 5 days. Inviting requires the API key of a person who is an organization
owner. A service account cannot invite people, regardless of its role. In an
organization that also has roles without the Kimchi prefix, open invitations
made for the Cast AI product are left alone, unless they are for exactly the
same spelling of the address: a new invitation replaces those.

### What Terraform does to a person

| When | What Terraform does |
|---|---|
| The block is new and the person is there | Takes over their membership without sending an invitation. The plan warns and shows the current role. |
| The block is new and an invitation is open | Takes over a matching invitation, or replaces one with another role. |
| The person or invitation is new | Sends one invitation and checks that it is visible in the configured organization. |
| You change an invited person's role | Sends a new invitation with that role and cancels older invitations. `status` and `user_id` are unknown until apply. |
| You change an active person's role | Adds the wanted role before lowering higher roles. Extra lower roles stay. `status` and `user_id` stay known. |
| An invitation expires or is cancelled | Removes the resource from state with a warning. Applying sends a new invitation. |
| An active person leaves elsewhere | Removes the resource from state with a warning. Applying invites them again; remove the block if they left on purpose. |
| You rename or move the block, or remove one of two blocks for the same person | Stops the plan because another block keeps the person. Use a `moved` block or `terraform state mv` after a rename; if two blocks managed the person, use `terraform state rm ADDRESS` to forget the extra one. |
| You remove the block | Cancels their open invitations or removes the person and their access. Their API keys stop working. Workspaces are not removed. |

For example, this moves `kimchi_member.ana` to the matching entry in the
`for_each` example above:

```hcl
moved {
  from = kimchi_member.ana
  to   = kimchi_member.people["ana@example.com"]
}
```

Add the block and run `terraform plan` again. You can use `terraform state mv`
with the same addresses instead. If two blocks managed the same person, use
`terraform state rm ADDRESS` to forget the extra block, then plan again.

A removed person's workspaces keep running and cost money until an owner
deletes them. The destroy plan warns about this before removing access.

Terraform refuses to change the role of the person whose key runs Terraform.
Ask another owner to make that change. It also refuses to lower or remove the
last owner. Removing the caller or last owner's block only stops Terraform
managing them; they stay in the organization. These checks run during plan
and again against fresh data during apply. When two owners are lowered in one
apply, the second change stops.

Higher roles supplied by single sign-on, a parent organization or the system
are not lowered. Roles for other organizations, single clusters or other
resources are not changed. Roles that come from groups add up, and the
highest one counts. This resource does not manage groups or single sign-on.
The plan reports when such a higher role prevents a requested change.

If a write has no clear response, Terraform does not repeat it. It reads the
organization again to check whether the change happened. A confirmed invitation
gets a warning because its email may not have been sent. To send it again, use
`terraform apply -replace=...`. Use `-replace` only for open invitations: on a
person who has already joined, it removes them from the organization and
invites them again. Otherwise the error says that another Terraform run checks
the current state first.

### Import people

Import one person by email in any letter case:

```sh
terraform import kimchi_member.ana Ana@example.com
```

For a `for_each` map, add an import block for each entry and run apply:

```hcl
import {
  for_each = local.people

  to = kimchi_member.people[each.key]
  id = each.key
}
```

A missing person and open invitation gives a not-found error. After import,
the plan is empty when the configured role already counts for that person.

See `examples/people` for a complete example and its Terraform tests.

## Budgets

Four resources manage monthly spend limits: one per API key, one per user,
one per team and one for the whole organization. A limit is an amount in USD,
written as text with at most six decimals, and counts for the current month.

```hcl
resource "kimchi_api_key_budget" "ci" {
  api_key_id       = "44444444-4444-4444-4444-444444444444"
  budget_limit_usd = "100.00"
}
```

```hcl
resource "kimchi_user_budget" "ana" {
  user_id          = kimchi_member.ana.user_id
  limit_type       = "capped"
  budget_limit_usd = "500.00"
}
```

```hcl
resource "kimchi_team_budget" "platform" {
  team_id          = "55555555-5555-5555-5555-555555555555"
  budget_type      = "pooled"
  budget_limit_usd = "1000.00"
}
```

```hcl
resource "kimchi_organization_budget" "pooled" {
  budget_type      = "pooled"
  budget_limit_usd = "10000.00"
}
```

| Attribute | Type | Description |
|---|---|---|
| `api_key_id` | required string (`kimchi_api_key_budget`) | The API key whose spend the budget limits. |
| `user_id` | required string (`kimchi_user_budget`) | The user's ID, a UUID, not the email. `kimchi_member` has it as `user_id` once the person has joined. |
| `team_id` | required string (`kimchi_team_budget`) | The team whose spend the budget limits. |
| `budget_type` | string (team, organization) | `per_user` or `pooled`. Required for the organization, which has one budget per type. On a team, not set means `per_user` for a new budget and the current type for an existing one. |
| `limit_type` | optional string (user) | `capped` (default), `unlimited` or `inherit`. |
| `budget_limit_usd` | string | Monthly limit in USD. Required, except for a user budget that is `unlimited` or `inherit`. |
| `provider_budgets` | optional list | Limits for single providers: set either `provider` (for example `"openai"`) or `provider_id`, with `limit_type` `capped`, `unlimited` or `disabled`. |
| `organization_id` | optional string | Defaults to the provider's organization. |
| `id` | computed string | The budget owner: the API key, user or team ID, or the budget type for the organization. |
| `total_spend_usd`, `usage_pct`, `exhausted` | computed | Spend status for the current month. |
| `resolved_budget_limit_usd`, `resolved_budget_type` | computed string (user) | The effective limit when it is inherited. |

In plain words: a limit of `0` means no limit, it does not stop spending; a
user budget uses `limit_type = "unlimited"` instead. `provider_budgets` caps
single providers on top of the total; the provider must be connected to the
organization, otherwise apply reports which limit was not saved. Removing a
block removes the limit.

A budget that already exists is not replaced: apply stops and shows the
import command. Import by ID (the owner's ID, or `per_user` / `pooled` for the
organization; put `ORGANIZATION_ID/` in front when the budget is in another
organization than the provider's) or by identity (Terraform 1.12 or later).

See `examples/budget` for a complete example and its Terraform tests.

## Data source `kimchi_organizations`

Lists the organizations that the API key can access, ordered by ID. It also
works when the key can see several organizations and none is chosen, so it can
be used to find the ID. When `organization_id` of the provider is used by a
resource, it must be known at plan time, so set the ID in the provider block of
a later run, not from this data source in the same run.

```hcl
data "kimchi_organizations" "all" {}

output "organization_ids_by_name" {
  value = [for org in data.kimchi_organizations.all.organizations : org.id if org.name == "My organization"]
}
```

Names are not unique: the API key can see several organizations with the same
name, so the list can hold more than one ID.

| Attribute | Type | Description |
|---|---|---|
| `organizations` | computed list | One `id` (UUID) and `name` per accessible organization, ordered by ID. |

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
| You edit the template | `devkit_packages`, `image`, `startup_script`, `files` or `keep_deleted_for` | Leaves existing workspaces alone; only new workspaces get them. The plan says so. `terraform apply -replace=kimchi_workspace.dev` rebuilds the workspace, empty. See the lifecycle example below to do this on every package or image change. |
| You choose another template or rename the template | Template ID | The same workspace follows the new template's size and network rules. It keeps the packages, image, startup script and files it already has. |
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
empty one. To rebuild whenever the packages or image change, use:

```hcl
lifecycle {
  replace_triggered_by = [
    kimchi_workspace_template.backend.devkit_packages,
    kimchi_workspace_template.backend.image,
  ]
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

## Resource `kimchi_secret`

A secret stores a value that Kimchi adds only to requests for one host.

```hcl
resource "kimchi_secret" "api" {
  name         = "api-token"
  host         = "api.example.com"
  value        = var.api_token
  available_to = "me"

  header = { name = "Authorization" }
}
```

| Attribute | Type | Description |
|---|---|---|
| `id` | computed string | Stable identifier. It does not change during an update. |
| `name` | required string | 1–255 characters, with at least one non-space character. Shown in the console and stored exactly as written. It does not have to be unique. |
| `host` | required string | 1–255 lowercase characters, without spaces, a URL scheme, a port or a path. A wildcard is allowed only at the beginning, as in `*.example.com`. A wildcard host also covers the domain itself: `*.example.com` matches `example.com`. |
| `value` | required, write-only string | 1–4096 characters. Sensitive; Terraform 1.11 or later is required. |
| `available_to` | required string | `"organization"` or `"me"`; there is deliberately no default. |
| `header` | optional object | `name` is the required, non-empty header name. `format` is optional and computed, defaults to `"Bearer {}"`, and must contain `{}` exactly once. |
| `basic_auth` | optional object | `username` is the required, non-empty basic-auth user name. The secret value is the password. |
| `query_parameter` | optional object | `name` is the required, non-empty query parameter name. |
| `value_updated_at` | computed string | Time at which Terraform last sent the secret value. |

Set exactly one of `header`, `basic_auth` and `query_parameter`.

A workspace sees only a placeholder in an environment variable named after the
secret: `github-token` becomes `GITHUB_TOKEN`, and a secret for `github.com`
becomes `GH_TOKEN`. Programs use that variable. The variable name is fixed
when a workspace gets the secret. After a rename, existing workspaces keep the
old variable name and new workspaces use the new one. Kimchi puts the real value
into requests to `host`, and only there: into the named header, as the basic
auth password, or into the query parameter.

`available_to = "organization"` makes the secret available to everyone in the
organization. `"me"` limits it to the person or service account whose API key
created it.

Only the person or service account that created a secret can change or delete
it. An organization owner cannot. So always run Terraform for a secret with the
same identity; for a pipeline, let its service account create the secret from the
start. To move a secret to another identity, destroy it with the old API key and
create it with the new one.

The value itself never appears in state or in what the provider reports.
Terraform stores a salted hash in private resource state to notice a change;
the value cannot be read back from that hash. A short or easily guessed value
could still be guessed from it, so protect the state file as usual. A value that
is different on every run is sent on every apply.

Use an ephemeral variable or an ephemeral resource, for example one that reads
from a vault. A value written directly into a `.tf` file or passed as an
ordinary variable can still end up in a saved plan file; that is how Terraform
works. Read files with `trimspace(file("token.txt"))`: a line break at the end
breaks a header.

## What Terraform does to a secret

Changing `name`, `host`, the injection kind, `available_to` or `value` updates
the same secret; none of these changes replaces it.

| When | What changes | What Terraform does |
|---|---|---|
| You edit the secret | `name` | Renames the same secret in place and sends the value again. |
| You edit the secret | `value` | Sends the new value. Running workspaces use it at once. `value_updated_at` changes. |
| You edit the secret | `host` or injection kind | Updates the same secret and sends the value again. A running workspace gets the new host or kind after a restart; hibernate and wake is enough. |
| You edit the secret | `available_to` | Changes who may use the same secret. Its ID does not change. Changing only `available_to` does not send the value. |
| You create a workspace | Secrets available to it | A new workspace gets all secrets that its owner may use. |
| You create a secret | Existing workspaces | They do not get the new secret. When one configuration creates both, use `depends_on = [kimchi_secret.api]` in the workspace so the secret exists first. |
| Someone changes it elsewhere | Secret | The next plan warns. Terraform cannot see whether the value changed, so the apply sends the configured value again. |
| Someone deletes it elsewhere | Existence | The next apply creates the secret again. |
| You run `terraform destroy` | Existence | Deletes the secret at once, also for running workspaces. |
| You import it by ID | State | The first apply sends the configured value because Kimchi never shows a value. Only header, basic-auth and query-parameter secrets can be imported. |

Import an existing secret by ID:

```sh
terraform import kimchi_secret.api <secret-id>
```

See `examples/secret` for a complete example and its Terraform tests.

## Development

### Build

```sh
make build
```

This produces `terraform-provider-kimchi` in the repository root. The version
reported to the API in the `User-Agent` header defaults to `dev`; override it
with `make build VERSION=0.1.0`. Run `./terraform-provider-kimchi -debug` to
start the provider in debug mode.

### Try it locally (dev overrides)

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

## Tests

```sh
make test      # unit tests: conversion, validation, errors, retry
make testacc   # acceptance tests with the real Terraform binary
make lint      # go vet, gofmt check and golangci-lint
make generate  # regenerate the API client from the published API description
make docs      # regenerate docs/ from the provider schemas and examples
```

`make generate` downloads the two published API descriptions that the clients
are generated from (`https://api.cast.ai/spec/ai-optimizer/openapi.yaml` and
`https://api.cast.ai/v1/spec/openapi.json`) and needs network access. Unused
operations are left out of the generated clients. A weekly workflow regenerates
the clients and fails when a published description changes them.

`make docs` runs tfplugindocs and rewrites `docs/` from the provider schemas,
the examples and `templates/index.md`. Commit the result when a schema or an
example changes; a workflow fails when `docs/` is not up to date.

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

The acceptance tests cover empty API fields, secret and registry updates,
values that never show up, drift, import, replacement, custom images, network
removal, ended workspaces, restart rules, deletion, error messages, and
readiness.

A few budget tests talk to the real Kimchi API. Set `KIMCHI_LIVE_TESTS=1`
together with `KIMCHI_API_KEY` and `KIMCHI_LIVE_ORGANIZATION_ID` to run them,
and optionally `KIMCHI_LIVE_API_KEY_ID` to also test the budget of that API
key. They change real budgets in that organization and stop when a budget is
already there. Without these variables they skip.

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
it alone. The template, secret, image and settings examples have their own test
suites in `examples/template`, `examples/secret`, `examples/image`,
`examples/settings` and `examples/people`.

Warning: the people test in `examples/people` sends real invitation emails on
a real organization to the addresses in the test. Its example.com addresses
reach nobody. It cancels those open invitations at the end. Use a test
organization and only addresses whose owners have agreed to receive email.

Warning: the settings test in `examples/settings` replaces the organization's
workspace settings on a real organization and leaves the platform defaults, not
the earlier values, at the end. Run it only on a test organization or against
the fake API.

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
- `examples/secret` – a secret and its Terraform tests
- `examples/image` – an image registry, a template with an image, and their Terraform tests
- `examples/settings` – organization workspace settings and their Terraform tests
- `examples/people` – organization members and their Terraform tests
- `examples/budget` – the four budget resources and their Terraform tests
- `examples/organizations` – the organizations data source and its Terraform tests
- `examples/provider` – the provider example shown on the documentation start page
- `examples/resources` – one example (and import command) per resource, shown on
  its documentation page
- `examples/data-sources/kimchi_organizations` – the data source example shown on
  its documentation page

## License

Apache License 2.0; see [LICENSE](LICENSE).
