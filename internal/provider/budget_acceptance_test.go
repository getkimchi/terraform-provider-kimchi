package provider

import (
	"fmt"
	"io"
	"net/http"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

const budgetTestOrgID = "org1"
const budgetTestAPIKeyID = "44444444-4444-4444-4444-444444444444"
const budgetTestUserID = "terraform-test@example.com"
const budgetTestTeamID = "55555555-5555-5555-5555-555555555555"

// budgetConfig renders a budget resource configuration.
func budgetConfig(limit string) string {
	return testAccProviderConfig(fakeAPIURL) + fmt.Sprintf(`
resource "kimchi_api_key_budget" "test" {
  api_key_id       = %q
  budget_limit_usd = %q
}
`, budgetTestAPIKeyID, limit)
}

func TestAccAPIKeyBudget_Lifecycle(t *testing.T) {
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: budgetConfig("500.00"),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "id", budgetTestAPIKeyID),
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "api_key_id", budgetTestAPIKeyID),
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "budget_limit_usd", "500.00"),
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "organization_id", budgetTestOrgID),
					resource.TestCheckResourceAttrSet("kimchi_api_key_budget.test", "total_spend_usd"),
					resource.TestCheckResourceAttrSet("kimchi_api_key_budget.test", "usage_pct"),
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "exhausted", "false"),
				),
			},
			{
				// In-place update.
				Config: budgetConfig("750.00"),
				Check:  resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "budget_limit_usd", "750.00"),
			},
			{
				// Import by owner key.
				Config:                  budgetConfig("750.00"),
				ResourceName:            "kimchi_api_key_budget.test",
				ImportState:             true,
				ImportStateId:           budgetTestAPIKeyID,
				ImportStateVerify:       true,
				ImportStateVerifyIgnore: []string{"provider_budgets"},
			},
		},
	})
}

func TestAccUserBudget_Lifecycle(t *testing.T) {
	capped := testAccProviderConfig(fakeAPIURL) + fmt.Sprintf(`
resource "kimchi_user_budget" "test" {
  user_id          = %q
  limit_type       = "capped"
  budget_limit_usd = "100.00"
}
`, budgetTestUserID)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: capped,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_user_budget.test", "user_id", budgetTestUserID),
					resource.TestCheckResourceAttr("kimchi_user_budget.test", "limit_type", "capped"),
					resource.TestCheckResourceAttr("kimchi_user_budget.test", "budget_limit_usd", "100.00"),
				),
			},
			{
				// Switch to inherit.
				Config: testAccProviderConfig(fakeAPIURL) + fmt.Sprintf(`
resource "kimchi_user_budget" "test" {
  user_id    = %q
  limit_type = "inherit"
}
`, budgetTestUserID),
				Check: resource.TestCheckResourceAttr("kimchi_user_budget.test", "limit_type", "inherit"),
			},
			{
				// Switch to unlimited.
				Config: testAccProviderConfig(fakeAPIURL) + fmt.Sprintf(`
resource "kimchi_user_budget" "test" {
  user_id    = %q
  limit_type = "unlimited"
}
`, budgetTestUserID),
				Check: resource.TestCheckResourceAttr("kimchi_user_budget.test", "limit_type", "unlimited"),
			},
			{
				// Back to capped.
				Config: capped,
			},
		},
	})
}

func TestAccTeamBudget_Lifecycle(t *testing.T) {
	pooled := testAccProviderConfig(fakeAPIURL) + fmt.Sprintf(`
resource "kimchi_team_budget" "test" {
  team_id          = %q
  budget_type      = "pooled"
  budget_limit_usd = "1000.00"
}
`, budgetTestTeamID)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: pooled,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_team_budget.test", "team_id", budgetTestTeamID),
					resource.TestCheckResourceAttr("kimchi_team_budget.test", "budget_type", "pooled"),
					resource.TestCheckResourceAttr("kimchi_team_budget.test", "budget_limit_usd", "1000.00"),
				),
			},
			{
				// Switch tracking mode.
				Config: testAccProviderConfig(fakeAPIURL) + fmt.Sprintf(`
resource "kimchi_team_budget" "test" {
  team_id          = %q
  budget_type      = "per_user"
  budget_limit_usd = "100.00"
}
`, budgetTestTeamID),
				Check: resource.TestCheckResourceAttr("kimchi_team_budget.test", "budget_type", "per_user"),
			},
			{
				Config: pooled,
			},
		},
	})
}

func TestAccOrganizationBudget_Lifecycle(t *testing.T) {
	pooled := testAccProviderConfig(fakeAPIURL) + `
resource "kimchi_organization_budget" "test" {
  budget_type      = "pooled"
  budget_limit_usd = "10000.00"
}`

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: pooled,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_organization_budget.test", "budget_type", "pooled"),
					resource.TestCheckResourceAttr("kimchi_organization_budget.test", "budget_limit_usd", "10000.00"),
					resource.TestCheckResourceAttrSet("kimchi_organization_budget.test", "total_spend_usd"),
				),
			},
			{
				// budget_type is the identity: changing it replaces.
				Config: testAccProviderConfig(fakeAPIURL) + `
resource "kimchi_organization_budget" "test" {
  budget_type      = "per_user"
  budget_limit_usd = "50.00"
}`,
				Check: resource.TestCheckResourceAttr("kimchi_organization_budget.test", "budget_type", "per_user"),
			},
			{
				Config: pooled,
			},
		},
	})
}

func TestAccBudget_GoneExternally(t *testing.T) {
	same := budgetConfig("500.00")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: same},
			{
				PreConfig: func() {
					req, _ := http.NewRequest(http.MethodDelete,
						fmt.Sprintf("%s/ai-optimizer/v1beta/organizations/%s/api-keys/%s/budget",
							fakeAPIURL, budgetTestOrgID, budgetTestAPIKeyID), nil)
					resp, err := http.DefaultClient.Do(req)
					if err != nil {
						t.Fatalf("out-of-band delete: %v", err)
					}
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				},
				RefreshState:       true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

func TestAccBudget_ProviderBudgets(t *testing.T) {
	withProviders := testAccProviderConfig(fakeAPIURL) + fmt.Sprintf(`
resource "kimchi_api_key_budget" "test" {
  api_key_id       = %q
  budget_limit_usd = "500.00"
  provider_budgets = [
    { provider = "openai", limit_type = "capped", budget_limit_usd = "400.00" },
    { provider = "anthropic", limit_type = "unlimited" },
  ]
}
`, budgetTestAPIKeyID)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: withProviders,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "provider_budgets.#", "2"),
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "provider_budgets.0.provider", "openai"),
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "provider_budgets.0.limit_type", "capped"),
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "provider_budgets.1.provider", "anthropic"),
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "provider_budgets.1.limit_type", "unlimited"),
				),
			},
			{
				// Empty provider_budgets is valid and converges.
				Config: budgetConfig("500.00"),
			},
		},
	})
}

func TestAccBudget_ValidationErrors(t *testing.T) {
	cases := []struct {
		name   string
		config string
		expect string
	}{
		{
			"bad budget_limit_usd",
			budgetConfig("-5"),
			"Invalid budget_limit_usd",
		},
		{
			"provider entry with both provider and provider_id",
			testAccProviderConfig(fakeAPIURL) + fmt.Sprintf(`
resource "kimchi_api_key_budget" "test" {
  api_key_id       = %q
  budget_limit_usd = "100"
  provider_budgets = [
    { provider = "openai", provider_id = "44444444-4444-4444-4444-444444444444", limit_type = "unlimited" },
  ]
}
`, budgetTestAPIKeyID),
			"sets both provider and provider_id",
		},
		{
			"user capped without limit",
			testAccProviderConfig(fakeAPIURL) + fmt.Sprintf(`
resource "kimchi_user_budget" "test" {
  user_id    = %q
  limit_type = "capped"
}`, budgetTestUserID),
			"budget_limit_usd is required when limit_type is capped",
		},
		{
			"user zero cap rejected",
			testAccProviderConfig(fakeAPIURL) + fmt.Sprintf(`
resource "kimchi_user_budget" "test" {
  user_id          = %q
  limit_type       = "capped"
  budget_limit_usd = "0"
}`, budgetTestUserID),
			"A zero cap is not representable",
		},
		{
			"user limit forbidden with unlimited",
			testAccProviderConfig(fakeAPIURL) + fmt.Sprintf(`
resource "kimchi_user_budget" "test" {
  user_id          = %q
  limit_type       = "unlimited"
  budget_limit_usd = "100.00"
}`, budgetTestUserID),
			"budget_limit_usd is ignored when limit_type is unlimited",
		},
		{
			"bad budget_type",
			testAccProviderConfig(fakeAPIURL) + fmt.Sprintf(`
resource "kimchi_team_budget" "test" {
  team_id          = %q
  budget_type      = "sometimes"
  budget_limit_usd = "100"
}`, budgetTestTeamID),
			`must be "per_user" or "pooled"`,
		},
		{
			"non-UUID team_id",
			testAccProviderConfig(fakeAPIURL) + `
resource "kimchi_team_budget" "test" {
  team_id          = "not-a-uuid"
  budget_limit_usd = "100"
}`,
			"must be a UUID",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
				Steps: []resource.TestStep{
					{
						Config:      tc.config,
						ExpectError: regexp.MustCompile(regexp.QuoteMeta(tc.expect)),
					},
				},
			})
		})
	}
}

func TestAccBudget_EchoAndIdempotency(t *testing.T) {
	// Non-canonical limit forms must apply cleanly against the fixed6
	// echo and re-plan with no diff.
	same := budgetConfig("500.50")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: same},
			{Config: same},
		},
	})
}

func TestAccBudget_StatusRefreshNoSpuriousDiff(t *testing.T) {
	same := budgetConfig("500.00")
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{Config: same},
			{RefreshState: true},
			{
				Config: same,
				Check:  resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "budget_limit_usd", "500.00"),
			},
		},
	})
}

// fakeAPIURL is set by TestAccBudgetMain which creates the fake server.
// This mirrors their existing pattern where the fake is started once for all
// acceptance tests.
var fakeAPIURL = "http://localhost:0" // overridden by TestAccBudgetMain

func TestAccBudgetMain(t *testing.T) {
	// Start the fake API once for all budget acceptance tests.
	fake := newFakeAPI(t, emptyOmitted)
	fakeAPIURL = fake.server.URL

	t.Run("APIKeyBudget_Lifecycle", TestAccAPIKeyBudget_Lifecycle)
	t.Run("UserBudget_Lifecycle", TestAccUserBudget_Lifecycle)
	t.Run("TeamBudget_Lifecycle", TestAccTeamBudget_Lifecycle)
	t.Run("OrganizationBudget_Lifecycle", TestAccOrganizationBudget_Lifecycle)
	t.Run("GoneExternally", TestAccBudget_GoneExternally)
	t.Run("ProviderBudgets", TestAccBudget_ProviderBudgets)
	t.Run("ValidationErrors", TestAccBudget_ValidationErrors)
	t.Run("EchoAndIdempotency", TestAccBudget_EchoAndIdempotency)
	t.Run("StatusRefreshNoSpuriousDiff", TestAccBudget_StatusRefreshNoSpuriousDiff)
}
