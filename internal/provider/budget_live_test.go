package provider

import (
	"fmt"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

// Live budget acceptance tests. They run only when TF_ACC is set and the
// real credentials were present in the environment at test start (they are
// captured before TestMain unsets the provider env vars). They talk to the
// real Kimchi API and mutate budgets in the test organization.

const (
	liveTestOrgID     = "c3f4dbff-7c59-4144-a9b4-3b8910a917f2"
	liveTestAPIKeyID  = "c011985d-5205-4149-99f9-08cae13af7dc"
	liveTestTeamID    = "00000000-0000-0000-0000-000000000001"
	liveDefaultAPIURL = "https://api.kimchi.dev"
)

// liveBudgetPreCheck gates live tests behind TF_ACC and captured
// credentials. Without them the tests skip, so CI never hits the real API.
func liveBudgetPreCheck(t *testing.T) {
	t.Helper()
	if testing.Short() {
		t.Skip("live tests are skipped in -short mode")
	}
	if liveAPIKey == "" {
		t.Skip("KIMCHI_API_KEY not set at test start; skipping live budget tests")
	}
}

func testAccLiveBudgetProviderConfig() string {
	apiURL := liveAPIURL
	if apiURL == "" {
		apiURL = liveDefaultAPIURL
	}
	orgID := liveOrganizationID
	if orgID == "" {
		orgID = liveTestOrgID
	}
	return testAccTerraformBlock() + fmt.Sprintf(`
provider "kimchi" {
  api_url         = %q
  api_key         = %q
  organization_id = %q
}
`, apiURL, liveAPIKey, orgID)
}

// TestAccLiveBudgetOrganization exercises the full kimchi_organization_budget
// lifecycle against the live API: create, update, destroy.
func TestAccLiveBudgetOrganization(t *testing.T) {
	liveBudgetPreCheck(t)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { liveBudgetPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccLiveBudgetProviderConfig() + `
resource "kimchi_organization_budget" "test" {
  budget_type      = "pooled"
  budget_limit_usd = "100.00"
}`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_organization_budget.test", "budget_type", "pooled"),
					resource.TestCheckResourceAttr("kimchi_organization_budget.test", "budget_limit_usd", "100.00"),
					resource.TestCheckResourceAttrSet("kimchi_organization_budget.test", "total_spend_usd"),
					resource.TestCheckResourceAttrSet("kimchi_organization_budget.test", "usage_pct"),
					resource.TestCheckResourceAttr("kimchi_organization_budget.test", "exhausted", "false"),
				),
			},
			{
				// In-place update.
				Config: testAccLiveBudgetProviderConfig() + `
resource "kimchi_organization_budget" "test" {
  budget_type      = "pooled"
  budget_limit_usd = "200.00"
}`,
				Check: resource.TestCheckResourceAttr("kimchi_organization_budget.test", "budget_limit_usd", "200.00"),
			},
		},
	})
}

// TestAccLiveBudgetUser exercises the full kimchi_user_budget lifecycle
// against the live API. User IDs are opaque strings, so a test-scoped ID
// is used.
func TestAccLiveBudgetUser(t *testing.T) {
	liveBudgetPreCheck(t)

	testUserID := fmt.Sprintf("tf-live-test-%d@kimchi.dev", os.Getpid())
	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { liveBudgetPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccLiveBudgetProviderConfig() + fmt.Sprintf(`
resource "kimchi_user_budget" "test" {
  user_id          = %q
  limit_type       = "capped"
  budget_limit_usd = "50.00"
}`, testUserID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_user_budget.test", "user_id", testUserID),
					resource.TestCheckResourceAttr("kimchi_user_budget.test", "limit_type", "capped"),
					resource.TestCheckResourceAttr("kimchi_user_budget.test", "budget_limit_usd", "50.00"),
				),
			},
			{
				// Switch to inherit.
				Config: testAccLiveBudgetProviderConfig() + fmt.Sprintf(`
resource "kimchi_user_budget" "test" {
  user_id    = %q
  limit_type = "inherit"
}`, testUserID),
				Check: resource.TestCheckResourceAttr("kimchi_user_budget.test", "limit_type", "inherit"),
			},
			{
				// Back to capped with a different limit.
				Config: testAccLiveBudgetProviderConfig() + fmt.Sprintf(`
resource "kimchi_user_budget" "test" {
  user_id          = %q
  limit_type       = "capped"
  budget_limit_usd = "75.00"
}`, testUserID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_user_budget.test", "limit_type", "capped"),
					resource.TestCheckResourceAttr("kimchi_user_budget.test", "budget_limit_usd", "75.00"),
				),
			},
			{
				// Switch to unlimited.
				Config: testAccLiveBudgetProviderConfig() + fmt.Sprintf(`
resource "kimchi_user_budget" "test" {
  user_id    = %q
  limit_type = "unlimited"
}`, testUserID),
				Check: resource.TestCheckResourceAttr("kimchi_user_budget.test", "limit_type", "unlimited"),
			},
		},
	})
}

// TestAccLiveBudgetTeam exercises the full kimchi_team_budget lifecycle
// against the live API. Team IDs are UUIDs; a zero-UUID is used as a
// test-scoped team.
func TestAccLiveBudgetTeam(t *testing.T) {
	liveBudgetPreCheck(t)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { liveBudgetPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccLiveBudgetProviderConfig() + fmt.Sprintf(`
resource "kimchi_team_budget" "test" {
  team_id          = %q
  budget_type      = "pooled"
  budget_limit_usd = "200.00"
}`, liveTestTeamID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_team_budget.test", "team_id", liveTestTeamID),
					resource.TestCheckResourceAttr("kimchi_team_budget.test", "budget_type", "pooled"),
					resource.TestCheckResourceAttr("kimchi_team_budget.test", "budget_limit_usd", "200.00"),
				),
			},
			{
				// Switch tracking mode.
				Config: testAccLiveBudgetProviderConfig() + fmt.Sprintf(`
resource "kimchi_team_budget" "test" {
  team_id          = %q
  budget_type      = "per_user"
  budget_limit_usd = "100.00"
}`, liveTestTeamID),
				Check: resource.TestCheckResourceAttr("kimchi_team_budget.test", "budget_type", "per_user"),
			},
		},
	})
}

// TestAccLiveBudgetAPIKey exercises the kimchi_api_key_budget lifecycle
// against the live API. It uses the dedicated test API key in the test
// organization (the API rejects budgets for non-existent keys).
func TestAccLiveBudgetAPIKey(t *testing.T) {
	liveBudgetPreCheck(t)

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { liveBudgetPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccLiveBudgetProviderConfig() + fmt.Sprintf(`
resource "kimchi_api_key_budget" "test" {
  api_key_id       = %q
  budget_limit_usd = "100.00"
}`, liveTestAPIKeyID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "api_key_id", liveTestAPIKeyID),
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "budget_limit_usd", "100.00"),
				),
			},
			{
				Config: testAccLiveBudgetProviderConfig() + fmt.Sprintf(`
resource "kimchi_api_key_budget" "test" {
  api_key_id       = %q
  budget_limit_usd = "150.00"
}`, liveTestAPIKeyID),
				Check: resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "budget_limit_usd", "150.00"),
			},
		},
	})
}
