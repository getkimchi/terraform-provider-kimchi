package provider

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/statecheck"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestAccOrganizations_ShouldListAndSortWhenFakeReturnsOrgs(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setOrgs([]kimchiapi.Organization{
		{ID: "11111111-1111-1111-1111-111111111111", Name: "Second"},
		{ID: "00000000-0000-0000-0000-000000000000", Name: "First"},
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig(fake.server.URL) + `
data "kimchi_organizations" "all" {}
`,
				Check: resource.ComposeAggregateTestCheckFunc(
					resource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.#", "2"),
					// Sorted by ID: the zero-UUID org comes first.
					resource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.0.id", "00000000-0000-0000-0000-000000000000"),
					resource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.0.name", "First"),
					resource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.1.id", "11111111-1111-1111-1111-111111111111"),
					resource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.1.name", "Second"),
				),
			},
		},
	})
}

func TestAccOrganizations_ShouldListEveryIDWhenNamesAreNotUnique(t *testing.T) {
	// Organization names are not unique: a key can see several organizations
	// with the same name, and filtering by name must keep every matching ID.
	fake := newFakeAPI(t, emptyOmitted)
	fake.setOrgs([]kimchiapi.Organization{
		{ID: "22222222-2222-2222-2222-222222222222", Name: "My organization"},
		{ID: "11111111-1111-1111-1111-111111111111", Name: "My organization"},
	})

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig(fake.server.URL) + `
data "kimchi_organizations" "all" {}

output "organization_ids_by_name" {
  value = [for org in data.kimchi_organizations.all.organizations : org.id if org.name == "My organization"]
}
`,
				Check: resource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.#", "2"),
				// Sorted by ID: 11111111 comes first, 22222222 second.
				ConfigStateChecks: []statecheck.StateCheck{
					statecheck.ExpectKnownOutputValue("organization_ids_by_name", knownvalue.ListExact([]knownvalue.Check{
						knownvalue.StringExact("11111111-1111-1111-1111-111111111111"),
						knownvalue.StringExact("22222222-2222-2222-2222-222222222222"),
					})),
				},
			},
		},
	})
}

func TestAccOrganizations_ShouldReturnEmptyWhenNoOrgs(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	fake.setOrgs(nil)

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig(fake.server.URL) + `
data "kimchi_organizations" "all" {}
`,
				Check: resource.TestCheckResourceAttr("data.kimchi_organizations.all", "organizations.#", "0"),
			},
		},
	})
}

func TestAccOrganizations_ShouldErrorWhenAPIFails(t *testing.T) {
	// A server that always answers 500: the data source must surface the
	// error, never an empty list.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"boom"}`))
	}))
	defer srv.Close()

	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccProtoV6ProviderFactories,
		Steps: []resource.TestStep{
			{
				Config: testAccProviderConfig(srv.URL) + `
data "kimchi_organizations" "all" {}
`,
				ExpectError: regexp.MustCompile(`(?i)failed to list organizations`),
			},
		},
	})
}
