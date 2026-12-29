package provider

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-testing/helper/resource"
	"github.com/hashicorp/terraform-plugin-testing/knownvalue"
	"github.com/hashicorp/terraform-plugin-testing/plancheck"
	"github.com/hashicorp/terraform-plugin-testing/tfjsonpath"
)

func imageTemplateConfig(fake *fakeAPI, body string) string {
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "test" {
  name = "image-template"
%s
}
`, body)
}

func TestAccWorkspaceTemplate_ImagePlanValidation(t *testing.T) {
	for _, test := range []struct {
		name    string
		image   string
		message string
	}{
		{name: "empty", image: "", message: `leave[[:space:]]+image[[:space:]]+out.*default[[:space:]]+image`},
		{name: "too_long", image: strings.Repeat("a", 1025), message: "1024 characters"},
		{name: "space", image: "registry.example.com/team/a b:1", message: "white space"},
		{name: "unicode_space", image: "registry.example.com/team/a\u00a0b:1", message: "white space"},
		{name: "scheme", image: "https://registry.example.com/team/app:1", message: "://"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{{
					Config:      imageTemplateConfig(fake, fmt.Sprintf("  image = %q", test.image)),
					ExpectError: regexp.MustCompile(test.message),
				}},
			})
			for _, request := range fake.recordedRequests() {
				if request.Method == "POST" && strings.Contains(request.Path, "workspace-templates") {
					t.Fatalf("invalid image sent a POST: %#v", request)
				}
			}
		})
	}
}

func TestAccWorkspaceTemplate_ImageAndPackagesValidation(t *testing.T) {
	fake := newFakeAPI(t, emptyOmitted)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{{
			Config:      imageTemplateConfig(fake, "  image = \"registry.example.com/team/app:1\"\n  devkit_packages = [\"jq\"]"),
			ExpectError: regexp.MustCompile(`(?s)devkit_packages.*Put[[:space:]]+the[[:space:]]+tools[[:space:]]+in[[:space:]]+the[[:space:]]+container[[:space:]]+image`),
		}},
	})
	if fake.templateCount() != 0 {
		t.Fatal("image and packages reached the API")
	}
}

func TestAccWorkspaceTemplate_UnknownImageAndPackagesSkipValidation(t *testing.T) {
	for _, test := range []struct {
		name string
		body string
	}{
		{name: "image", body: `  image = "registry.example.com/team/app:${terraform_data.source.output}"`},
		{name: "packages", body: "  image = \"registry.example.com/team/app:1\"\n  devkit_packages = terraform_data.source.output"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			config := testAccProviderConfig(fake.server.URL) + `
resource "terraform_data" "source" {
  input = [timestamp()]
}
resource "kimchi_workspace_template" "test" {
  name = "unknown-image-values"
` + test.body + `
}
`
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

func TestAccWorkspaceTemplate_ImageCreateAndPlans(t *testing.T) {
	for _, mode := range []emptyMode{emptyOmitted, emptyNull, emptyValue} {
		t.Run(mode.String(), func(t *testing.T) {
			fake := newFakeAPI(t, mode)
			fake.setTemplateImageStatuses(fakeImageReady, nil, "")
			config := imageTemplateConfig(fake, "  image = \""+testTemplateImage+"\"")
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{
					{
						Config: config,
						Check: resource.ComposeTestCheckFunc(
							resource.TestCheckResourceAttr(testResourceAddress, "image", testTemplateImage),
							resource.TestCheckResourceAttr(testResourceAddress, "image_status", "READY"),
							testCheckFakeTemplate(fake, func(*fakeTemplate) error {
								for _, request := range fake.recordedRequests() {
									if request.Method == "GET" && strings.Contains(request.Path, "workspace-templates") {
										return fmt.Errorf("immediately ready create read the template: %#v", request)
									}
								}
								return nil
							}),
						),
					},
					{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
				},
			})
			var posts int
			for _, request := range fake.recordedRequests() {
				if !strings.Contains(request.Path, "workspace-templates") {
					continue
				}
				if request.Method == "POST" {
					posts++
					body := requestJSON(t, request.Body)
					spec := body["spec"].(map[string]any)
					if spec["imageReference"] != testTemplateImage {
						t.Errorf("POST spec = %#v", spec)
					}
				}
			}
			if posts != 1 {
				t.Fatalf("immediately ready create made %d POSTs", posts)
			}
		})
	}
}

func TestAccWorkspaceTemplate_ImageCreatePlanStatus(t *testing.T) {
	for _, test := range []struct {
		name        string
		image       string
		wantUnknown bool
	}{
		{name: "without_image"},
		{name: "with_image", image: "  image = \"" + testTemplateImage + "\"", wantUnknown: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.setTemplateImageStatuses(fakeImageReady, nil, "")
			checks := []plancheck.PlanCheck{plancheck.ExpectKnownValue(testResourceAddress, tfjsonpath.New("image_status"), knownvalue.Null())}
			if test.wantUnknown {
				checks = []plancheck.PlanCheck{plancheck.ExpectUnknownValue(testResourceAddress, tfjsonpath.New("image_status"))}
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{{
					Config:             imageTemplateConfig(fake, test.image),
					PlanOnly:           true,
					ExpectNonEmptyPlan: true,
					ConfigPlanChecks:   resource.ConfigPlanChecks{PostApplyPostRefresh: checks},
				}},
			})
		})
	}
}

func TestAccWorkspaceTemplate_ImageImport(t *testing.T) {
	for _, mode := range []emptyMode{emptyOmitted, emptyNull, emptyValue} {
		for _, withImage := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/image_%t", mode, withImage), func(t *testing.T) {
				fake := newFakeAPI(t, mode)
				template := &fakeTemplate{ID: "00000000-0000-0000-0000-000000000001", Name: "image-template"}
				body := ""
				if withImage {
					template.ImageReference = testTemplateImage
					template.ImageStatus = fakeImageReady
					template.LastReadyImageReference = testTemplateImage
					body = "  image = \"" + testTemplateImage + "\""
				}
				fake.setTemplate(template)
				config := imageTemplateConfig(fake, body)
				resource.Test(t, resource.TestCase{
					ProtoV6ProviderFactories: testAccFastProviderFactories,
					Steps: []resource.TestStep{
						{Config: config, ResourceName: testResourceAddress, ImportState: true, ImportStateId: template.ID, ImportStatePersist: true},
						{Config: config, PlanOnly: true, ExpectNonEmptyPlan: false},
					},
				})
			})
		}
	}
}

func TestAccWorkspaceTemplate_ImageExternalChangeAppearsInPlan(t *testing.T) {
	for _, test := range []struct {
		name              string
		configured        bool
		externalImage     bool
		externalReference string
	}{
		{name: "added", externalImage: true},
		{name: "changed", configured: true, externalImage: true, externalReference: "registry.example.com/team/changed:2"},
		{name: "removed", configured: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.setTemplateImageStatuses(fakeImageReady, nil, "")
			body := ""
			if test.configured {
				body = "  image = \"" + testTemplateImage + "\""
			}
			expectedReference := testTemplateImage
			if test.externalReference != "" {
				expectedReference = test.externalReference
			}
			check := resource.TestCheckNoResourceAttr(testResourceAddress, "image")
			if test.externalImage {
				check = resource.TestCheckResourceAttr(testResourceAddress, "image", expectedReference)
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{
					{Config: imageTemplateConfig(fake, body)},
					{
						PreConfig: func() {
							template := fake.getTemplate("00000000-0000-0000-0000-000000000001")
							if test.externalImage {
								template.ImageReference = expectedReference
								template.ImageStatus = fakeImageReady
								template.LastReadyImageReference = expectedReference
							} else {
								template.ImageReference = ""
								template.ImageStatus = ""
								template.LastReadyImageReference = ""
							}
							fake.setTemplate(template)
						},
						RefreshState:       true,
						PlanOnly:           true,
						ExpectNonEmptyPlan: true,
						Check:              check,
					},
				},
			})
		})
	}
}

func TestAccWorkspaceTemplate_ImageAPIRefusalsAreNotRetried(t *testing.T) {
	for _, test := range []struct {
		name      string
		image     string
		message   string
		registry  bool
		rateLimit bool
	}{
		{name: "missing_tag", image: "registry.example.com/team/app", message: "must include a tag"},
		{name: "latest", image: "registry.example.com/team/app:latest", message: "must not be latest"},
		{name: "registry_disconnected", image: "registry.example.com/team/disconnected:1", message: "registry not connected"},
		{name: "registry_refused", image: "registry.example.com/team/missing:1", message: "image missing", registry: true},
		{name: "image_templates", image: testTemplateImage, message: "too many templates with an image", rateLimit: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			if test.registry || test.name == "registry_disconnected" {
				fake.setTemplateImageRefusal(test.image, test.message, test.registry)
			}
			if test.rateLimit {
				fake.setTemplateWriteError(429, test.message)
			}
			resource.Test(t, resource.TestCase{
				ProtoV6ProviderFactories: testAccFastProviderFactories,
				Steps: []resource.TestStep{{
					Config:      imageTemplateConfig(fake, "  image = \""+test.image+"\""),
					ExpectError: regexp.MustCompile(regexp.QuoteMeta(test.message)),
				}},
			})
			posts := 0
			for _, request := range fake.recordedRequests() {
				if request.Method == "POST" && strings.Contains(request.Path, "workspace-templates") {
					posts++
				}
			}
			if posts != 1 || fake.templateCount() != 0 {
				t.Fatalf("refused create made %d POSTs and saved %d templates", posts, fake.templateCount())
			}
		})
	}
}

func TestAccWorkspaceTemplate_ImageUpdateRateLimitIsNotRetried(t *testing.T) {
	const message = "too many templates with an image"
	fake := newFakeAPI(t, emptyOmitted)
	resource.Test(t, resource.TestCase{
		ProtoV6ProviderFactories: testAccFastProviderFactories,
		Steps: []resource.TestStep{
			{Config: imageTemplateConfig(fake, "")},
			{
				PreConfig: func() {
					fake.setTemplateWriteError(429, message)
					fake.clearRecordedRequests()
				},
				Config:      imageTemplateConfig(fake, "  image = \""+testTemplateImage+"\""),
				ExpectError: regexp.MustCompile(regexp.QuoteMeta(message)),
			},
		},
	})
	patches := 0
	for _, request := range fake.recordedRequests() {
		if request.Method == "PATCH" && strings.Contains(request.Path, "workspace-templates") {
			patches++
		}
	}
	if patches != 1 {
		t.Fatalf("refused update PATCHes = %d, want 1", patches)
	}
}
