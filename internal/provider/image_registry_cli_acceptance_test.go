package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const testImageRegistryAddress = "kimchi_image_registry.test"

type imageRegistryCLI struct {
	*testTerraformCLI
	plan string
}

func newImageRegistryCLI(t *testing.T, config string, extraEnvironment ...string) *imageRegistryCLI {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test disabled")
	}
	dir := t.TempDir()
	cli := &imageRegistryCLI{
		testTerraformCLI: newTestTerraformCLI(t, dir, extraEnvironment...),
		plan:             filepath.Join(dir, "saved.tfplan"),
	}
	requireTerraformAtLeast(t, cli.terraform, 1, 11)
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return cli
}

func (c *imageRegistryCLI) write(config string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, "main.tf"), []byte(config), 0o600); err != nil {
		c.t.Fatal(err)
	}
}

func imageRegistryConfig(fake *fakeAPI, name, host, username, tokenExpression string) string {
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_image_registry" "test" {
  name     = %q
  host     = %q
  username = %q
  token    = %s
}
`, name, host, username, tokenExpression)
}

func imageRegistryCreateConfig(fake *fakeAPI, tokenExpression string) string {
	return imageRegistryConfig(fake, "Company registry", "registry.example.com", "robot", tokenExpression)
}

func decodeImageRegistryRequest(t *testing.T, request fakeRecordedRequest) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(request.Body, &body); err != nil {
		t.Fatalf("decode %s %s: %v", request.Method, request.Path, err)
	}
	return body
}

func imageRegistryTokenTimestamp(t *testing.T, cli *imageRegistryCLI) string {
	t.Helper()
	state := cli.mustRun("state", "show", testImageRegistryAddress)
	match := regexp.MustCompile(`token_updated_at\s*=\s*"([^"]+)"`).FindStringSubmatch(state)
	if len(match) != 2 {
		t.Fatalf("state has no token_updated_at:\n%s", state)
	}
	return match[1]
}

func requireImageRegistryPatch(t *testing.T, requests []fakeRecordedRequest, want map[string]any) {
	t.Helper()
	patches := imageRegistryRequests(requests, http.MethodPatch)
	if len(patches) != 1 {
		t.Fatalf("PATCH requests = %#v", patches)
	}
	if got := decodeImageRegistryRequest(t, patches[0]); !reflect.DeepEqual(got, want) {
		t.Fatalf("PATCH body = %#v, want %#v", got, want)
	}
}

func TestAccImageRegistryCLI_CreatePrecisionAndOutsideChange(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	created := fake.getImageRegistry(testImageRegistryID)
	if created == nil || created.UpdateTime != testImageRegistryStoredUpdateTime {
		t.Fatalf("stored create updateTime = %#v", created)
	}

	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, "No changes.") || strings.Contains(plan, imageRegistryChangedElsewhereSummary) {
		t.Fatalf("create precision caused a diff or warning:\n%s", plan)
	}

	fake.changeImageRegistryOutside(testImageRegistryID, "", "", "changed-elsewhere")
	changed := fake.getImageRegistry(testImageRegistryID)
	if changed.UpdateTime != "2026-01-02T03:04:06.123457Z" {
		t.Fatalf("outside updateTime = %q", changed.UpdateTime)
	}
	plan = cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, imageRegistryChangedElsewhereSummary) {
		t.Fatalf("one-second outside change was not detected:\n%s", plan)
	}
}

func TestAccImageRegistryCLI_TokenFingerprintAndUpdates(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"one"`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	created := fake.getImageRegistry(testImageRegistryID)
	if created == nil || created.Name != "Company registry" || created.Host != "registry.example.com" || created.Username != "robot" || created.Token != "one" || created.Type != kimchiapi.TYPEGENERICOCI {
		t.Fatalf("created registry = %#v", created)
	}
	posts := imageRegistryRequests(fake.recordedRequests(), http.MethodPost)
	if len(posts) != 1 {
		t.Fatalf("create requests = %#v", posts)
	}
	wantCreate := map[string]any{"name": "Company registry", "host": "registry.example.com", "username": "robot", "token": "one", "type": "TYPE_GENERIC_OCI"}
	if got := decodeImageRegistryRequest(t, posts[0]); !reflect.DeepEqual(got, wantCreate) {
		t.Fatalf("create body = %#v", got)
	}
	if cli.mustRun("state", "show", testImageRegistryAddress) == "" || imageRegistryTokenTimestamp(t, cli) == "" {
		t.Fatal("create did not save id and token timestamp")
	}

	fake.clearRecordedRequests()
	if output := cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("same token caused an update:\n%s", output)
	}
	if got := len(imageRegistryRequests(fake.recordedRequests(), http.MethodPatch)); got != 0 {
		t.Fatalf("same token sent %d PATCH requests", got)
	}

	cli.write(imageRegistryCreateConfig(fake, `"two"`))
	plan := cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
	if !strings.Contains(plan, "token_updated_at") || !strings.Contains(plan, "known after apply") {
		t.Fatalf("new token did not make its timestamp unknown:\n%s", plan)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
	requireImageRegistryPatch(t, fake.recordedRequests(), map[string]any{"name": "Company registry", "username": "robot", "token": "two"})
	if got := fake.getImageRegistry(testImageRegistryID).Token; got != "two" {
		t.Fatalf("token after update = %q", got)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("token update did not settle:\n%s", output)
	}
}

func TestAccImageRegistryCLI_UnknownTokenPlansAndApplies(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(tokenValue string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "source" {
  name        = "source"
  description = %q
}
resource "kimchi_image_registry" "test" {
  name     = "Company registry"
  host     = "registry.example.com"
  username = "robot"
  token    = kimchi_workspace_template.source.description
}
`, tokenValue)
	}
	cli := newImageRegistryCLI(t, config("first-token"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(config("second-token"))
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, "token_updated_at") || !strings.Contains(plan, "known after apply") {
		t.Fatalf("unknown token did not plan a registry update:\n%s", plan)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := fake.getImageRegistry(testImageRegistryID).Token; got != "second-token" {
		t.Fatalf("resolved token = %q", got)
	}
	requireImageRegistryPatch(t, fake.recordedRequests(), map[string]any{"name": "Company registry", "username": "robot", "token": "second-token"})
}

func TestAccImageRegistryCLI_UnknownTokenResolvingToSameValueSkipsUpdate(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(trigger, tokenExpression string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "terraform_data" "token" {
  input            = "same-token"
  triggers_replace = [%q]
}
resource "kimchi_image_registry" "test" {
  name     = "Company registry"
  host     = "registry.example.com"
  username = "robot"
  token    = %s
}
`, trigger, tokenExpression)
	}
	tokenExpression := "terraform_data.token.output"
	cli := newImageRegistryCLI(t, config("before", tokenExpression))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	before := imageRegistryTokenTimestamp(t, cli)

	cli.write(config("after", tokenExpression))
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, "token_updated_at") || !strings.Contains(plan, "known after apply") {
		t.Fatalf("same-value unknown token did not plan a registry update:\n%s", plan)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := imageRegistryRequests(fake.recordedRequests(), http.MethodPatch); len(got) != 0 {
		t.Fatalf("same-value unknown token sent PATCH requests: %#v", got)
	}
	if after := imageRegistryTokenTimestamp(t, cli); after != before {
		t.Fatalf("same-value unknown token changed timestamp from %s to %s", before, after)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("same-value unknown token did not settle:\n%s", output)
	}
}

func TestAccImageRegistryCLI_HostAliasesAndReplacement(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setTemplateImagesAlwaysReady(true)
	config := func(host string) string {
		return imageRegistryConfig(fake, "Company registry", host, "robot", `"token"`) + `
resource "kimchi_workspace_template" "image" {
  name        = "registry-image"
  description = "Uses the registry host"
  image       = "${kimchi_image_registry.test.host}/team/app:1.2"
}
`
	}
	cli := newImageRegistryCLI(t, config("docker.io"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := fake.getImageRegistry(testImageRegistryID).Host; got != "index.docker.io" {
		t.Fatalf("stored host = %q", got)
	}
	state := cli.mustRun("state", "show", testImageRegistryAddress)
	if !strings.Contains(strings.Join(strings.Fields(state), " "), `host = "docker.io"`) {
		t.Fatalf("state lost configured Docker spelling:\n%s", state)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("read changed the Docker spelling:\n%s", output)
	}

	cli.write(config("index.docker.io"))
	fake.clearRecordedRequests()
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, "No changes.") {
		t.Fatalf("Docker spelling alias changed the registry or template image:\n%s", plan)
	}
	for _, method := range []string{http.MethodPost, http.MethodPatch, http.MethodDelete} {
		if got := imageRegistryRequests(fake.recordedRequests(), method); len(got) != 0 {
			t.Fatalf("Docker spelling plan sent %s: %#v", method, got)
		}
	}
	if state := cli.mustRun("state", "show", testImageRegistryAddress); !strings.Contains(strings.Join(strings.Fields(state), " "), `host = "docker.io"`) {
		t.Fatalf("state did not keep its Docker spelling:\n%s", state)
	}

	cli.write(config("other.example.com"))
	output := cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if !strings.Contains(output, "forces replacement") {
		t.Fatalf("different host did not replace the registry:\n%s", output)
	}
	if fake.getImageRegistry(testImageRegistryID) != nil || fake.getImageRegistry("50000000-0000-0000-0000-000000000002") == nil {
		t.Fatal("host change did not replace the remote registry")
	}
}

func TestAccImageRegistryCLI_UnknownHostForcesReplacement(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(host string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "terraform_data" "host" {
  input = %q
}
resource "kimchi_image_registry" "test" {
  name     = "Company registry"
  host     = terraform_data.host.output
  username = "robot"
  token    = "token"
}
`, host)
	}
	cli := newImageRegistryCLI(t, config("registry.example.com"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	cli.write(config("other.example.com"))
	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, "known after apply") || !strings.Contains(plan, "forces replacement") {
		t.Fatalf("unknown host did not force replacement:\n%s", plan)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	replaced := fake.getImageRegistry("50000000-0000-0000-0000-000000000002")
	if fake.getImageRegistry(testImageRegistryID) != nil || replaced == nil || replaced.Host != "other.example.com" {
		t.Fatalf("unknown host did not replace the remote registry: before %#v, after %#v", fake.getImageRegistry(testImageRegistryID), replaced)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("unknown host replacement did not settle:\n%s", output)
	}
}

func TestAccImageRegistryCLI_NameOnlyAndUsernameUpdates(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"stable"`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	createdTimestamp := imageRegistryTokenTimestamp(t, cli)

	cli.write(imageRegistryConfig(fake, "Renamed registry", "registry.example.com", "robot", `"stable"`))
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requireImageRegistryPatch(t, fake.recordedRequests(), map[string]any{"name": "Renamed registry"})
	if got := imageRegistryTokenTimestamp(t, cli); got != createdTimestamp {
		t.Fatalf("name-only PATCH changed token timestamp from %s to %s", createdTimestamp, got)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("name update did not settle:\n%s", output)
	}

	cli.write(imageRegistryConfig(fake, "Renamed registry", "registry.example.com", "robot-two", `"stable"`))
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requireImageRegistryPatch(t, fake.recordedRequests(), map[string]any{"name": "Renamed registry", "username": "robot-two", "token": "stable"})
	if got := imageRegistryTokenTimestamp(t, cli); got == createdTimestamp {
		t.Fatal("username update did not record that the token was sent")
	}
}

func TestAccImageRegistryCLI_ChangedElsewhereWarnsAndSettles(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.changeImageRegistryOutside(testImageRegistryID, "", "", "changed-elsewhere")

	plan := cli.mustRun("plan", "-no-color", "-input=false")
	normalized := strings.Join(strings.Fields(plan), " ")
	for _, text := range []string{"Registry was changed outside Terraform", "Terraform cannot see whether the token changed", "sends the configured token again", "known after apply"} {
		if !strings.Contains(normalized, text) {
			t.Errorf("plan lacks %q:\n%s", text, plan)
		}
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requireImageRegistryPatch(t, fake.recordedRequests(), map[string]any{"name": "Company registry", "username": "robot", "token": "configured"})
	if got := fake.getImageRegistry(testImageRegistryID).Token; got != "configured" {
		t.Fatalf("corrective token = %q", got)
	}
	quiet := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(quiet, "No changes.") || strings.Contains(quiet, "Registry was changed outside Terraform") {
		t.Fatalf("registry did not settle quietly:\n%s", quiet)
	}
}

func TestAccImageRegistryCLI_FailedStatusWarnsWithoutDiff(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	before := fake.getImageRegistry(testImageRegistryID).UpdateTime
	fake.failImageRegistryLoginCheck(testImageRegistryID, "The registry rejected the credentials.")

	output := cli.mustRun("plan", "-no-color", "-input=false")
	for _, text := range []string{"The registry login does not work", "The registry rejected the credentials.", "Check the username, set a new token and run Terraform again.", "No changes."} {
		if !strings.Contains(output, text) {
			t.Errorf("plan lacks %q:\n%s", text, output)
		}
	}
	if got := fake.getImageRegistry(testImageRegistryID).UpdateTime; got != before {
		t.Fatalf("independent login check changed updateTime from %s to %s", before, got)
	}
	state := cli.mustRun("state", "show", testImageRegistryAddress)
	if strings.Contains(state, "status") || strings.Contains(state, "error_message") {
		t.Fatalf("registry status leaked into state:\n%s", state)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := len(imageRegistryRequests(fake.recordedRequests(), http.MethodPatch)); got != 0 {
		t.Fatalf("status-only change sent %d PATCH requests", got)
	}
}

func TestAccImageRegistryCLI_ImportSendsToken(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setImageRegistry(&fakeImageRegistry{
		ID: testImageRegistryID, OrganizationID: "org1", Name: "Company registry", Host: "index.docker.io", Type: kimchiapi.TYPEGENERICOCI,
		Username: "robot", Token: "outside", Status: kimchiapi.ImageRegistryStatusSTATUSOK,
		CreateTime: "2026-01-02T03:04:05Z", UpdateTime: "2026-01-02T03:04:05Z",
	})
	cli := newImageRegistryCLI(t, imageRegistryConfig(fake, "Company registry", "docker.io", "robot", `"configured-after-import"`))
	cli.mustRun("import", "-no-color", "-input=false", testImageRegistryAddress, testImageRegistryID)
	if state := cli.mustRun("state", "show", testImageRegistryAddress); !strings.Contains(strings.Join(strings.Fields(state), " "), `host = "index.docker.io"`) {
		t.Fatalf("import did not store API host:\n%s", state)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); strings.Contains(output, "No changes.") {
		t.Fatalf("first plan after import was empty:\n%s", output)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requireImageRegistryPatch(t, fake.recordedRequests(), map[string]any{"name": "Company registry", "username": "robot", "token": "configured-after-import"})
	if got := fake.getImageRegistry(testImageRegistryID).Token; got != "configured-after-import" {
		t.Fatalf("post-import token = %q", got)
	}
	if state := cli.mustRun("state", "show", testImageRegistryAddress); !strings.Contains(strings.Join(strings.Fields(state), " "), `host = "index.docker.io"`) {
		t.Fatalf("post-import update changed the API host spelling:\n%s", state)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("post-import update did not settle:\n%s", output)
	}
}

func TestAccImageRegistryCLI_DeletedElsewhereIsRecreated(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.deleteImageRegistry(testImageRegistryID)
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "will be created") {
		t.Fatalf("deleted registry was not planned for creation:\n%s", output)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if fake.getImageRegistry("50000000-0000-0000-0000-000000000002") == nil {
		t.Fatal("deleted registry was not recreated")
	}
}

func TestAccImageRegistryCLI_Delete404AndUnclearAnswer(t *testing.T) {
	t.Parallel()
	t.Run("already absent", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		fake.deleteImageRegistry(testImageRegistryID)
		cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
	})

	for _, test := range []struct {
		name      string
		prepare   func(*fakeAPI)
		confirmed bool
	}{
		{name: "deleted", prepare: func(fake *fakeAPI) { fake.setImageRegistryDeleteDrops(1) }, confirmed: true},
		{name: "still exists", prepare: func(fake *fakeAPI) { fake.setImageRegistryDeleteErrors(503) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
			test.prepare(fake)
			fake.clearRecordedRequests()

			output, err := cli.run(context.Background(), "destroy", "-auto-approve", "-no-color", "-input=false")
			if test.confirmed && err != nil {
				t.Fatalf("confirmed deletion failed: %v\n%s", err, output)
			}
			normalized := strings.Join(strings.Fields(output), " ")
			if !test.confirmed && (err == nil || !strings.Contains(normalized, "Registry deletion was not confirmed") || !strings.Contains(normalized, "Only one delete request was sent")) {
				t.Fatalf("unconfirmed deletion result: %v\n%s", err, output)
			}
			requests := fake.recordedRequests()
			if got := len(imageRegistryRequests(requests, http.MethodDelete)); got != 1 {
				t.Fatalf("DELETE count = %d, want 1", got)
			}
			confirmationGets := 0
			seenDelete := false
			for _, request := range requests {
				if !strings.Contains(request.Path, "/image-registries/") {
					continue
				}
				if request.Method == http.MethodDelete {
					seenDelete = true
				} else if request.Method == "GET" && seenDelete {
					confirmationGets++
				}
			}
			if confirmationGets != 1 {
				t.Fatalf("confirmation GET count = %d, want 1", confirmationGets)
			}
		})
	}
}

func TestAccImageRegistryCLI_UnclearWritesAreNotRepeated(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		prepare func(*fakeAPI)
	}{
		{name: "server error", prepare: func(fake *fakeAPI) { fake.setImageRegistryCreateErrors(500) }},
		{name: "dropped connection", prepare: func(fake *fakeAPI) { fake.setImageRegistryCreateDrops(1) }},
		{name: "missing id", prepare: func(fake *fakeAPI) { fake.setImageRegistryCreateResponse("missing_id") }},
	} {
		t.Run("create "+test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			test.prepare(fake)
			cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
			output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
			normalized := strings.Join(strings.Fields(output), " ")
			if err == nil || !strings.Contains(normalized, "Registry may have been created") || !strings.Contains(normalized, "Look in the Kimchi console before applying again") || !strings.Contains(normalized, "did not send the create request again") {
				t.Fatalf("unclear create result: %v\n%s", err, output)
			}
			if got := len(imageRegistryRequests(fake.recordedRequests(), http.MethodPost)); got != 1 {
				t.Fatalf("create was sent %d times", got)
			}
		})
	}

	for _, test := range []struct {
		name    string
		prepare func(*fakeAPI)
	}{
		{name: "server error", prepare: func(fake *fakeAPI) { fake.setImageRegistryUpdateErrors(500) }},
		{name: "dropped connection", prepare: func(fake *fakeAPI) { fake.setImageRegistryUpdateDrops(1) }},
	} {
		t.Run("update "+test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
			cli.write(imageRegistryCreateConfig(fake, `"new-token"`))
			test.prepare(fake)
			fake.clearRecordedRequests()
			output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
			if err == nil || !strings.Contains(output, "Registry change may have been applied") || !strings.Contains(output, "Running Terraform again checks first") {
				t.Fatalf("unclear update result: %v\n%s", err, output)
			}
			if got := len(imageRegistryRequests(fake.recordedRequests(), http.MethodPatch)); got != 1 {
				t.Fatalf("update was sent %d times", got)
			}
		})
	}
}

func TestAccImageRegistryCLI_APIErrors(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		status int
		want   []string
	}{
		{name: "forbidden", status: 403, want: []string{"Only an organization owner can connect, change or remove a registry.", "lower role or to another organization"}},
		{name: "rate limited", status: 429, want: []string{"Too many registry requests", "Too many calls at the moment"}},
		{name: "server conflict", status: 409, want: []string{"A registry with this host or this name is already connected", "terraform import kimchi_image_registry.<name> <id>"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.setImageRegistryCreateErrors(test.status)
			cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
			output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
			if err == nil {
				t.Fatalf("apply unexpectedly succeeded:\n%s", output)
			}
			normalized := strings.Join(strings.Fields(output), " ")
			for _, text := range test.want {
				if !strings.Contains(normalized, text) {
					t.Errorf("error lacks %q:\n%s", text, output)
				}
			}
		})
	}

	t.Run("credentials refused", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.setImageRegistryRejectCredentials(true)
		cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
		output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
		if err == nil || !strings.Contains(output, "The registry rejected the credentials") || strings.Contains(output, "IMAGE_ERROR_CODE_CREDENTIALS_REJECTED") {
			t.Fatalf("credential error: %v\n%s", err, output)
		}
		if fake.getImageRegistry(testImageRegistryID) != nil {
			t.Fatal("refused create saved a registry")
		}
	})

	t.Run("forbidden read", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		fake.setImageRegistryForbidRead(true)
		output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
		normalized := strings.Join(strings.Fields(output), " ")
		if err == nil || !strings.Contains(normalized, imageRegistryForbiddenDetail) || strings.Contains(output, "<html>") {
			t.Fatalf("forbidden read: %v\n%s", err, output)
		}
	})

	t.Run("update conflict", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		cli.write(imageRegistryConfig(fake, "Taken name", "registry.example.com", "robot", `"configured"`))
		fake.setImageRegistryUpdateErrors(409)
		output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
		if err == nil || !strings.Contains(output, "The name may be taken by another registry") || !strings.Contains(output, "Run Terraform again") {
			t.Fatalf("update conflict: %v\n%s", err, output)
		}
	})
}

func TestAccImageRegistryCLI_PlanValidation(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		config func(*fakeAPI) string
		want   string
	}{
		{name: "uppercase host", config: func(fake *fakeAPI) string {
			return imageRegistryConfig(fake, "Company registry", "REGISTRY.example.com", "robot", `"token"`)
		}, want: "write the host in lower case"},
		{name: "host scheme", config: func(fake *fakeAPI) string {
			return imageRegistryConfig(fake, "Company registry", "https://registry.example.com", "robot", `"token"`)
		}, want: "remove the scheme"},
		{name: "blank token", config: func(fake *fakeAPI) string { return imageRegistryCreateConfig(fake, `" "`) }, want: "must not be blank"},
		{name: "untrimmed username", config: func(fake *fakeAPI) string {
			return imageRegistryConfig(fake, "Company registry", "registry.example.com", " robot", `"token"`)
		}, want: "start or end"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newImageRegistryCLI(t, test.config(fake))
			output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
			if err == nil || !strings.Contains(output, test.want) {
				t.Fatalf("validation result: %v\n%s", err, output)
			}
			if got := len(imageRegistryRequests(fake.recordedRequests(), http.MethodPost)); got != 0 {
				t.Fatalf("invalid configuration sent %d creates", got)
			}
		})
	}
}

func TestAccImageRegistryCLI_TokenNeverLeaks(t *testing.T) {
	t.Parallel()
	const recognizable = "registry-token-7f3a9c52-recognizable"
	for _, refused := range []bool{false, true} {
		t.Run(map[bool]string{false: "created", true: "refused"}[refused], func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			if refused {
				fake.setImageRegistryCreateErrors(400)
				fake.setImageRegistryCreateErrorEcho(true)
			}
			dir := t.TempDir()
			logPath := filepath.Join(dir, "terraform-trace.log")
			config := testAccProviderConfig(fake.server.URL) + `
variable "recognizable_token" {
  type      = string
  ephemeral = true
}
resource "kimchi_image_registry" "test" {
  name     = "Company registry"
  host     = "registry.example.com"
  username = "robot"
  token    = var.recognizable_token
}
`
			cli := newImageRegistryCLI(t, config, "TF_LOG=TRACE", "TF_LOG_PATH="+logPath, "TF_VAR_recognizable_token="+recognizable)
			outputs := []string{
				cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan),
				cli.mustRun("show", "-json", cli.plan),
			}
			applyOutput, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
			outputs = append(outputs, applyOutput)
			if refused && err == nil || !refused && err != nil {
				t.Fatalf("apply error = %v, output:\n%s", err, applyOutput)
			}

			files := []string{cli.plan, logPath}
			statePath := filepath.Join(cli.dir, "terraform.tfstate")
			if _, statErr := os.Stat(statePath); statErr == nil {
				files = append(files, statePath)
			}
			for _, output := range outputs {
				if strings.Contains(output, recognizable) {
					t.Fatalf("token appeared in command output:\n%s", output)
				}
			}
			for _, name := range files {
				contents, readErr := os.ReadFile(name)
				if readErr != nil {
					t.Fatal(readErr)
				}
				if strings.Contains(string(contents), recognizable) {
					t.Fatalf("token appeared in %s", name)
				}
			}
			if refused && (!strings.Contains(applyOutput, secretWithheldValueDetail) || strings.Contains(applyOutput, "IMAGE_ERROR_CODE_CREDENTIALS_REJECTED")) {
				t.Fatalf("refusal was not safely explained:\n%s", applyOutput)
			}
		})
	}
}

func TestAccImageRegistryCLI_TrailingTokenLineBreakIsTrimmedAndStable(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"token\n"`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := fake.getImageRegistry(testImageRegistryID).Token; got != "token" {
		t.Fatalf("stored token = %q", got)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("trailing line break caused a persistent diff:\n%s", output)
	}
}

func TestAccImageRegistryCLI_TrimmedTokenDoesNotLeakFromAPIError(t *testing.T) {
	t.Parallel()
	const trimmed = "trimmed-registry-token"
	fake := newFakeAPI(t, emptyOmitted)
	fake.setImageRegistryCreateErrors(400)
	fake.setImageRegistryCreateErrorEcho(true)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"  trimmed-registry-token \n"`))
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil {
		t.Fatalf("apply unexpectedly succeeded:\n%s", output)
	}
	if strings.Contains(output, trimmed) {
		t.Fatalf("trimmed token appeared in command output:\n%s", output)
	}
	posts := imageRegistryRequests(fake.recordedRequests(), http.MethodPost)
	if len(posts) != 1 {
		t.Fatalf("create requests = %#v", posts)
	}
	if got := decodeImageRegistryRequest(t, posts[0])["token"]; got != trimmed {
		t.Fatalf("request token = %#v, want %q", got, trimmed)
	}
}

func TestAccImageRegistryCLI_TokenWhitespaceChangesDoNotPlan(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"abc"`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(imageRegistryCreateConfig(fake, `"abc\n"`))
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("white-space-only token change caused a diff:\n%s", output)
	}
}

func TestAccImageRegistryCLI_UpdateResponseWithoutIDKeepsStateID(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(imageRegistryCreateConfig(fake, `"updated"`))
	fake.setImageRegistryUpdateResponse("missing_id")
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	state := cli.mustRun("state", "show", testImageRegistryAddress)
	if !strings.Contains(strings.Join(strings.Fields(state), " "), `id = "`+testImageRegistryID+`"`) {
		t.Fatalf("missing-id update did not keep the state id:\n%s", state)
	}
	if got := len(imageRegistryRequests(fake.recordedRequests(), http.MethodPatch)); got != 1 {
		t.Fatalf("missing-id update was sent %d times", got)
	}
}

func TestAccImageRegistryCLI_UpdateCredentialRefusalDoesNotSave(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	before := *fake.getImageRegistry(testImageRegistryID)
	cli.write(imageRegistryConfig(fake, "Name must not save", "registry.example.com", "other-user", `"new-token"`))
	fake.setImageRegistryRejectCredentials(true)
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil || !strings.Contains(output, "The registry rejected the credentials") {
		t.Fatalf("update refusal: %v\n%s", err, output)
	}
	after := fake.getImageRegistry(testImageRegistryID)
	if after.Name != before.Name || after.Username != before.Username || after.Token != before.Token || after.UpdateTime != before.UpdateTime {
		t.Fatalf("failed login changed registry: before %#v, after %#v", before, *after)
	}
}

func TestAccImageRegistryCLI_CustomImagesDisabled(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	fake.setImageRegistryDisableCustomImages(true)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil || !strings.Contains(output, "custom images are not enabled for this organization") {
		t.Fatalf("disabled organization error: %v\n%s", err, output)
	}
}

func TestAccImageRegistryCLI_ImportsValidateID(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"configured"`))
	output, err := cli.run(context.Background(), "import", "-no-color", "-input=false", testImageRegistryAddress, "bad/id")
	if err == nil || !strings.Contains(output, "Invalid import ID") {
		t.Fatalf("invalid import result: %v\n%s", err, output)
	}
}

func TestAccImageRegistryCLI_TokenUpdatedAtAdvancesOnSameTokenFullUpdate(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newImageRegistryCLI(t, imageRegistryCreateConfig(fake, `"same"`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	before := imageRegistryTokenTimestamp(t, cli)
	// A new username exercises a full update without changing the configured token.
	cli.write(imageRegistryConfig(fake, "Company registry", "registry.example.com", "other", `"same"`))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	after := imageRegistryTokenTimestamp(t, cli)
	if before == after {
		t.Fatalf("same-token full update kept timestamp %s", before)
	}
	parsed, err := time.Parse(time.RFC3339Nano, after)
	if err != nil || parsed.IsZero() {
		t.Fatalf("token timestamp = %q, %v", after, err)
	}
}
