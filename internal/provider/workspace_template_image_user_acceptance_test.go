package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
)

func TestAccWorkspaceTemplate_ImageUserPlanValidation(t *testing.T) {
	for _, test := range []struct {
		name    string
		body    string
		message string
	}{
		{name: "without_image", body: `  image_user = { username = "app" }`, message: `image_user[[:space:]]+only[[:space:]]+works[[:space:]]+with[[:space:]]+a[[:space:]]+custom[[:space:]]+image`},
		{name: "empty_object", body: "  image = \"registry.example.com/team/app:1\"\n  image_user = {}", message: `Set[[:space:]]+at[[:space:]]+least[[:space:]]+one[[:space:]]+field,[[:space:]]+or[[:space:]]+remove[[:space:]]+image_user`},
		{name: "empty_string", body: "  image = \"registry.example.com/team/app:1\"\n  image_user = { username = \"\" }", message: `must[[:space:]]+not[[:space:]]+be[[:space:]]+empty;[[:space:]]+leave[[:space:]]+it[[:space:]]+out[[:space:]]+instead`},
		{name: "uid_zero", body: "  image = \"registry.example.com/team/app:1\"\n  image_user = { uid = 0 }", message: `between[[:space:]]+1[[:space:]]+and[[:space:]]+2147483647`},
		{name: "gid_zero", body: "  image = \"registry.example.com/team/app:1\"\n  image_user = { gid = 0 }", message: `between[[:space:]]+1[[:space:]]+and[[:space:]]+2147483647`},
		{name: "uid_too_large", body: "  image = \"registry.example.com/team/app:1\"\n  image_user = { uid = 2147483648 }", message: `between[[:space:]]+1[[:space:]]+and[[:space:]]+2147483647`},
		{name: "gid_too_large", body: "  image = \"registry.example.com/team/app:1\"\n  image_user = { gid = 2147483648 }", message: `between[[:space:]]+1[[:space:]]+and[[:space:]]+2147483647`},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{{
					Config:      imageTemplateConfig(fake, test.body),
					ExpectError: regexp.MustCompile(test.message),
				}},
			})
			for _, request := range fake.recordedRequests() {
				if request.Method == "POST" && strings.Contains(request.Path, "workspace-templates") {
					t.Fatalf("invalid image_user sent a POST: %#v", request)
				}
			}
		})
	}
}

func TestAccWorkspaceTemplate_UnknownImageUserValuesSkipValidation(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
	}{
		{name: "unknown_image", body: `  image = "registry.example.com/team/app:${terraform_data.source.output}"
  image_user = { username = "app" }`},
		{name: "unknown_object", body: `  image = "registry.example.com/team/app:1"
  image_user = terraform_data.source.output`},
		{name: "unknown_only_field", body: `  image = "registry.example.com/team/app:1"
  image_user = { uid = terraform_data.source.output }`},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			config := testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "terraform_data" "source" {
  input = %s
}
resource "kimchi_workspace_template" "test" {
  name = "unknown-image-user-values"
%s
}
`, map[string]string{"unknown_image": `"value"`, "unknown_object": `{ uid = 1000 }`, "unknown_only_field": "1000"}[test.name], test.body)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{{
					Config:             config,
					PlanOnly:           true,
					ExpectNonEmptyPlan: true,
				}},
			})
		})
	}
}
