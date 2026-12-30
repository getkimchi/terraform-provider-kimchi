package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func budgetReviewResourceConfig(fake *fakeAPI, resourceType, owner string) string {
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource %q "test" {
  %s
  budget_limit_usd = "100.00"
}
`, resourceType, owner)
}

func budgetReviewRequest(t *testing.T, fake *fakeAPI, method, path, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequest(method, fake.server.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-API-Key", "test-key")
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	decoded := map[string]any{}
	if len(payload) > 0 {
		if err := json.Unmarshal(payload, &decoded); err != nil {
			t.Fatalf("response was not JSON: %s: %v", payload, err)
		}
	}
	return resp.StatusCode, decoded
}

func TestAccBudgetImportsByIdentityAndID(t *testing.T) {
	for _, test := range []struct {
		name         string
		resourceType string
		owner        string
		importID     string
		ownerAttr    string
	}{
		{name: "api key", resourceType: "kimchi_api_key_budget", owner: fmt.Sprintf("api_key_id = %q", budgetTestAPIKeyID), importID: budgetTestAPIKeyID, ownerAttr: "api_key_id"},
		{name: "user", resourceType: "kimchi_user_budget", owner: fmt.Sprintf("user_id = %q\n  limit_type = \"capped\"", budgetTestUserID), importID: budgetTestUserID, ownerAttr: "user_id"},
		{name: "team", resourceType: "kimchi_team_budget", owner: fmt.Sprintf("team_id = %q\n  budget_type = \"pooled\"", budgetTestTeamID), importID: budgetTestTeamID, ownerAttr: "team_id"},
		{name: "organization", resourceType: "kimchi_organization_budget", owner: "budget_type = \"pooled\"", importID: "pooled", ownerAttr: "budget_type"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			config := budgetReviewResourceConfig(fake, test.resourceType, test.owner)
			config = strings.Replace(config, `budget_limit_usd = "100.00"`, fmt.Sprintf(`budget_limit_usd = "90000"
  provider_budgets = [
    { provider = "openai", limit_type = "capped", budget_limit_usd = "400" },
    { provider_id = %q, limit_type = "unlimited" },
  ]`, fakeRegisteredProviderID), 1)
			address := test.resourceType + ".test"
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config},
					{
						Config: config, ResourceName: address, ImportState: true,
						ImportStateKind: resource.ImportBlockWithResourceIdentity,
						ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(address, plancheck.ResourceActionNoop),
						}},
						Check: resource.ComposeTestCheckFunc(
							resource.TestCheckResourceAttr(address, "id", test.importID),
							resource.TestCheckResourceAttr(address, test.ownerAttr, test.importID),
							resource.TestCheckResourceAttr(address, "organization_id", budgetTestOrgID),
							resource.TestCheckResourceAttr(address, "budget_limit_usd", "90000.00"),
							resource.TestCheckResourceAttr(address, "provider_budgets.0.budget_limit_usd", "400.00"),
							resource.TestCheckResourceAttr(address, "provider_budgets.1.provider_name", "Registered provider"),
						),
					},
					{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
					{
						Config: config, ResourceName: address, ImportState: true, ImportStateId: test.importID,
						ImportStateKind: resource.ImportBlockWithID,
						ImportPlanChecks: resource.ImportPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(address, plancheck.ResourceActionNoop),
						}},
					},
					{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
				},
			})
		})
	}
}

func TestAccBudgetQualifiedImportUsesResourceOrganization(t *testing.T) {
	resources := []struct {
		name         string
		resourceType string
		owner        string
		ownerID      string
		ownerAttr    string
		path         string
		requestBody  string
	}{
		{
			name: "user", resourceType: "kimchi_user_budget",
			owner:   fmt.Sprintf("user_id = %q\n  limit_type = \"capped\"", budgetTestUserID),
			ownerID: budgetTestUserID, ownerAttr: "user_id", path: "users/" + budgetTestUserID + "/budget",
			requestBody: `{"budgetLimitUsd":"%s","limitType":"BUDGET_LIMIT_TYPE_CAPPED"}`,
		},
		{
			name: "organization", resourceType: "kimchi_organization_budget",
			owner: "budget_type = \"pooled\"", ownerID: "pooled", ownerAttr: "budget_type",
			path: "budget", requestBody: `{"budgetLimitUsd":"%s","budgetType":"BUDGET_TYPE_POOLED"}`,
		},
	}
	providers := []struct {
		name              string
		config            func(string) string
		withOrganizations bool
	}{
		{name: "provider organization", config: testAccProviderConfig, withOrganizations: true},
		{name: "no provider organization", config: testAccProviderConfigNoOrg},
	}
	for _, resourceTest := range resources {
		for _, providerTest := range providers {
			t.Run(resourceTest.name+"/"+providerTest.name, func(t *testing.T) {
				fake := newFakeAPI(t, emptyOmitted)
				if !providerTest.withOrganizations {
					fake.setOrgs(nil)
				}
				config := providerTest.config(fake.server.URL) + fmt.Sprintf(`
resource %q "test" {
  organization_id  = "org2"
  %s
  budget_limit_usd = "222.00"
}
`, resourceTest.resourceType, resourceTest.owner)
				address := resourceTest.resourceType + ".test"
				importID := "org2/" + resourceTest.ownerID
				importCommand := fmt.Sprintf("terraform import %s.NAME %s", resourceTest.resourceType, importID)
				resource.Test(t, resource.TestCase{
					ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
					Steps: []resource.TestStep{
						{
							PreConfig: func() {
								for _, seed := range []struct{ orgID, limit string }{{orgID: "org1", limit: "111.00"}, {orgID: "org2", limit: "222.00"}} {
									path := fmt.Sprintf("/ai-optimizer/v1beta/organizations/%s/%s", seed.orgID, resourceTest.path)
									body := fmt.Sprintf(resourceTest.requestBody, seed.limit)
									if status, _ := budgetReviewRequest(t, fake, http.MethodPatch, path, body); status != http.StatusOK {
										t.Fatalf("seed %s status = %d", path, status)
									}
								}
							},
							Config: config, ExpectError: regexp.MustCompile(strings.ReplaceAll(regexp.QuoteMeta(importCommand), " ", `\s+`)),
						},
						{
							Config: config, ResourceName: address, ImportState: true,
							ImportStateId: importID, ImportStateKind: resource.ImportCommandWithID, ImportStatePersist: true,
							Check: resource.ComposeTestCheckFunc(
								resource.TestCheckResourceAttr(address, "id", resourceTest.ownerID),
								resource.TestCheckResourceAttr(address, resourceTest.ownerAttr, resourceTest.ownerID),
								resource.TestCheckResourceAttr(address, "organization_id", "org2"),
								resource.TestCheckResourceAttr(address, "budget_limit_usd", "222.00"),
							),
						},
						{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
					},
				})
			})
		}
	}
}

func TestAccBudgetDroppedProviderLimits(t *testing.T) {
	for _, test := range []struct {
		name         string
		resourceType string
		owner        string
	}{
		{name: "api key", resourceType: "kimchi_api_key_budget", owner: fmt.Sprintf("api_key_id = %q", budgetTestAPIKeyID)},
		{name: "user", resourceType: "kimchi_user_budget", owner: fmt.Sprintf("user_id = %q\n  limit_type = \"capped\"", budgetTestUserID)},
		{name: "team", resourceType: "kimchi_team_budget", owner: fmt.Sprintf("team_id = %q\n  budget_type = \"pooled\"", budgetTestTeamID)},
		{name: "organization", resourceType: "kimchi_organization_budget", owner: "budget_type = \"pooled\""},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			config := testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource %q "test" {
  %s
  budget_limit_usd = "500.00"
  provider_budgets = [
    { provider = "disconnected", limit_type = "capped", budget_limit_usd = "50.00" },
    { provider = "openai", limit_type = "capped", budget_limit_usd = "400.00" },
  ]
}
`, test.resourceType, test.owner)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{{
					Config: config, ExpectError: regexp.MustCompile("Provider limit was not saved"),
					Check: resource.ComposeTestCheckFunc(
						resource.TestCheckResourceAttr(test.resourceType+".test", "budget_limit_usd", "500.00"),
						resource.TestCheckResourceAttr(test.resourceType+".test", "provider_budgets.#", "1"),
						resource.TestCheckResourceAttr(test.resourceType+".test", "provider_budgets.0.provider", "openai"),
					),
				}},
			})
			patches := 0
			for _, request := range fake.requests {
				if request.Method == http.MethodPatch {
					patches++
				}
			}
			if patches != 1 {
				t.Fatalf("PATCH count = %d, want one upsert", patches)
			}
		})
	}
}

func TestAccBudgetDroppedProviderLimitOnUpdate(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	initial := testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_api_key_budget" "test" {
  api_key_id = %q
  budget_limit_usd = "100.00"
}
`, budgetTestAPIKeyID)
	updated := testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_api_key_budget" "test" {
  api_key_id = %q
  budget_limit_usd = "200.00"
  provider_budgets = [
    { provider = "disconnected", limit_type = "capped", budget_limit_usd = "50.00" },
  ]
}
`, budgetTestAPIKeyID)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: initial},
			{
				Config: updated, ExpectError: regexp.MustCompile("Provider limit was not saved"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "budget_limit_usd", "200.00"),
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "provider_budgets.#", "0"),
				),
			},
		},
	})
}

func TestAccBudgetExistingCreateAndDuplicateOwner(t *testing.T) {
	t.Run("existing budget is never overwritten", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		config := budgetReviewResourceConfig(fake, "kimchi_user_budget", fmt.Sprintf("user_id = %q\n  limit_type = \"capped\"", budgetTestUserID))
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps: []resource.TestStep{{
				PreConfig: func() {
					status, _ := budgetReviewRequest(t, fake, http.MethodPatch, fmt.Sprintf("/ai-optimizer/v1beta/organizations/org1/users/%s/budget", budgetTestUserID), `{"budgetLimitUsd":"999.00","limitType":"BUDGET_LIMIT_TYPE_CAPPED"}`)
					if status != http.StatusOK {
						t.Fatalf("seed status = %d", status)
					}
				},
				Config:      config,
				ExpectError: regexp.MustCompile("This budget already exists"),
			}},
		})
		patches := 0
		for _, request := range fake.requests {
			if request.Method == http.MethodPatch && strings.Contains(request.Path, "/users/") {
				patches++
			}
		}
		if patches != 1 {
			t.Fatalf("user PATCH count = %d, want only the seed", patches)
		}
	})

	t.Run("one of two blocks wins", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		config := testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_user_budget" "first" {
  user_id = %q
  limit_type = "capped"
  budget_limit_usd = "100.00"
}
resource "kimchi_user_budget" "second" {
  user_id = %q
  limit_type = "capped"
  budget_limit_usd = "200.00"
}
`, budgetTestUserID, budgetTestUserID)
		resource.Test(t, resource.TestCase{
			ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
			Steps:                    []resource.TestStep{{Config: config, ExpectError: regexp.MustCompile("This budget already exists")}},
		})
		patches := 0
		for _, request := range fake.requests {
			if request.Method == http.MethodPatch {
				patches++
			}
		}
		if patches != 1 {
			t.Fatalf("PATCH count = %d, want exactly one successful create", patches)
		}
	})
}

func TestAccBudgetUnknownProviderValuesPlan(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
variable "cap" {
  type = string
  default = "100.00"
}
resource "terraform_data" "provider" {
  input = "openai"
}
resource "terraform_data" "registered_id" {
  input = %q
}
resource "kimchi_api_key_budget" "test" {
  api_key_id = %q
  budget_limit_usd = var.cap
  provider_budgets = [
    { provider = terraform_data.provider.output, limit_type = "capped", budget_limit_usd = var.cap },
    { provider_id = terraform_data.registered_id.output, limit_type = "unlimited" },
  ]
}
`, fakeRegisteredProviderID, budgetTestAPIKeyID)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps:                    []resource.TestStep{{Config: config, PlanOnly: true, ExpectNonEmptyPlan: true}},
	})
}

func TestAccBudgetProviderAmountChangeStillUpdates(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := budgetReviewResourceConfig(fake, "kimchi_api_key_budget", fmt.Sprintf("api_key_id = %q", budgetTestAPIKeyID))
	config = strings.Replace(config, `budget_limit_usd = "100.00"`, "budget_limit_usd = \"90000\"\n  provider_budgets = [{ provider = \"openai\", limit_type = \"capped\", budget_limit_usd = \"400\" }]", 1)
	changed := strings.Replace(config, `budget_limit_usd = "400"`, `budget_limit_usd = "401"`, 1)
	const address = "kimchi_api_key_budget.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
			{
				Config: changed,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate),
				}},
			},
			{Config: changed, PlanOnly: true, ExpectNonEmptyPlan: false},
		},
	})
}

func TestAccBudgetUnknownLimitStillUpdates(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "terraform_data" "limit" {
  input = "90000"
}
resource "kimchi_api_key_budget" "test" {
  api_key_id       = %q
  budget_limit_usd = terraform_data.limit.output
}
`, budgetTestAPIKeyID)
	changed := strings.Replace(config, `input = "90000"`, `input = "90001"`, 1)
	const address = "kimchi_api_key_budget.test"
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				Config: changed,
				ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
					plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate),
					plancheck.ExpectUnknownValue(address, tfjsonpath.New("budget_limit_usd")),
				}},
			},
			{Config: changed, PlanOnly: true, ExpectNonEmptyPlan: false},
		},
	})
}

func TestAccBudgetOtherUnknownConfiguredValuesStillUpdate(t *testing.T) {
	const otherRegisteredProviderID = "99999999-9999-9999-9999-999999999999"
	for _, test := range []struct {
		name         string
		resourceType string
		dependency   string
		owner        string
		oldValue     string
		newValue     string
		attribute    string
		nested       bool
	}{
		{
			name: "user limit type", resourceType: "kimchi_user_budget", oldValue: "capped", newValue: "unlimited", attribute: "limit_type",
			dependency: `resource "terraform_data" "value" { input = "capped" }`,
			owner:      fmt.Sprintf("user_id = %q\n  limit_type = terraform_data.value.output\n  budget_limit_usd = terraform_data.value.output == \"capped\" ? \"100\" : null", budgetTestUserID),
		},
		{
			name: "provider", resourceType: "kimchi_api_key_budget", oldValue: "openai", newValue: "anthropic", attribute: "provider", nested: true,
			dependency: `resource "terraform_data" "value" { input = "openai" }`,
			owner:      fmt.Sprintf("api_key_id = %q\n  budget_limit_usd = \"100\"\n  provider_budgets = [{ provider = terraform_data.value.output, limit_type = \"capped\", budget_limit_usd = \"400\" }]", budgetTestAPIKeyID),
		},
		{
			name: "provider ID", resourceType: "kimchi_api_key_budget", oldValue: fakeRegisteredProviderID, newValue: otherRegisteredProviderID, attribute: "provider_id", nested: true,
			dependency: fmt.Sprintf("resource \"terraform_data\" \"value\" { input = %q }", fakeRegisteredProviderID),
			owner:      fmt.Sprintf("api_key_id = %q\n  budget_limit_usd = \"100\"\n  provider_budgets = [{ provider_id = terraform_data.value.output, limit_type = \"unlimited\" }]", budgetTestAPIKeyID),
		},
		{
			name: "budget type", resourceType: "kimchi_team_budget", oldValue: "pooled", newValue: "per_user", attribute: "budget_type",
			dependency: `resource "terraform_data" "value" { input = "pooled" }`,
			owner:      fmt.Sprintf("team_id = %q\n  budget_type = terraform_data.value.output\n  budget_limit_usd = \"100\"", budgetTestTeamID),
		},
		{
			name: "whole provider list", resourceType: "kimchi_api_key_budget", oldValue: "openai", newValue: "anthropic", attribute: "provider_budgets",
			dependency: `resource "terraform_data" "value" { input = [{ provider = "openai", limit_type = "capped", budget_limit_usd = "400" }] }`,
			owner:      fmt.Sprintf("api_key_id = %q\n  budget_limit_usd = \"100\"\n  provider_budgets = terraform_data.value.output", budgetTestAPIKeyID),
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.budgetRegisteredProviders[otherRegisteredProviderID] = fakeRegisteredProvider{organizationID: "org1", name: "Other registered provider"}
			config := testAccProviderConfig(fake.server.URL) + test.dependency + fmt.Sprintf(`
resource %q "test" {
  %s
}
`, test.resourceType, test.owner)
			changed := strings.Replace(config, fmt.Sprintf("%q", test.oldValue), fmt.Sprintf("%q", test.newValue), 1)
			address := test.resourceType + ".test"
			valuePath := tfjsonpath.New(test.attribute)
			if test.nested {
				valuePath = tfjsonpath.New("provider_budgets").AtSliceIndex(0).AtMapKey(test.attribute)
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{Config: config},
					{
						Config: changed,
						ConfigPlanChecks: resource.ConfigPlanChecks{PreApply: []plancheck.PlanCheck{
							plancheck.ExpectResourceAction(address, plancheck.ResourceActionUpdate),
							plancheck.ExpectUnknownValue(address, valuePath),
						}},
					},
					{Config: changed, PlanOnly: true, ExpectNonEmptyPlan: false},
				},
			})
		})
	}
}

func TestAccBudgetEmptyProviderBudgetTransitions(t *testing.T) {
	for _, test := range []struct {
		name  string
		steps []string
	}{
		{name: "create empty", steps: []string{"empty", "empty"}},
		{name: "entries to empty", steps: []string{"entries", "empty", "empty"}},
		{name: "empty to omitted", steps: []string{"empty", "omitted", "omitted"}},
		{name: "entries to omitted", steps: []string{"entries", "omitted", "omitted"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			configFor := func(kind string) string {
				providers := ""
				switch kind {
				case "empty":
					providers = "provider_budgets = []"
				case "entries":
					providers = `provider_budgets = [{ provider = "openai", limit_type = "capped", budget_limit_usd = "400" }]`
				}
				return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_api_key_budget" "test" {
  api_key_id       = %q
  budget_limit_usd = "500.00"
  %s
}
`, budgetTestAPIKeyID, providers)
			}
			steps := make([]resource.TestStep, 0, len(test.steps)+1)
			for i, kind := range test.steps {
				steps = append(steps, resource.TestStep{Config: configFor(kind), PlanOnly: i > 0, ExpectNonEmptyPlan: false})
			}
			// Apply each transition separately: only the final repeated
			// configuration is plan-only.
			for i := 1; i < len(steps)-1; i++ {
				steps[i].PlanOnly = false
			}
			steps = append(steps, resource.TestStep{Config: configFor(test.steps[len(test.steps)-1]), PlanOnly: true, ExpectNonEmptyPlan: false})
			resource.Test(t, resource.TestCase{ProtoV6ProviderFactories: testAccProtoV6ProviderFactories, Steps: steps})
		})
	}
}

func TestAccBudgetImportBlocksReportNoChanges(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test disabled")
	}
	fake := newFakeAPI(t, emptyOmitted)
	for path, body := range map[string]string{
		fmt.Sprintf("/ai-optimizer/v1beta/organizations/org1/users/%s/budget", budgetTestUserID): `{"budgetLimitUsd":"90000.00","limitType":"BUDGET_LIMIT_TYPE_CAPPED","providerBudgets":[{"provider":"openai","limitType":"PROVIDER_BUDGET_LIMIT_TYPE_CAPPED","budgetLimitUsd":"400.00"}]}`,
		"/ai-optimizer/v1beta/organizations/org1/budget":                                         `{"budgetLimitUsd":"90000.00","budgetType":"BUDGET_TYPE_POOLED","providerBudgets":[{"provider":"openai","limitType":"PROVIDER_BUDGET_LIMIT_TYPE_CAPPED","budgetLimitUsd":"400.00"}]}`,
	} {
		if status, _ := budgetReviewRequest(t, fake, http.MethodPatch, path, body); status != http.StatusOK {
			t.Fatalf("seed %s status = %d", path, status)
		}
	}
	config := testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_user_budget" "test" {
  user_id          = %q
  limit_type       = "capped"
  budget_limit_usd = "90000"
  provider_budgets = [{ provider = "openai", limit_type = "capped", budget_limit_usd = "400" }]
}
resource "kimchi_organization_budget" "test" {
  budget_type      = "pooled"
  budget_limit_usd = "90000"
  provider_budgets = [{ provider = "openai", limit_type = "capped", budget_limit_usd = "400" }]
}
import {
  to = kimchi_user_budget.test
  identity = {
    organization_id = "org1"
    user_id         = %q
  }
}
import {
  to = kimchi_organization_budget.test
  id = "pooled"
}
`, budgetTestUserID, budgetTestUserID)
	dir := t.TempDir()
	cli := newTestTerraformCLI(t, dir)
	requireTerraformAtLeast(t, cli.terraform, 1, 12)
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	output := cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if !strings.Contains(output, "2 imported, 0 added, 0 changed") {
		t.Fatalf("import apply was not change-free:\n%s", output)
	}
	if output = cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("non-empty plan after import:\n%s", output)
	}
}

func TestAccBudgetZeroTotalCanBeImported(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	config := budgetReviewResourceConfig(fake, "kimchi_api_key_budget", fmt.Sprintf("api_key_id = %q", budgetTestAPIKeyID))
	config = strings.Replace(config, `"100.00"`, `"0"`, 1)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: config},
			{
				Config: config, ResourceName: "kimchi_api_key_budget.test", ImportState: true,
				ImportStateId: budgetTestAPIKeyID, ImportStateKind: resource.ImportCommandWithID,
				Check: resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "budget_limit_usd", "0.00"),
			},
			{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
		},
	})
}

func TestAccTeamBudgetTypeRefreshAndOmission(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	explicit := budgetReviewResourceConfig(fake, "kimchi_team_budget", fmt.Sprintf("team_id = %q\n  budget_type = \"per_user\"", budgetTestTeamID))
	omitted := budgetReviewResourceConfig(fake, "kimchi_team_budget", fmt.Sprintf("team_id = %q", budgetTestTeamID))
	pooled := strings.Replace(omitted, `"100.00"`, `"200.00"`, 1)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: omitted, Check: resource.TestCheckResourceAttr("kimchi_team_budget.test", "budget_type", "per_user")},
			{Config: explicit},
			{
				PreConfig: func() {
					status, _ := budgetReviewRequest(t, fake, http.MethodPatch, fmt.Sprintf("/ai-optimizer/v1beta/organizations/org1/teams/%s/budget", budgetTestTeamID), `{"budgetLimitUsd":"100.00","budgetType":"BUDGET_TYPE_POOLED"}`)
					if status != http.StatusOK {
						t.Fatalf("out-of-band PATCH status = %d", status)
					}
				},
				RefreshState: true, ExpectNonEmptyPlan: true,
				Check: resource.TestCheckResourceAttr("kimchi_team_budget.test", "budget_type", "pooled"),
			},
			{Config: pooled},
			{Config: pooled, Check: resource.TestCheckResourceAttr("kimchi_team_budget.test", "budget_type", "pooled")},
		},
	})
}

func TestFakeBudgetContract(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	teamPath := fmt.Sprintf("/ai-optimizer/v1beta/organizations/org1/teams/%s/budget", budgetTestTeamID)
	status, body := budgetReviewRequest(t, fake, http.MethodPatch, teamPath, `{"budgetLimitUsd":"12.345","providerBudgets":[{"provider":"openai","limitType":"PROVIDER_BUDGET_LIMIT_TYPE_CAPPED","budgetLimitUsd":"0.004"}]}`)
	if status != http.StatusOK || body["budgetType"] != "BUDGET_TYPE_PER_USER" || body["budgetLimitUsd"] != "12.345000" {
		t.Fatalf("team response: status = %d, body = %v", status, body)
	}
	providers := body["providerBudgets"].([]any)
	if providers[0].(map[string]any)["budgetLimitUsd"] != "0.004000" {
		t.Fatalf("provider amount = %v", providers[0])
	}

	for _, budgetType := range []string{"BUDGET_TYPE_PER_USER", "BUDGET_TYPE_POOLED"} {
		status, _ = budgetReviewRequest(t, fake, http.MethodPatch, "/ai-optimizer/v1beta/organizations/org1/budget", fmt.Sprintf(`{"budgetLimitUsd":"1","budgetType":%q}`, budgetType))
		if status != http.StatusOK {
			t.Fatalf("organization %s status = %d", budgetType, status)
		}
	}
	if _, exists := fake.budgets["org1/organization/BUDGET_TYPE_PER_USER"]; !exists {
		t.Fatal("per-user organization budget is missing")
	}
	if _, exists := fake.budgets["org1/organization/BUDGET_TYPE_POOLED"]; !exists {
		t.Fatal("pooled organization budget shares the per-user entry")
	}

	upperID := strings.ToUpper(budgetTestAPIKeyID)
	upperPath := fmt.Sprintf("/ai-optimizer/v1beta/organizations/org1/api-keys/%s/budget", upperID)
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		status, _ = budgetReviewRequest(t, fake, method, upperPath, "")
		if status != http.StatusNotFound {
			t.Errorf("upper-case API key %s status = %d", method, status)
		}
	}

	otherID := "88888888-8888-8888-8888-888888888888"
	fake.budgetRegisteredProviders[otherID] = fakeRegisteredProvider{organizationID: "org2", name: "Other provider"}
	status, _ = budgetReviewRequest(t, fake, http.MethodPatch, fmt.Sprintf("/ai-optimizer/v1beta/organizations/org1/api-keys/%s/budget", budgetTestAPIKeyID), fmt.Sprintf(`{"budgetLimitUsd":"1","providerBudgets":[{"providerId":%q,"limitType":"PROVIDER_BUDGET_LIMIT_TYPE_UNLIMITED"}]}`, otherID))
	if status != http.StatusBadRequest {
		t.Fatalf("provider ID from another organization status = %d", status)
	}
}
