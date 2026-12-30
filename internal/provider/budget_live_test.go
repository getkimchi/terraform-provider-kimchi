package provider

import (
	"context"
	"crypto/rand"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

// Live budget tests require an explicit opt-in, credentials, and an
// explicitly selected organization. No budget is overwritten to run a test.
func liveBudgetGate(enabled bool, apiKey, organizationID string) (string, error) {
	if !enabled {
		return "set KIMCHI_LIVE_TESTS=1 to run live budget tests", nil
	}
	if apiKey == "" {
		return "", fmt.Errorf("KIMCHI_LIVE_TESTS=1 requires KIMCHI_API_KEY")
	}
	if organizationID == "" {
		return "", fmt.Errorf("KIMCHI_LIVE_TESTS=1 requires KIMCHI_LIVE_ORGANIZATION_ID")
	}
	return "", nil
}

func liveBudgetPreCheck(t *testing.T) {
	t.Helper()
	skipReason, err := liveBudgetGate(liveTestsEnabled, liveAPIKey, liveOrganizationID)
	if err != nil {
		t.Fatal(err)
	}
	if skipReason != "" {
		t.Skip(skipReason)
	}
	if testing.Short() {
		t.Skip("live tests are skipped in -short mode")
	}
}

func testAccLiveBudgetProviderConfig() string {
	apiURL := liveAPIURL
	if apiURL == "" {
		apiURL = defaultAPIURL
	}
	return testAccTerraformBlock() + fmt.Sprintf(`
provider "kimchi" {
  api_url         = %q
  api_key         = %q
  organization_id = %q
}
`, apiURL, liveAPIKey, liveOrganizationID)
}

func newLiveBudgetClient(t *testing.T) *kimchiapi.Client {
	t.Helper()
	apiURL := liveAPIURL
	if apiURL == "" {
		apiURL = defaultAPIURL
	}
	client, err := kimchiapi.New(apiURL, liveAPIKey, "test")
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func requireLiveBudgetAbsent(t *testing.T, description string, get func(context.Context, *kimchiapi.Client) error) {
	t.Helper()
	err := get(context.Background(), newLiveBudgetClient(t))
	if err == nil {
		t.Fatalf("refusing to change the %s budget because it already exists; choose an organization without that budget or remove it first", description)
	}
	if apiErrorStatus(err) != http.StatusNotFound {
		t.Fatalf("cannot verify that the %s budget is absent: %v", description, err)
	}
}

func newRandomUUID(t *testing.T) string {
	t.Helper()
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		t.Fatal(err)
	}
	value[6] = value[6]&0x0f | 0x40
	value[8] = value[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", value[0:4], value[4:6], value[6:8], value[8:10], value[10:16])
}

func TestLiveBudgetGate(t *testing.T) {
	t.Parallel()
	if reason, err := liveBudgetGate(false, "configured-key", "configured-org"); err != nil || reason == "" {
		t.Fatalf("disabled gate: reason = %q, error = %v", reason, err)
	}
	for _, test := range []struct {
		name string
		key  string
		org  string
		want string
	}{
		{name: "missing key", org: "org", want: "KIMCHI_API_KEY"},
		{name: "missing live organization", key: "key", want: "KIMCHI_LIVE_ORGANIZATION_ID"},
	} {
		t.Run(test.name, func(t *testing.T) {
			reason, err := liveBudgetGate(true, test.key, test.org)
			if reason != "" || err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("reason = %q, error = %v", reason, err)
			}
		})
	}
	if reason, err := liveBudgetGate(true, "key", "org"); err != nil || reason != "" {
		t.Fatalf("enabled gate: reason = %q, error = %v", reason, err)
	}
}

func TestRandomLiveUUID(t *testing.T) {
	t.Parallel()
	first := newRandomUUID(t)
	second := newRandomUUID(t)
	if first == second || !budgetUUIDPattern.MatchString(first) || !budgetUUIDPattern.MatchString(second) {
		t.Fatalf("UUIDs = %q and %q", first, second)
	}
}

func TestAccLiveBudgetOrganization(t *testing.T) {
	liveBudgetPreCheck(t)
	requireLiveBudgetAbsent(t, "pooled organization", func(ctx context.Context, client *kimchiapi.Client) error {
		_, err := client.GetOrganizationBudget(ctx, liveOrganizationID, kimchiapi.BudgetTypePooled)
		return err
	})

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

func TestAccLiveBudgetUser(t *testing.T) {
	liveBudgetPreCheck(t)
	testUserID := newRandomUUID(t)
	requireLiveBudgetAbsent(t, "test user", func(ctx context.Context, client *kimchiapi.Client) error {
		_, err := client.GetUserBudget(ctx, liveOrganizationID, testUserID)
		return err
	})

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
				Config: testAccLiveBudgetProviderConfig() + fmt.Sprintf(`
resource "kimchi_user_budget" "test" {
  user_id    = %q
  limit_type = "inherit"
}`, testUserID),
				Check: resource.TestCheckResourceAttr("kimchi_user_budget.test", "limit_type", "inherit"),
			},
			{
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

func TestAccLiveBudgetTeam(t *testing.T) {
	liveBudgetPreCheck(t)
	testTeamID := newRandomUUID(t)
	requireLiveBudgetAbsent(t, "test team", func(ctx context.Context, client *kimchiapi.Client) error {
		_, err := client.GetTeamBudget(ctx, liveOrganizationID, testTeamID)
		return err
	})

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
}`, testTeamID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_team_budget.test", "team_id", testTeamID),
					resource.TestCheckResourceAttr("kimchi_team_budget.test", "budget_type", "pooled"),
					resource.TestCheckResourceAttr("kimchi_team_budget.test", "budget_limit_usd", "200.00"),
				),
			},
			{
				Config: testAccLiveBudgetProviderConfig() + fmt.Sprintf(`
resource "kimchi_team_budget" "test" {
  team_id          = %q
  budget_type      = "per_user"
  budget_limit_usd = "100.00"
}`, testTeamID),
				Check: resource.TestCheckResourceAttr("kimchi_team_budget.test", "budget_type", "per_user"),
			},
		},
	})
}

func TestAccLiveBudgetAPIKey(t *testing.T) {
	liveBudgetPreCheck(t)
	if liveAPIKeyID == "" {
		t.Skip("KIMCHI_LIVE_API_KEY_ID is not set; skipping only the API key budget live test")
	}
	if err := validateLowerUUID("KIMCHI_LIVE_API_KEY_ID", liveAPIKeyID); err != nil {
		t.Fatal(err)
	}
	requireLiveBudgetAbsent(t, "test API key", func(ctx context.Context, client *kimchiapi.Client) error {
		_, err := client.GetAPIKeyBudget(ctx, liveOrganizationID, liveAPIKeyID)
		return err
	})

	resource.Test(t, resource.TestCase{
		PreCheck:                 func() { liveBudgetPreCheck(t) },
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccLiveBudgetProviderConfig() + fmt.Sprintf(`
resource "kimchi_api_key_budget" "test" {
  api_key_id       = %q
  budget_limit_usd = "100.00"
}`, liveAPIKeyID),
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "api_key_id", liveAPIKeyID),
					resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "budget_limit_usd", "100.00"),
				),
			},
			{
				Config: testAccLiveBudgetProviderConfig() + fmt.Sprintf(`
resource "kimchi_api_key_budget" "test" {
  api_key_id       = %q
  budget_limit_usd = "150.00"
}`, liveAPIKeyID),
				Check: resource.TestCheckResourceAttr("kimchi_api_key_budget.test", "budget_limit_usd", "150.00"),
			},
		},
	})
}
