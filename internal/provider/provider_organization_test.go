package provider

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/resource"
	tfresource "github.com/hashicorp/terraform-plugin-testing/helper/resource"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const secretForOrganizationConfig = `
resource "kimchi_secret" "test" {
  name         = "test secret"
  host         = "api.example.com"
  value        = "test-value"
  available_to = "me"

  header = { name = "Authorization" }
}
`

func TestRequireOrganization(t *testing.T) {
	t.Parallel()

	help := "the API key can access multiple organizations; set organization_id in the provider configuration"

	t.Run("returns the organization ID when set", func(t *testing.T) {
		t.Parallel()

		resp := &resource.ConfigureResponse{}
		data := &providerData{organizationID: "org1", organizationHelp: help}
		if got := requireOrganization(data, resp); got != "org1" {
			t.Fatalf("got organization %q, want org1", got)
		}
		if resp.Diagnostics.HasError() {
			t.Fatalf("unexpected diagnostics: %v", resp.Diagnostics)
		}
	})

	t.Run("reports the help text when empty", func(t *testing.T) {
		t.Parallel()

		resp := &resource.ConfigureResponse{}
		data := &providerData{organizationHelp: help}
		if got := requireOrganization(data, resp); got != "" {
			t.Fatalf("got organization %q, want empty", got)
		}
		diags := resp.Diagnostics
		if len(diags) != 1 {
			t.Fatalf("got %d diagnostics, want 1", len(diags))
		}
		if diags[0].Summary() != "Unable to determine Kimchi organization" {
			t.Fatalf("got summary %q", diags[0].Summary())
		}
		if diags[0].Detail() != help {
			t.Fatalf("got detail %q, want %q", diags[0].Detail(), help)
		}
	})
}

func TestAccProvider_SeveralOrganizationsNoneChosenDataSourceLists(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setOrgs([]kimchiapi.Organization{
		{ID: "org1", Name: "One"},
		{ID: "org2", Name: "Two"},
	})

	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: testAccProviderConfigNoOrg(fake.server.URL) + `
data "kimchi_organizations" "all" {}
`,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.#", "2"),
					tfresource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.0.id", "org1"),
					tfresource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.0.name", "One"),
					tfresource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.1.id", "org2"),
					tfresource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.1.name", "Two"),
				),
			},
		},
	})
}

func TestAccProvider_SeveralOrganizationsNoneChosenResourceErrors(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setOrgs([]kimchiapi.Organization{
		{ID: "org1", Name: "One"},
		{ID: "org2", Name: "Two"},
	})

	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: testAccProviderConfigNoOrg(fake.server.URL) + secretForOrganizationConfig,
				ExpectError: regexp.MustCompile(strings.Join([]string{
					`Unable to determine Kimchi organization`,
					`the API key can access multiple organizations`,
					`One \(id org1\)`,
					`Two \(id org2\)`,
				}, `[\s\S]*`)),
			},
		},
	})
}

func TestAccProvider_SeveralOrganizationsChosenOrganizationIdUnchanged(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setOrgs([]kimchiapi.Organization{
		{ID: "org1", Name: "One"},
		{ID: "org2", Name: "Two"},
	})

	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: testAccProviderConfig(fake.server.URL) + secretForOrganizationConfig,
				Check: tfresource.ComposeAggregateTestCheckFunc(
					tfresource.TestCheckResourceAttr("kimchi_secret.test", "name", "test secret"),
					tfresource.TestCheckResourceAttr("kimchi_secret.test", "host", "api.example.com"),
					tfresource.TestCheckResourceAttrSet("kimchi_secret.test", "id"),
				),
			},
		},
	})
}

func TestAccProvider_NoOrganizationsDataSourceEmpty(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setOrgs(nil)

	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: testAccProviderConfigNoOrg(fake.server.URL) + `
data "kimchi_organizations" "all" {}
`,
				Check: tfresource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.#", "0"),
			},
		},
	})
}

func TestAccProvider_NoOrganizationsResourceErrors(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setOrgs(nil)

	tfresource.Test(t, tfresource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []tfresource.TestStep{
			{
				Config: testAccProviderConfigNoOrg(fake.server.URL) + secretForOrganizationConfig,
				ExpectError: regexp.MustCompile(strings.Join([]string{
					`Unable to determine Kimchi organization`,
					`the API key is not associated with any organization`,
					`KIMCHI_ORGANIZATION_ID`,
				}, `[\s\S]*`)),
			},
		},
	})
}
