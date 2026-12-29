package provider

import (
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func TestAccWorkspaceTemplate_QuantityValueEquality(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setRewriteQuantities(true)

	config := func(cpu, memory, storage string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "test" {
  name    = "quantities"
  cpu     = %q
  memory  = %q
  storage = %q
}
`, cpu, memory, storage)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config("2", "512Mi", "4096Mi"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "cpu", "2"),
					resource.TestCheckResourceAttr(testResourceAddress, "memory", "512Mi"),
					resource.TestCheckResourceAttr(testResourceAddress, "storage", "4096Mi"),
					testCheckFakeTemplate(fake, func(template *fakeTemplate) error {
						if template.CPU != "2000m" || template.Memory != "0.5Gi" || template.Storage != "4Gi" {
							return fmt.Errorf("API quantities were not normalized: %#v", template)
						}
						return nil
					}),
				),
			},
			{
				Config:             config("2000m", "0.5Gi", "4Gi"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
			{
				PreConfig: func() {
					template := fake.getTemplate("00000000-0000-0000-0000-000000000001")
					template.CPU = "3"
					template.Memory = "1Gi"
					fake.setTemplate(template)
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(testResourceAddress, "cpu", "3"),
					resource.TestCheckResourceAttr(testResourceAddress, "memory", "1Gi"),
					resource.TestCheckResourceAttr(testResourceAddress, "storage", "4096Mi"),
				),
			},
		},
	})
}

func TestAccWorkspaceTemplate_CollectionOrderIsNotChange(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := func(packages, allowed, denied, files string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "test" {
  name     = "ordering"
  devkit_packages = [%s]
  network = {
    allowed = [%s]
    denied  = [%s]
  }
  files = { %s }
}
`, packages, allowed, denied, files)
	}

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: config(`"node@22", "jq"`, `"b.example", "a.example"`, `"z.example", "y.example"`, `"z.txt" = "z", "a.txt" = "a"`),
			},
			{
				Config: config(
					`"jq", "node@22"`,
					`"a.example", "b.example"`,
					`"y.example", "z.example"`,
					`"a.txt" = "a", "z.txt" = "z"`,
				),
				PlanOnly:           true,
				ExpectNonEmptyPlan: false,
			},
		},
	})
}

func TestAccWorkspaceTemplate_EmptyDenyNetworkResponse(t *testing.T) {
	networkConfigs := map[string]string{
		"object_only":  `network = {}`,
		"default_only": `network = { default = "deny" }`,
		"empty_lists":  `network = { allowed = [], denied = [] }`,
	}

	for _, mode := range []emptyMode{emptyOmitted, emptyNull, emptyValue} {
		for name, network := range networkConfigs {
			t.Run(mode.String()+"/"+name, func(t *testing.T) {
				fake := newFakeAPI(t, mode)
				fake.setEmptyNetworkResponse(true)
				config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "empty-network"
  ` + network + `
}
`
				resource.Test(t, resource.TestCase{
					ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
					Steps: []resource.TestStep{
						{
							Config: config,
							Check:  resource.TestCheckResourceAttr(testResourceAddress, "network.default", "deny"),
						},
						{
							PreConfig: func() {
								fake.setEmptyNetworkResponse(false)
								template := fake.getTemplate("00000000-0000-0000-0000-000000000001")
								template.Network = &fakeNetwork{DenyByDefault: false}
								fake.setTemplate(template)
							},
							RefreshState:       true,
							ExpectNonEmptyPlan: true,
							Check:              resource.TestCheckResourceAttr(testResourceAddress, "network.default", "allow"),
						},
					},
				})
			})
		}
	}
}

func TestAccWorkspaceTemplate_EmptyNetworkResponseAfterAllow(t *testing.T) {
	for _, mode := range []emptyMode{emptyOmitted, emptyNull, emptyValue} {
		t.Run(mode.String(), func(t *testing.T) {
			fake := newFakeAPI(t, mode)
			config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "disappearing-network"
  network = {
    default = "allow"
  }
}
`
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: config,
						Check:  resource.TestCheckResourceAttr(testResourceAddress, "network.default", "allow"),
					},
					{
						PreConfig: func() {
							fake.setEmptyNetworkResponse(true)
						},
						RefreshState:       true,
						ExpectNonEmptyPlan: true,
						Check:              resource.TestCheckNoResourceAttr(testResourceAddress, "network"),
					},
				},
			})
		})
	}
}

func TestAccWorkspaceTemplate_EmptyNetworkResponseDuringAllowApply(t *testing.T) {
	for _, operation := range []string{"create", "update"} {
		for _, mode := range []emptyMode{emptyOmitted, emptyNull, emptyValue} {
			t.Run(operation+"/"+mode.String(), func(t *testing.T) {
				fake := newFakeAPI(t, mode)
				config := func(networkDefault string) string {
					return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "test" {
  name = "empty-network-apply"
  network = {
    default = %q
  }
}
`, networkDefault)
				}

				steps := []resource.TestStep{}
				if operation == "update" {
					steps = append(steps, resource.TestStep{Config: config("deny")})
				}
				steps = append(steps,
					resource.TestStep{
						PreConfig: func() {
							fake.setEmptyNetworkResponse(true)
						},
						Config:             config("allow"),
						ExpectNonEmptyPlan: true,
						Check:              resource.TestCheckResourceAttr(testResourceAddress, "network.default", "allow"),
					},
					resource.TestStep{
						Config:             config("allow"),
						PlanOnly:           true,
						ExpectNonEmptyPlan: true,
					},
				)

				resource.Test(t, resource.TestCase{
					ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
					Steps:                    steps,
				})
			})
		}
	}
}

func TestAccWorkspaceTemplate_CreatePlanHasNoOptionalUnknowns(t *testing.T) {
	for name, network := range map[string]string{
		"name_only": "",
		"network":   "network = {}",
	} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			config := testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "readable-plan"
  ` + network + `
}
`
			checks := []plancheck.PlanCheck{
				plancheck.ExpectUnknownValue(testResourceAddress, tfjsonpath.New("id")),
			}
			for _, attribute := range []string{"description", "cpu", "memory", "storage", "devkit_packages", "startup_script", "files", "keep_deleted_for"} {
				checks = append(checks, plancheck.ExpectKnownValue(testResourceAddress, tfjsonpath.New(attribute), knownvalue.Null()))
			}
			if network == "" {
				checks = append(checks, plancheck.ExpectKnownValue(testResourceAddress, tfjsonpath.New("network"), knownvalue.Null()))
			} else {
				checks = append(checks,
					plancheck.ExpectKnownValue(testResourceAddress, tfjsonpath.New("network").AtMapKey("default"), knownvalue.StringExact("deny")),
					plancheck.ExpectKnownValue(testResourceAddress, tfjsonpath.New("network").AtMapKey("allowed"), knownvalue.Null()),
					plancheck.ExpectKnownValue(testResourceAddress, tfjsonpath.New("network").AtMapKey("denied"), knownvalue.Null()),
				)
			}

			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:             config,
						PlanOnly:           true,
						ExpectNonEmptyPlan: true,
						ConfigPlanChecks: resource.ConfigPlanChecks{
							PostApplyPostRefresh: checks,
						},
					},
				},
			})
		})
	}
}

func TestAccWorkspaceTemplate_ErrorForbiddenCreate(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setForbidCreate(true)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig(fake.server.URL) + `
resource "kimchi_workspace_template" "test" {
  name = "forbidden-create"
}
`,
				ExpectError: regexp.MustCompile(`(?s)Not allowed to create a workspace template.*role of the API key.*create workspace templates.*Access[[:space:]]+control[[:space:]]+>.*a[[:space:]]+new[[:space:]]+one[[:space:]]+is[[:space:]]+a[[:space:]]+Viewer.*Member[[:space:]]+is[[:space:]]+enough[.]`),
			},
		},
	})
}
