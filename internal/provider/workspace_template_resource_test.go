package provider

import (
	"context"
	"fmt"
	"log"
	"os"
	"regexp"
	"testing"

	frameworkprovider "github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/providerserver"
	"github.com/hashicorp/terraform-plugin-go/tfprotov6"
	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/terraform"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const testResourceAddress = "kimchi_workspace_template.test"

var testAccProtoV6ProviderFactories = map[string]func() (tfprotov6.ProviderServer, error){
	"kimchi": providerserver.NewProtocol6WithError(New("test")()),
}

// Live-test settings are captured before TestMain unsets provider variables.
var (
	liveTestsEnabled   = os.Getenv("KIMCHI_LIVE_TESTS") == "1"
	liveAPIKey         = os.Getenv("KIMCHI_API_KEY")
	liveAPIURL         = os.Getenv("KIMCHI_API_URL")
	liveOrganizationID = os.Getenv("KIMCHI_LIVE_ORGANIZATION_ID")
	liveAPIKeyID       = os.Getenv("KIMCHI_LIVE_API_KEY_ID")
)

func TestMain(m *testing.M) {
	if os.Getenv(testProviderServerEnv) != "" {
		opts := providerserver.ServeOpts{Address: "registry.terraform.io/getkimchi/kimchi"}
		testProvider := &kimchiProvider{version: "test", workspacePollInterval: testWorkspacePollInterval}
		factory := func() frameworkprovider.Provider { return testProvider }
		if err := providerserver.Serve(context.Background(), factory, opts); err != nil {
			log.Fatal(err)
		}
		return
	}

	for _, key := range []string{"KIMCHI_API_KEY", "KIMCHI_ORGANIZATION_ID", "KIMCHI_API_URL"} {
		_ = os.Unsetenv(key)
	}
	_ = os.Setenv("TF_ACC_PROVIDER_NAMESPACE", "getkimchi")
	os.Exit(m.Run())
}

func testAccTerraformBlock() string {
	return `
terraform {
  required_providers {
    kimchi = {
      source = "getkimchi/kimchi"
    }
  }
}
`
}

func testAccProviderConfig(serverURL string) string {
	return testAccTerraformBlock() + fmt.Sprintf(`
provider "kimchi" {
  api_url         = %q
  api_key         = "test-key"
  organization_id = "org1"
}
`, serverURL)
}

func testAccProviderConfigNoOrg(serverURL string) string {
	return testAccTerraformBlock() + fmt.Sprintf(`
provider "kimchi" {
  api_url = %q
  api_key = "test-key"
}
`, serverURL)
}

func testAccProviderConfigWithKey(serverURL, apiKey string) string {
	return testAccTerraformBlock() + fmt.Sprintf(`
provider "kimchi" {
  api_url         = %q
  api_key         = %q
  organization_id = "org1"
}
`, serverURL, apiKey)
}

func testAccImportStateIDFunc(resourceName string) resource.ImportStateIdFunc {
	return func(state *terraform.State) (string, error) {
		rs, ok := state.RootModule().Resources[resourceName]
		if !ok {
			return "", fmt.Errorf("resource %s not found in state", resourceName)
		}
		return rs.Primary.ID, nil
	}
}

func testCheckFakeTemplate(fake *fakeAPI, check func(*fakeTemplate) error) resource.TestCheckFunc {
	return func(*terraform.State) error {
		template := fake.getTemplate("00000000-0000-0000-0000-000000000001")
		if template == nil {
			return fmt.Errorf("template %s not found in fake API", "00000000-0000-0000-0000-000000000001")
		}
		return check(template)
	}
}

func testCheckID(target *string) resource.TestCheckFunc {
	return func(state *terraform.State) error {
		rs, ok := state.RootModule().Resources[testResourceAddress]
		if !ok {
			return fmt.Errorf("resource %s not found in state", testResourceAddress)
		}
		*target = rs.Primary.ID
		return nil
	}
}

func TestAccWorkspaceTemplate_RoundTrip(t *testing.T) {
	for _, mode := range []emptyMode{emptyOmitted, emptyNull, emptyValue} {
		t.Run(mode.String(), func(t *testing.T) {
			fake := newFakeAPI(t, mode)
			config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name             = "backend"
  description      = "Backend services"
  cpu              = "4"
  memory           = "8Gi"
  storage          = "20Gi"
  devkit_packages  = ["python@3.12.4", "node@22.11.0"]
  network = {
    default = "deny"
    allowed = ["github.com"]
    denied  = []
  }
  startup_script   = "echo hello\n"
  files            = { ".config/tool.toml" = "a = 1\n" }
  keep_deleted_for = "168h"
}
`
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: config,
						Check: resource.ComposeTestCheckFunc(
							resource.TestCheckResourceAttr(testResourceAddress, "id", "00000000-0000-0000-0000-000000000001"),
							resource.TestCheckResourceAttr(testResourceAddress, "name", "backend"),
							resource.TestCheckResourceAttr(testResourceAddress, "description", "Backend services"),
							resource.TestCheckResourceAttr(testResourceAddress, "cpu", "4"),
							resource.TestCheckResourceAttr(testResourceAddress, "memory", "8Gi"),
							resource.TestCheckResourceAttr(testResourceAddress, "storage", "20Gi"),
							resource.TestCheckResourceAttr(testResourceAddress, "devkit_packages.#", "2"),
							resource.TestCheckTypeSetElemAttr(testResourceAddress, "devkit_packages.*", "node@22.11.0"),
							resource.TestCheckTypeSetElemAttr(testResourceAddress, "devkit_packages.*", "python@3.12.4"),
							resource.TestCheckResourceAttr(testResourceAddress, "network.default", "deny"),
							resource.TestCheckResourceAttr(testResourceAddress, "network.allowed.#", "1"),
							resource.TestCheckTypeSetElemAttr(testResourceAddress, "network.allowed.*", "github.com"),
							resource.TestCheckResourceAttr(testResourceAddress, "network.denied.#", "0"),
							resource.TestCheckResourceAttr(testResourceAddress, "startup_script", "echo hello\n"),
							resource.TestCheckResourceAttr(testResourceAddress, "files.%", "1"),
							resource.TestCheckResourceAttr(testResourceAddress, "files..config/tool.toml", "a = 1\n"),
							resource.TestCheckResourceAttr(testResourceAddress, "keep_deleted_for", "168h"),
							testCheckFakeTemplate(fake, func(template *fakeTemplate) error {
								if template.KeepDeletedFor != "604800s" {
									return fmt.Errorf("archiveRetention = %q", template.KeepDeletedFor)
								}
								if len(template.Packages) != 2 || template.Packages[0] != "node@22.11.0" || template.Packages[1] != "python@3.12.4" {
									return fmt.Errorf("devkit_packages not sorted: %v", template.Packages)
								}
								if template.Network == nil || !template.Network.DenyByDefault {
									return fmt.Errorf("network = %#v", template.Network)
								}
								return nil
							}),
						),
					},
				},
			})
			if fake.wasListCalled() {
				t.Fatal("provider called the list endpoint")
			}
		})
	}
}

func TestAccWorkspaceTemplate_ExplicitEmpty(t *testing.T) {
	for _, mode := range []emptyMode{emptyOmitted, emptyNull, emptyValue} {
		t.Run(mode.String(), func(t *testing.T) {
			fake := newFakeAPI(t, mode)
			config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name             = "empty"
  description      = ""
  devkit_packages  = []
  network          = {}
  startup_script   = ""
  files            = {}
  keep_deleted_for = "0s"
}
`
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: config,
						Check: resource.ComposeTestCheckFunc(
							resource.TestCheckResourceAttr(testResourceAddress, "description", ""),
							resource.TestCheckResourceAttr(testResourceAddress, "devkit_packages.#", "0"),
							resource.TestCheckResourceAttr(testResourceAddress, "network.default", "deny"),
							resource.TestCheckResourceAttr(testResourceAddress, "network.allowed.#", "0"),
							resource.TestCheckResourceAttr(testResourceAddress, "network.denied.#", "0"),
							resource.TestCheckResourceAttr(testResourceAddress, "startup_script", ""),
							resource.TestCheckResourceAttr(testResourceAddress, "files.%", "0"),
							resource.TestCheckResourceAttr(testResourceAddress, "keep_deleted_for", "0s"),
							testCheckFakeTemplate(fake, func(template *fakeTemplate) error {
								if template.KeepDeletedFor != "0s" {
									return fmt.Errorf("archiveRetention = %q", template.KeepDeletedFor)
								}
								if template.Network == nil || !template.Network.DenyByDefault {
									return fmt.Errorf("network = %#v", template.Network)
								}
								return nil
							}),
						),
					},
					{
						Config: testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "empty"
  network = {
    allowed = []
    denied  = []
  }
}
`,
						Check: resource.ComposeTestCheckFunc(
							resource.TestCheckResourceAttr(testResourceAddress, "network.default", "deny"),
							resource.TestCheckResourceAttr(testResourceAddress, "network.allowed.#", "0"),
							resource.TestCheckResourceAttr(testResourceAddress, "network.denied.#", "0"),
						),
					},
				},
			})
		})
	}
}

func TestAccWorkspaceTemplate_NameOnly(t *testing.T) {
	for _, mode := range []emptyMode{emptyOmitted, emptyNull, emptyValue} {
		t.Run(mode.String(), func(t *testing.T) {
			fake := newFakeAPI(t, mode)
			config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "minimal"
}
`
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: config,
						Check: resource.ComposeTestCheckFunc(
							resource.TestCheckResourceAttr(testResourceAddress, "id", "00000000-0000-0000-0000-000000000001"),
							resource.TestCheckResourceAttr(testResourceAddress, "name", "minimal"),
							resource.TestCheckNoResourceAttr(testResourceAddress, "description"),
							resource.TestCheckNoResourceAttr(testResourceAddress, "cpu"),
							resource.TestCheckNoResourceAttr(testResourceAddress, "devkit_packages"),
							resource.TestCheckNoResourceAttr(testResourceAddress, "network"),
							resource.TestCheckNoResourceAttr(testResourceAddress, "startup_script"),
							resource.TestCheckNoResourceAttr(testResourceAddress, "files"),
							resource.TestCheckNoResourceAttr(testResourceAddress, "keep_deleted_for"),
						),
					},
				},
			})
		})
	}
}

func TestAccWorkspaceTemplate_KeepDeletedForSpelling(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)

	config := func(retention string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "test" {
  name             = "retention"
  keep_deleted_for = %q
}
`, retention)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("168h0m0s"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "keep_deleted_for", "168h0m0s"),
					testCheckFakeTemplate(fake, func(template *fakeTemplate) error {
						if template.KeepDeletedFor != "604800s" {
							return fmt.Errorf("archiveRetention = %q", template.KeepDeletedFor)
						}
						return nil
					}),
				),
			},
			{
				Config: config("240h"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "keep_deleted_for", "240h"),
					testCheckFakeTemplate(fake, func(template *fakeTemplate) error {
						if template.KeepDeletedFor != "864000s" {
							return fmt.Errorf("archiveRetention = %q", template.KeepDeletedFor)
						}
						return nil
					}),
				),
			},
			{
				Config: config("0s"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "keep_deleted_for", "0s"),
					testCheckFakeTemplate(fake, func(template *fakeTemplate) error {
						if template.KeepDeletedFor != "0s" {
							return fmt.Errorf("archiveRetention = %q", template.KeepDeletedFor)
						}
						return nil
					}),
				),
			},
		},
	})
}

func TestAccWorkspaceTemplate_DriftAndClear(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "drift"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					fake.setTemplate(&fakeTemplate{
						ID:             "00000000-0000-0000-0000-000000000001",
						Name:           "drift",
						Description:    "out of band",
						CPU:            "2",
						Memory:         "2Gi",
						Storage:        "10Gi",
						Packages:       []string{"jq"},
						Network:        &fakeNetwork{DenyByDefault: false, Allowed: []string{"example.com"}},
						StartupScript:  "echo drift",
						Files:          map[string]string{"drift.txt": "drift"},
						KeepDeletedFor: "864000s",
					})
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "description", "out of band"),
					resource.TestCheckResourceAttr(testResourceAddress, "cpu", "2"),
					resource.TestCheckResourceAttr(testResourceAddress, "memory", "2Gi"),
					resource.TestCheckResourceAttr(testResourceAddress, "storage", "10Gi"),
					resource.TestCheckTypeSetElemAttr(testResourceAddress, "devkit_packages.*", "jq"),
					resource.TestCheckResourceAttr(testResourceAddress, "network.default", "allow"),
					resource.TestCheckTypeSetElemAttr(testResourceAddress, "network.allowed.*", "example.com"),
					resource.TestCheckResourceAttr(testResourceAddress, "startup_script", "echo drift"),
					resource.TestCheckResourceAttr(testResourceAddress, "files.drift.txt", "drift"),
					resource.TestCheckResourceAttr(testResourceAddress, "keep_deleted_for", "240h"),
				),
			},
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckNoResourceAttr(testResourceAddress, "description"),
					resource.TestCheckNoResourceAttr(testResourceAddress, "cpu"),
					resource.TestCheckNoResourceAttr(testResourceAddress, "memory"),
					resource.TestCheckNoResourceAttr(testResourceAddress, "storage"),
					resource.TestCheckNoResourceAttr(testResourceAddress, "devkit_packages"),
					resource.TestCheckNoResourceAttr(testResourceAddress, "network"),
					resource.TestCheckNoResourceAttr(testResourceAddress, "startup_script"),
					resource.TestCheckNoResourceAttr(testResourceAddress, "files"),
					resource.TestCheckNoResourceAttr(testResourceAddress, "keep_deleted_for"),
					testCheckFakeTemplate(fake, func(template *fakeTemplate) error {
						if template.Description != "" || template.CPU != "" || template.Memory != "" || template.Storage != "" ||
							len(template.Packages) != 0 || template.Network != nil || template.StartupScript != "" ||
							len(template.Files) != 0 || template.KeepDeletedFor != "" {
							return fmt.Errorf("template was not cleared: %#v", template)
						}
						return nil
					}),
				),
			},
		},
	})
}

func TestAccWorkspaceTemplate_UpdateInPlaceAndReplace(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)

	config := func(name, description, cpu, memory, storage, pkg, networkDefault, allowed, script, fileName, fileContent, retention string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "test" {
  name             = %q
  description      = %q
  cpu              = %q
  memory           = %q
  storage          = %q
  devkit_packages  = [%q]
  network = {
    default = %q
    allowed = [%q]
  }
  startup_script   = %q
  files            = { %q = %q }
  keep_deleted_for = %q
}
`, name, description, cpu, memory, storage, pkg, networkDefault, allowed, script, fileName, fileContent, retention)
	}

	var firstID string

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("backend", "one", "2", "2Gi", "4Gi", "jq", "deny", "a.example", "one", "a.txt", "1", "1h"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "id", "00000000-0000-0000-0000-000000000001"),
					testCheckID(&firstID),
				),
			},
			{
				Config: config("backend", "two", "4", "4Gi", "8Gi", "node@22", "allow", "b.example", "two", "b.txt", "2", "2h"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "description", "two"),
					resource.TestCheckResourceAttrWith(testResourceAddress, "id", func(value string) error {
						if value != firstID {
							return fmt.Errorf("id changed from %q to %q", firstID, value)
						}
						return nil
					}),
					testCheckFakeTemplate(fake, func(template *fakeTemplate) error {
						if template.Description != "two" || template.CPU != "4" || template.Network == nil || template.Network.DenyByDefault {
							return fmt.Errorf("template not updated: %#v", template)
						}
						return nil
					}),
				),
			},
			{
				Config: config("renamed", "two", "4", "4Gi", "8Gi", "node@22", "allow", "b.example", "two", "b.txt", "2", "2h"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttrWith(testResourceAddress, "id", func(value string) error {
						if value == firstID {
							return fmt.Errorf("id did not change after rename")
						}
						return nil
					}),
					resource.TestCheckResourceAttr(testResourceAddress, "name", "renamed"),
					func(*terraform.State) error {
						if fake.templateCount() != 1 {
							return fmt.Errorf("template count = %d, want 1", fake.templateCount())
						}
						return nil
					},
				),
			},
		},
	})
}

func TestAccWorkspaceTemplate_ReadNotFoundRemovesState(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "gone"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					fake.deleteTemplate("00000000-0000-0000-0000-000000000001")
				},
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
				ConfigPlanChecks: resource.ConfigPlanChecks{
					PostApplyPostRefresh: []plancheck.PlanCheck{
						plancheck.ExpectResourceAction(testResourceAddress, plancheck.ResourceActionCreate),
					},
				},
			},
		},
	})
}

func TestAccWorkspaceTemplate_DeleteMissingSucceeds(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "gone"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					fake.setDeleteReturns404(true)
				},
				Config:  config,
				Destroy: true,
			},
		},
	})
}

func TestAccWorkspaceTemplate_Import(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name             = "imported"
  description      = "imported description"
  cpu              = "2"
  memory           = "2Gi"
  storage          = "5Gi"
  devkit_packages  = ["jq", "node@22"]
  network = {
    default = "allow"
    allowed = ["example.com"]
    denied  = ["bad.example"]
  }
  startup_script   = "echo imported"
  files            = { "a.txt" = "a" }
  keep_deleted_for = "168h"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				Config:            config,
				ResourceName:      testResourceAddress,
				ImportState:       true,
				ImportStateIdFunc: testAccImportStateIDFunc(testResourceAddress),
				ImportStateVerify: true,
			},
		},
	})
}

func TestAccWorkspaceTemplate_ImportExplicitEmpty(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplate(&fakeTemplate{
		ID:             "00000000-0000-0000-0000-000000000001",
		Name:           "empty-import",
		Network:        &fakeNetwork{DenyByDefault: true},
		KeepDeletedFor: "0s",
	})
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name             = "empty-import"
  description      = ""
  devkit_packages  = []
  network          = {}
  startup_script   = ""
  files            = {}
  keep_deleted_for = "0s"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       testResourceAddress,
				ImportState:        true,
				ImportStateId:      "00000000-0000-0000-0000-000000000001",
				ImportStatePersist: true,
			},
			{
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
		},
	})
}

func TestAccWorkspaceTemplate_ImportKeepDeletedForSpelling(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplate(&fakeTemplate{
		ID:             "00000000-0000-0000-0000-000000000001",
		Name:           "import-retention",
		KeepDeletedFor: "604800s",
	})
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name             = "import-retention"
  keep_deleted_for = "168h0m0s"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:             config,
				ResourceName:       testResourceAddress,
				ImportState:        true,
				ImportStateId:      "00000000-0000-0000-0000-000000000001",
				ImportStatePersist: true,
				ImportStateCheck: func(states []*terraform.InstanceState) error {
					if len(states) != 1 {
						return fmt.Errorf("got %d imported states", len(states))
					}
					if got := states[0].Attributes["keep_deleted_for"]; got != "168h" {
						return fmt.Errorf("imported keep_deleted_for = %q, want 168h", got)
					}
					return nil
				},
			},
			{
				Config:             config,
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
		},
	})
}

func TestAccWorkspaceTemplate_CreateDoesNotReadBack(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "one-request-create"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					fake.setFailNextGet(1)
				},
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "id", "00000000-0000-0000-0000-000000000001"),
					func(*terraform.State) error {
						fake.setFailNextGet(0)
						return nil
					},
				),
			},
		},
	})
}

func TestAccWorkspaceTemplate_ErrorConflict(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplate(&fakeTemplate{ID: "00000000-0000-0000-0000-000000000001", Name: "backend"})
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "backend"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)already exists.*terraform import.*different name`),
			},
		},
	})
}

func TestAccWorkspaceTemplate_ErrorForbiddenUpdate(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := func(description string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "test" {
  name        = "forbidden"
  description = %q
}
`, description)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("one"),
			},
			{
				PreConfig: func() {
					fake.setForbidUpdate(true)
				},
				Config:      config("two"),
				ExpectError: regexp.MustCompile(`(?s)Not allowed to change this workspace template.*Only the person or service account.*can change it.*lower[[:space:]]+role.*another organization.*Access[[:space:]]+control[[:space:]]+>.*a[[:space:]]+new[[:space:]]+one[[:space:]]+is[[:space:]]+a[[:space:]]+Viewer.*Member[[:space:]]+is[[:space:]]+enough[[:space:]]+for[[:space:]]+what[[:space:]]+it[[:space:]]+creates[[:space:]]+itself.*Owner[[:space:]]+also[[:space:]]+covers[[:space:]]+what[[:space:]]+others[[:space:]]+created`),
			},
		},
	})
}

func TestAccWorkspaceTemplate_ErrorForbiddenDelete(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "forbidden-delete"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
			},
			{
				PreConfig: func() {
					fake.setForbidDelete(true)
				},
				Config:      config,
				Destroy:     true,
				ExpectError: regexp.MustCompile(`(?s)Not allowed to delete this workspace template.*Only the person or service account.*can delete it.*lower[[:space:]]+role.*another organization.*Access[[:space:]]+control[[:space:]]+>.*a[[:space:]]+new[[:space:]]+one[[:space:]]+is[[:space:]]+a[[:space:]]+Viewer.*Member[[:space:]]+is[[:space:]]+enough[[:space:]]+for[[:space:]]+what[[:space:]]+it[[:space:]]+creates[[:space:]]+itself.*Owner[[:space:]]+also[[:space:]]+covers[[:space:]]+what[[:space:]]+others[[:space:]]+created`),
			},
			{
				PreConfig: func() {
					fake.setForbidDelete(false)
				},
				Config:  config,
				Destroy: true,
			},
		},
	})
}

func TestAccWorkspaceTemplate_ErrorBadRequest(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setRejectCreate400(true)
	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "bad"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)invalid template.*spec\.cpu.*must be positive.*spec\.files.*too many entries`),
			},
		},
	})
}

func TestAccWorkspaceTemplate_ErrorUnauthorized(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfigWithKey(fake.server.URL, "wrong-key") + `
resource "kimchi_workspace_template" "test" {
  name = "unauthorized"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile("API key was not accepted"),
			},
		},
	})
}

func TestAccWorkspaceTemplate_OrganizationLookup(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfigNoOrg(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "org-lookup"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "id", "00000000-0000-0000-0000-000000000001"),
				),
			},
		},
	})
}

func TestAccWorkspaceTemplate_OrganizationLookupMultiple(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setOrgs([]kimchiapi.Organization{{ID: "org1", Name: "One"}, {ID: "org2", Name: "Two"}})
	config := testAccProviderConfigNoOrg(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "org-lookup"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile(`(?s)organization_id.*One \(id org1\).*Two \(id org2\)`),
			},
		},
	})
}

func TestAccWorkspaceTemplate_OrganizationLookupNone(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setOrgs([]kimchiapi.Organization{})
	config := testAccProviderConfigNoOrg(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "org-lookup"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config:      config,
				ExpectError: regexp.MustCompile("not associated with any organization"),
			},
		},
	})
}

func TestAccWorkspaceTemplate_EnvironmentConfiguration(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	t.Setenv("KIMCHI_API_KEY", "test-key")
	t.Setenv("KIMCHI_ORGANIZATION_ID", "org1")
	t.Setenv("KIMCHI_API_URL", fake.server.URL)

	config := testAccTerraformBlock() + `
resource "kimchi_workspace_template" "test" {
  name = "from-env"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "id", "00000000-0000-0000-0000-000000000001"),
				),
			},
		},
	})
}

func TestAccWorkspaceTemplate_ExplicitConfigBeatsEnvironment(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	t.Setenv("KIMCHI_API_KEY", "wrong-key")
	t.Setenv("KIMCHI_ORGANIZATION_ID", "org-does-not-matter")
	t.Setenv("KIMCHI_API_URL", "http://127.0.0.1:1")

	config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "explicit"
}
`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "id", "00000000-0000-0000-0000-000000000001"),
				),
			},
		},
	})
}

func TestAccWorkspaceTemplate_NetworkDefaultReset(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)

	config := func(network string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "test" {
  name = "network-default"
  %s
}
`, network)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(`network = {
    default = "allow"
  }`),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "network.default", "allow"),
					testCheckFakeTemplate(fake, func(template *fakeTemplate) error {
						if template.Network == nil || template.Network.DenyByDefault {
							return fmt.Errorf("network = %#v, want denyByDefault false", template.Network)
						}
						return nil
					}),
				),
			},
			{
				Config: config(`network = {}`),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "network.default", "deny"),
					testCheckFakeTemplate(fake, func(template *fakeTemplate) error {
						if template.Network == nil || !template.Network.DenyByDefault {
							return fmt.Errorf("network = %#v, want denyByDefault true", template.Network)
						}
						return nil
					}),
				),
			},
			{
				Config: config(""),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckNoResourceAttr(testResourceAddress, "network"),
					testCheckFakeTemplate(fake, func(template *fakeTemplate) error {
						if template.Network != nil {
							return fmt.Errorf("network = %#v, want nil", template.Network)
						}
						return nil
					}),
				),
			},
		},
	})
}
