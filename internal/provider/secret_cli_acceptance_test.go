package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

const testSecretAddress = "kimchi_secret.test"

type secretCLI struct {
	*testTerraformCLI
	plan string
}

func newSecretCLI(t *testing.T, config string, extraEnvironment ...string) *secretCLI {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test disabled")
	}
	dir := t.TempDir()
	cli := &secretCLI{
		testTerraformCLI: newTestTerraformCLI(t, dir, extraEnvironment...),
		plan:             filepath.Join(dir, "saved.tfplan"),
	}
	requireTerraformAtLeast(t, cli.terraform, 1, 11)
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return cli
}

func (c *secretCLI) write(config string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, "main.tf"), []byte(config), 0o600); err != nil {
		c.t.Fatal(err)
	}
}

func secretConfig(fake *fakeAPI, valueExpression, availableTo, injection string) string {
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_secret" "test" {
  name         = "test secret"
  host         = "api.example.com"
  value        = %s
  available_to = %q
%s
}
`, valueExpression, availableTo, injection)
}

func secretEphemeralConfig(fake *fakeAPI, name, availableTo string) string {
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
variable "token" {
  type      = string
  ephemeral = true
}
resource "kimchi_secret" "test" {
  name            = %q
  host            = "api.example.com"
  value           = var.token
  available_to    = %q
  query_parameter = { name = "access_token" }
}
`, name, availableTo)
}

func secretHeaderInjection(format string) string {
	if format == "" {
		return `  header = { name = "Authorization" }`
	}
	return fmt.Sprintf(`  header = { name = "Authorization", format = %q }`, format)
}

func secretBasicInjection() string {
	return `  basic_auth = { username = "robot" }`
}

func secretQueryInjection() string {
	return `  query_parameter = { name = "access_token" }`
}

func TestAccSecretCLI_CreateAndEmptyPlan(t *testing.T) {
	t.Parallel()
	for _, scope := range []string{"organization", "me"} {
		for name, injection := range map[string]string{
			"header_default": secretHeaderInjection(""),
			"header_format":  secretHeaderInjection("Token {}"),
			"basic_auth":     secretBasicInjection(),
			"query":          secretQueryInjection(),
		} {
			t.Run(scope+"/"+name, func(t *testing.T) {
				t.Parallel()
				fake := newFakeAPI(t, emptyOmitted)
				cli := newSecretCLI(t, secretConfig(fake, `"first-value"`, scope, injection))
				cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
				secret := fake.getSecret(testSecretID)
				if secret == nil || secret.Value != "first-value" {
					t.Fatalf("created secret = %#v", secret)
				}
				if name == "header_default" && (secret.Injection.Header.Pattern == nil || *secret.Injection.Header.Pattern != defaultSecretHeaderFormat) {
					t.Fatalf("default header format = %#v", secret.Injection.Header)
				}
				if scope == "organization" && (len(secret.Mappings) != 1 || secret.Mappings[0].ScopeId != "org1") {
					t.Fatalf("organization mappings = %#v", secret.Mappings)
				}
				if scope == "me" && (len(secret.Mappings) != 1 || secret.Mappings[0].ScopeId != secret.CreatorID) {
					t.Fatalf("user mappings = %#v", secret.Mappings)
				}
				posts := secretRequests(fake.recordedRequests(), "POST")
				if len(posts) != 1 {
					t.Fatalf("create POSTs = %d, requests = %#v", len(posts), fake.recordedRequests())
				}
				state := cli.mustRun("state", "show", testSecretAddress)
				if strings.Contains(state, "first-value") || !strings.Contains(state, "value_updated_at") {
					t.Fatalf("state exposes a value or lacks its timestamp:\n%s", state)
				}
				fake.clearRecordedRequests()
				output := cli.mustRun("plan", "-no-color", "-input=false")
				if !strings.Contains(output, "No changes.") {
					t.Fatalf("non-empty plan after create:\n%s", output)
				}
				if len(secretRequests(fake.recordedRequests(), "PUT")) != 0 {
					t.Fatal("empty plan sent a secret update")
				}
			})
		}
	}
}

func TestAccSecretCLI_UpdatesFieldsInPlaceWithSafeScopeOrder(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name          string
		initialScope  string
		desiredScope  string
		initialInject string
		desiredInject string
		mappingsFirst bool
	}{
		{name: "narrowing", initialScope: "organization", desiredScope: "me", initialInject: secretHeaderInjection(""), desiredInject: secretBasicInjection(), mappingsFirst: true},
		{name: "widening", initialScope: "me", desiredScope: "organization", initialInject: secretBasicInjection(), desiredInject: secretQueryInjection()},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			config := func(scope, injection string) string {
				return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_secret" "test" {
  name         = %q
  host         = %q
  value        = "unchanged-value"
  available_to = %q
%s
}
`, map[bool]string{true: "test secret", false: "renamed secret"}[scope == test.initialScope], map[bool]string{true: "api.example.com", false: "other.example.com"}[scope == test.initialScope], scope, injection)
			}
			cli := newSecretCLI(t, config(test.initialScope, test.initialInject))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
			cli.write(config(test.desiredScope, test.desiredInject))
			fake.clearRecordedRequests()
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

			updated := fake.getSecret(testSecretID)
			if updated == nil || updated.Name != "renamed secret" || updated.HostPattern != "other.example.com" || updated.Value != "unchanged-value" {
				t.Fatalf("updated secret = %#v", updated)
			}
			if fake.getSecret("30000000-0000-0000-0000-000000000002") != nil {
				t.Fatal("an in-place update created a second secret")
			}
			requests := secretRequests(fake.recordedRequests(), "PUT")
			if len(requests) != 2 {
				t.Fatalf("PUT requests = %#v", requests)
			}
			mappingIndex, mainIndex := 0, 1
			if !test.mappingsFirst {
				mappingIndex, mainIndex = 1, 0
			}
			if !strings.HasSuffix(requests[mappingIndex].Path, "/mappings") || strings.HasSuffix(requests[mainIndex].Path, "/mappings") {
				t.Fatalf("unsafe request order: %#v", requests)
			}
			var mappingBody map[string]any
			decodeSecretRequest(t, requests[mappingIndex], &mappingBody)
			wantMapping := map[string]any{
				"organizationId": "org1", "id": testSecretID,
				"mappings": []any{map[string]any{"scopeType": map[bool]string{true: "SCOPE_TYPE_USER", false: "SCOPE_TYPE_ORGANIZATION"}[test.mappingsFirst], "scopeId": map[bool]string{true: updated.CreatorID, false: "org1"}[test.mappingsFirst]}},
			}
			if !reflect.DeepEqual(mappingBody, wantMapping) {
				t.Fatalf("mapping body = %#v, want %#v", mappingBody, wantMapping)
			}
			var mainBody map[string]any
			decodeSecretRequest(t, requests[mainIndex], &mainBody)
			wantMain := map[string]any{
				"name": "renamed secret", "hostPattern": "other.example.com", "value": "unchanged-value",
				"injection": desiredInjectionJSON(t, test.desiredInject),
			}
			if !reflect.DeepEqual(mainBody, wantMain) {
				t.Fatalf("main body = %#v, want %#v", mainBody, wantMain)
			}
			if next := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(next, "No changes.") {
				t.Fatalf("field update did not settle:\n%s", next)
			}
		})
	}
}

func TestAccSecretCLI_ValueUpdatesAndSameValueSendsNothing(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newSecretCLI(t, secretConfig(fake, `"one"`, "me", secretHeaderInjection("")))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	fake.clearRecordedRequests()
	if output := cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("same value caused an update:\n%s", output)
	}
	if got := len(secretRequests(fake.recordedRequests(), "PUT")); got != 0 {
		t.Fatalf("same value sent %d PUT requests", got)
	}

	cli.write(secretConfig(fake, `"two"`, "me", secretHeaderInjection("")))
	before := fake.getSecret(testSecretID).UpdateTime
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requests := secretRequests(fake.recordedRequests(), "PUT")
	if len(requests) != 1 {
		t.Fatalf("value update requests = %#v", requests)
	}
	var body map[string]any
	decodeSecretRequest(t, requests[0], &body)
	if body["value"] != "two" {
		t.Fatalf("update body = %#v", body)
	}
	secret := fake.getSecret(testSecretID)
	if secret.Value != "two" || secret.UpdateTime == before {
		t.Fatalf("server did not store the new value and timestamp: %#v", secret)
	}
}

func TestAccSecretCLI_ValueFromAnotherResource(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(templateName, description string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_template" "source" {
  name        = %q
  description = %q
}
resource "kimchi_secret" "test" {
  name         = "test secret"
  host         = "api.example.com"
  value        = kimchi_workspace_template.source.description
  available_to = "me"
  basic_auth   = { username = "robot" }
}
`, templateName, description)
	}
	cli := newSecretCLI(t, config("source", "initial-unknown"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := fake.getSecret(testSecretID).Value; got != "initial-unknown" {
		t.Fatalf("initial referenced value = %q", got)
	}

	cli.write(config("source", "changed-later"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := fake.getSecret(testSecretID).Value; got != "changed-later" {
		t.Fatalf("changed referenced value = %q", got)
	}

	cli.write(config("replacement-with-same-value", "changed-later"))
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := len(secretRequests(fake.recordedRequests(), "PUT")); got != 0 {
		t.Fatalf("an unknown value that resolved to the same value caused %d PUTs", got)
	}
}

func TestAccSecretCLI_EphemeralValue(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := testAccProviderConfig(fake.server.URL) + `
variable "token" {
  type      = string
  ephemeral = true
  default   = "ephemeral-value"
}
resource "kimchi_secret" "test" {
  name         = "test secret"
  host         = "api.example.com"
  value        = var.token
  available_to = "me"
  query_parameter = { name = "access_token" }
}
`
	cli := newSecretCLI(t, config)
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := fake.getSecret(testSecretID).Value; got != "ephemeral-value" {
		t.Fatalf("ephemeral value = %q", got)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("ephemeral value caused a persistent diff:\n%s", output)
	}
}

func TestAccSecretCLI_ValueChangesBetweenSavedPlanAndApply(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name         string
		plannedName  string
		plannedScope string
		plannedValue string
	}{
		{name: "rename", plannedName: "renamed secret", plannedScope: "me", plannedValue: "initial-value"},
		{name: "scope", plannedName: "test secret", plannedScope: "organization", plannedValue: "initial-value"},
		{name: "value_in_plan", plannedName: "test secret", plannedScope: "me", plannedValue: "planned-value"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeAPI(t, emptyOmitted)
			cli := newSecretCLI(t, secretEphemeralConfig(fake, "test secret", "me"), "TF_VAR_token=initial-value")
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

			cli.write(secretEphemeralConfig(fake, test.plannedName, test.plannedScope))
			cli.environment[len(cli.environment)-1] = "TF_VAR_token=" + test.plannedValue
			cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
			cli.environment[len(cli.environment)-1] = "TF_VAR_token=apply-value"
			fake.clearRecordedRequests()
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)

			if got := fake.getSecret(testSecretID).Value; got != "apply-value" {
				t.Fatalf("value after saved apply = %q", got)
			}
			requests := secretRequests(fake.recordedRequests(), "PUT")
			wantRequests := 1
			if test.plannedScope == "organization" {
				wantRequests = 2
			}
			if len(requests) != wantRequests {
				t.Fatalf("saved apply requests = %#v", requests)
			}
			for _, request := range requests {
				if strings.HasSuffix(request.Path, "/mappings") {
					continue
				}
				var body map[string]any
				decodeSecretRequest(t, request, &body)
				if body["value"] != "apply-value" {
					t.Fatalf("saved apply did not send the apply value: %#v", body)
				}
			}
			if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
				t.Fatalf("saved apply did not settle:\n%s", output)
			}
		})
	}
}

func TestAccSecretCLI_ChangedElsewhereSendsValueAgainThenSettles(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newSecretCLI(t, secretConfig(fake, `"configured"`, "me", secretBasicInjection()))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.changeSecretOutside(testSecretID, "changed-elsewhere")

	plan := cli.mustRun("plan", "-no-color", "-input=false")
	normalized := strings.Join(strings.Fields(plan), " ")
	for _, text := range []string{"Secret was changed outside Terraform", "Terraform cannot see whether its value changed", "sends the configured value again"} {
		if !strings.Contains(normalized, text) {
			t.Errorf("plan lacks %q:\n%s", text, plan)
		}
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if got := fake.getSecret(testSecretID).Value; got != "configured" {
		t.Fatalf("value after corrective update = %q", got)
	}
	if got := len(secretRequests(fake.recordedRequests(), "PUT")); got != 1 {
		t.Fatalf("corrective PUT count = %d", got)
	}
	quiet := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(quiet, "No changes.") || strings.Contains(quiet, "Secret was changed outside Terraform") {
		t.Fatalf("secret did not settle quietly:\n%s", quiet)
	}
}

func TestAccSecretCLI_ValueChangedAfterUpdateReadIsOverwritten(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newSecretCLI(t, secretConfig(fake, `"configured"`, "me", secretQueryInjection()))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	cli.write(strings.Replace(secretConfig(fake, `"configured"`, "me", secretQueryInjection()), `name         = "test secret"`, `name         = "renamed secret"`, 1))
	fake.setSecretValueBeforeUpdate("changed-after-update-read")
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	requests := secretRequests(fake.recordedRequests(), "PUT")
	if len(requests) != 1 || strings.HasSuffix(requests[0].Path, "/mappings") {
		t.Fatalf("rename requests = %#v", requests)
	}
	var body map[string]any
	decodeSecretRequest(t, requests[0], &body)
	if body["value"] != "configured" {
		t.Fatalf("rename body = %#v", body)
	}
	if got := fake.getSecret(testSecretID).Value; got != "configured" {
		t.Fatalf("value changed after the update read survived = %q", got)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("racing value update did not settle:\n%s", output)
	}
}

func TestAccSecretCLI_ScopeChangedBetweenSavedPlanAndApplyIsRestored(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name          string
		scope         string
		outsideScope  string
		mappingsFirst bool
	}{
		{name: "narrowing", scope: "me", outsideScope: "organization", mappingsFirst: true},
		{name: "widening", scope: "organization", outsideScope: "me"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newSecretCLI(t, secretConfig(fake, `"configured"`, test.scope, secretQueryInjection()))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

			cli.write(strings.Replace(secretConfig(fake, `"configured"`, test.scope, secretQueryInjection()), `name         = "test secret"`, `name         = "renamed secret"`, 1))
			cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
			fake.changeSecretScopeOutside(testSecretID, test.outsideScope)
			fake.clearRecordedRequests()
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)

			secret := fake.getSecret(testSecretID)
			wantScope := kimchiapi.SCOPETYPEUSER
			if test.scope == "organization" {
				wantScope = kimchiapi.SCOPETYPEORGANIZATION
			}
			if len(secret.Mappings) != 1 || secret.Mappings[0].ScopeType != wantScope {
				t.Fatalf("scope after saved apply = %#v", secret.Mappings)
			}
			requests := secretRequests(fake.recordedRequests(), "PUT")
			if len(requests) != 2 {
				t.Fatalf("saved apply requests = %#v", requests)
			}
			mappingIndex, mainIndex := 1, 0
			if test.mappingsFirst {
				mappingIndex, mainIndex = 0, 1
			}
			if !strings.HasSuffix(requests[mappingIndex].Path, "/mappings") || strings.HasSuffix(requests[mainIndex].Path, "/mappings") {
				t.Fatalf("unsafe request order: %#v", requests)
			}
			if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
				t.Fatalf("restored scope did not settle:\n%s", output)
			}
		})
	}
}

func TestAccSecretCLI_ScopeOnlyDoesNotSendValueOrWarnLater(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newSecretCLI(t, secretConfig(fake, `"configured"`, "me", secretQueryInjection()))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	before := fake.getSecret(testSecretID).UpdateTime

	cli.write(secretConfig(fake, `"configured"`, "organization", secretQueryInjection()))
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requests := secretRequests(fake.recordedRequests(), "PUT")
	if len(requests) != 1 || !strings.HasSuffix(requests[0].Path, "/mappings") {
		t.Fatalf("scope-only requests = %#v", requests)
	}
	var body map[string]any
	decodeSecretRequest(t, requests[0], &body)
	if _, present := body["value"]; present {
		t.Fatalf("scope-only request sent a value: %#v", body)
	}
	secret := fake.getSecret(testSecretID)
	if secret.UpdateTime != before || secret.Value != "configured" {
		t.Fatalf("scope change altered value metadata: %#v", secret)
	}
	quiet := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(quiet, "No changes.") || strings.Contains(quiet, "Secret was changed outside Terraform") {
		t.Fatalf("scope change caused a later warning:\n%s", quiet)
	}
}

func TestAccSecretCLI_OutsideChangeBetweenSavedPlanAndApply(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name  string
		scope string
	}{
		{name: "rename", scope: "me"},
		{name: "scope", scope: "organization"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			fake := newFakeAPI(t, emptyOmitted)
			cli := newSecretCLI(t, secretConfig(fake, `"configured"`, "me", secretQueryInjection()))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

			config := secretConfig(fake, `"configured"`, test.scope, secretQueryInjection())
			if test.name == "rename" {
				config = strings.Replace(config, `name         = "test secret"`, `name         = "renamed secret"`, 1)
			}
			cli.write(config)
			cli.mustRun("plan", "-no-color", "-input=false", "-out="+cli.plan)
			fake.changeSecretOutside(testSecretID, "changed-between-plan-and-apply")
			fake.clearRecordedRequests()
			output := cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false", cli.plan)
			if got := strings.Count(output, "Secret was changed outside Terraform"); got != 1 {
				t.Fatalf("outside-change warnings = %d, output:\n%s", got, output)
			}
			if got := fake.getSecret(testSecretID).Value; got != "configured" {
				t.Fatalf("saved apply hid the outside value: %q", got)
			}

			requests := secretRequests(fake.recordedRequests(), "PUT")
			wantRequests := 1
			if test.name == "scope" {
				wantRequests = 2
			}
			if len(requests) != wantRequests {
				t.Fatalf("saved apply requests = %#v", requests)
			}
			for _, request := range requests {
				if strings.HasSuffix(request.Path, "/mappings") {
					continue
				}
				var body map[string]any
				decodeSecretRequest(t, request, &body)
				if body["value"] != "configured" {
					t.Fatalf("corrective update did not send the configured value: %#v", body)
				}
			}
			plan := cli.mustRun("plan", "-no-color", "-input=false")
			if !strings.Contains(plan, "No changes.") || strings.Contains(plan, "Secret was changed outside Terraform") {
				t.Fatalf("corrective saved apply did not settle quietly:\n%s", plan)
			}
		})
	}
}

func TestAccSecretCLI_ImportThenSendValue(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	username := "robot"
	fake.setSecret(&fakeSecret{
		ID: testSecretID, OrganizationID: "org1", CreatorID: "creator1", Name: "test secret", HostPattern: "api.example.com",
		Injection: kimchiapi.InjectionConfig{BasicAuth: &kimchiapi.BasicAuthInjection{Username: &username}}, Value: "unknown-to-terraform", CreateTime: "2026-01-02T03:04:05Z", UpdateTime: "2026-01-02T03:04:05Z",
		Mappings: []kimchiapi.ScopeMapping{{ScopeType: kimchiapi.SCOPETYPEUSER, ScopeId: "creator1"}},
	})
	cli := newSecretCLI(t, secretConfig(fake, `"configured-after-import"`, "me", secretBasicInjection()))
	cli.mustRun("import", "-no-color", "-input=false", testSecretAddress, testSecretID)
	output := cli.mustRun("plan", "-no-color", "-input=false")
	if strings.Contains(output, "No changes.") {
		t.Fatalf("first plan after import was empty:\n%s", output)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requests := secretRequests(fake.recordedRequests(), "PUT")
	if len(requests) != 1 || strings.HasSuffix(requests[0].Path, "/mappings") {
		t.Fatalf("post-import update requests = %#v", requests)
	}
	var body map[string]any
	decodeSecretRequest(t, requests[0], &body)
	if body["value"] != "configured-after-import" || fake.getSecret(testSecretID).Value != "configured-after-import" {
		t.Fatalf("post-import body = %#v", body)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("post-import update did not settle:\n%s", output)
	}
}

func TestAccSecretCLI_DeletedElsewhere(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newSecretCLI(t, secretConfig(fake, `"configured"`, "me", secretHeaderInjection("")))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.deleteSecret(testSecretID)
	output := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(output, "will be created") {
		t.Fatalf("deleted secret was not planned for creation:\n%s", output)
	}
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	if fake.getSecret("30000000-0000-0000-0000-000000000002") == nil {
		t.Fatal("deleted secret was not recreated")
	}
}

func TestAccSecretCLI_UnclearDeleteChecksGetOnce(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name      string
		prepare   func(*fakeAPI)
		confirmed bool
	}{
		{name: "deleted", prepare: func(f *fakeAPI) { f.setSecretDeleteDrops(1) }, confirmed: true},
		{name: "still_exists", prepare: func(f *fakeAPI) { f.setSecretDeleteErrors(503) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newSecretCLI(t, secretConfig(fake, `"configured"`, "me", secretHeaderInjection("")))
			cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
			test.prepare(fake)
			fake.clearRecordedRequests()

			output, err := cli.run(context.Background(), "destroy", "-auto-approve", "-no-color", "-input=false")
			if test.confirmed && err != nil {
				t.Fatalf("confirmed deletion failed: %v\n%s", err, output)
			}
			normalized := strings.Join(strings.Fields(output), " ")
			if !test.confirmed && (err == nil || !strings.Contains(normalized, "Secret deletion was not confirmed") || !strings.Contains(normalized, "Only one delete request was sent")) {
				t.Fatalf("unconfirmed deletion result: %v\n%s", err, output)
			}
			requests := fake.recordedRequests()
			if got := len(secretRequests(requests, "DELETE")); got != 1 {
				t.Fatalf("DELETE count = %d, want 1", got)
			}
			confirmationGets := 0
			seenDelete := false
			for _, request := range requests {
				if !strings.Contains(request.Path, "/secrets/") {
					continue
				}
				if request.Method == "DELETE" {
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

func TestAccSecretCLI_LineBreakRules(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"one\ntwo", "one\rtwo", "one\n"} {
		t.Run(fmt.Sprintf("header_%q", value), func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newSecretCLI(t, secretConfig(fake, fmt.Sprintf("%q", value), "me", secretHeaderInjection("")))
			output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
			if err == nil || !strings.Contains(output, "A header secret cannot contain a line break") || !strings.Contains(output, "trimspace(file") {
				t.Fatalf("header line break result: %v\n%s", err, output)
			}
			if len(secretRequests(fake.recordedRequests(), "POST")) != 0 {
				t.Fatal("invalid header value was sent")
			}
		})
	}
	for name, injection := range map[string]string{"basic": secretBasicInjection(), "query": secretQueryInjection()} {
		t.Run(name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newSecretCLI(t, secretConfig(fake, `"one\n"`, "me", injection))
			output := cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
			if !strings.Contains(output, "Secret value ends with a line break") || fake.getSecret(testSecretID).Value != "one\n" {
				t.Fatalf("trailing line break was not warned about and preserved:\n%s", output)
			}
		})
	}
}

func TestAccSecretCLI_SecondWriteFailureKeepsFirstWrite(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	config := func(name, scope string) string {
		return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_secret" "test" {
  name         = %q
  host         = "api.example.com"
  value        = "configured"
  available_to = %q
  basic_auth   = { username = "robot" }
}
`, name, scope)
	}
	cli := newSecretCLI(t, config("old name", "organization"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	cli.write(config("new name", "me"))
	fake.setSecretUpdateErrors(500)
	fake.clearRecordedRequests()
	output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
	if err == nil || !strings.Contains(output, "Secret change may have been applied") {
		t.Fatalf("second write failure: %v\n%s", err, output)
	}
	requests := secretRequests(fake.recordedRequests(), "PUT")
	if len(requests) != 2 || !strings.HasSuffix(requests[0].Path, "/mappings") || strings.HasSuffix(requests[1].Path, "/mappings") {
		t.Fatalf("failed update requests = %#v", requests)
	}
	secret := fake.getSecret(testSecretID)
	if secret.Name != "old name" || len(secret.Mappings) != 1 || secret.Mappings[0].ScopeType != kimchiapi.SCOPETYPEUSER {
		t.Fatalf("server state after partial update = %#v", secret)
	}
	state := strings.Join(strings.Fields(cli.mustRun("state", "show", testSecretAddress)), " ")
	if !strings.Contains(state, `available_to = "me"`) || !strings.Contains(state, `name = "old name"`) {
		t.Fatalf("state lost the completed first write:\n%s", state)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	remaining := secretRequests(fake.recordedRequests(), "PUT")
	if len(remaining) != 1 || strings.HasSuffix(remaining[0].Path, "/mappings") {
		t.Fatalf("remaining update retried completed work: %#v", remaining)
	}
}

func TestAccSecretCLI_UnclearCreate(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		prepare func(*fakeAPI)
	}{
		{name: "server error", prepare: func(f *fakeAPI) { f.setSecretCreateErrors(500) }},
		{name: "dropped connection", prepare: func(f *fakeAPI) { f.setSecretCreateDrops(1) }},
		{name: "missing id", prepare: func(f *fakeAPI) { f.setSecretCreateResponse("missing_id") }},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			test.prepare(fake)
			cli := newSecretCLI(t, secretConfig(fake, `"configured"`, "me", secretHeaderInjection("")))
			output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
			normalized := strings.Join(strings.Fields(output), " ")
			if err == nil || !strings.Contains(normalized, "Secret may have been created") || !strings.Contains(normalized, "names are not unique") || !strings.Contains(normalized, "Terraform did not send the create request again") {
				t.Fatalf("unclear create result: %v\n%s", err, output)
			}
			if got := len(secretRequests(fake.recordedRequests(), "POST")); got != 1 {
				t.Fatalf("create was sent %d times", got)
			}
		})
	}
}

func TestAccSecretCLI_ValueNeverLeaks(t *testing.T) {
	t.Parallel()
	const recognizable = "recognizable-secret-7f3a9c52"
	for _, refused := range []bool{false, true} {
		t.Run(map[bool]string{false: "created", true: "refused"}[refused], func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			if refused {
				fake.setSecretCreateErrors(400)
			}
			dir := t.TempDir()
			logPath := filepath.Join(dir, "terraform-trace.log")
			config := testAccProviderConfig(fake.server.URL) + `
variable "recognizable_token" {
  type      = string
  ephemeral = true
}
resource "kimchi_secret" "test" {
  name         = "test secret"
  host         = "api.example.com"
  value        = var.recognizable_token
  available_to = "organization"
  header       = { name = "Authorization" }
}
`
			cli := newSecretCLI(t, config, "TF_LOG=TRACE", "TF_LOG_PATH="+logPath, "TF_VAR_recognizable_token="+recognizable)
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
					t.Fatalf("secret value appeared in command output:\n%s", output)
				}
			}
			for _, name := range files {
				contents, readErr := os.ReadFile(name)
				if readErr != nil {
					t.Fatal(readErr)
				}
				if strings.Contains(string(contents), recognizable) {
					t.Fatalf("secret value appeared in %s", name)
				}
			}
			if refused && !strings.Contains(applyOutput, "Kimchi API rejected the secret") {
				t.Fatalf("refusal was not explained:\n%s", applyOutput)
			}
		})
	}
}

func TestAccSecretCLI_ForbiddenOperations(t *testing.T) {
	t.Parallel()
	for _, operation := range []string{"create", "read", "change", "delete"} {
		t.Run(operation, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newSecretCLI(t, secretConfig(fake, `"configured"`, "me", secretHeaderInjection("")))
			if operation != "create" {
				cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
			}
			args := []string{"plan", "-no-color", "-input=false"}
			switch operation {
			case "create":
				fake.setSecretForbidCreate(true)
				args[0] = "apply"
				args = append(args, "-auto-approve")
			case "read":
				fake.setSecretForbidRead(true)
			case "change":
				fake.setSecretUpdateErrors(403)
				cli.write(secretConfig(fake, `"new-value"`, "me", secretHeaderInjection("")))
				args[0] = "apply"
				args = append(args, "-auto-approve")
			case "delete":
				fake.setSecretForbidDelete(true)
				args[0] = "destroy"
				args = append(args, "-auto-approve")
			}
			output, err := cli.run(context.Background(), args...)
			normalized := strings.Join(strings.Fields(output), " ")
			wantSummary := "Not allowed to " + operation + " this secret"
			if operation == "create" {
				wantSummary = "Not allowed to create a secret"
			}
			wantDetail := forbiddenCreateDetail("secrets")
			switch operation {
			case "read":
				wantDetail = "The API key may belong to another organization, or its role may not allow reading secrets."
			case "change", "delete":
				wantDetail = "Only the person or service account that created the secret can " + operation + " it; an organization owner cannot. Run Terraform with the API key of its creator. A service account also needs a role that allows it: a new one is a Viewer, and Member is enough."
			}
			if err == nil || !strings.Contains(normalized, wantSummary) || !strings.Contains(normalized, wantDetail) {
				t.Fatalf("forbidden %s result: %v\n%s", operation, err, output)
			}
		})
	}
}

func TestAccSecretCLI_UnsupportedKindElsewhereIsRestored(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newSecretCLI(t, secretConfig(fake, `"configured"`, "me", secretHeaderInjection("Token {}")))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")

	drifted := fake.getSecret(testSecretID)
	environmentName := "TOKEN"
	drifted.Injection = kimchiapi.InjectionConfig{EnvVar: &kimchiapi.EnvVarInjection{EnvVar: &environmentName}}
	fake.setSecret(drifted)

	plan := cli.mustRun("plan", "-no-color", "-input=false")
	for _, text := range []string{"will be updated in-place", "+ header", `+ name   = "Authorization"`, `+ format = "Token {}"`} {
		if !strings.Contains(plan, text) {
			t.Fatalf("plan does not restore the configured header; missing %q:\n%s", text, plan)
		}
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	updated := fake.getSecret(testSecretID)
	if updated.Injection.Header == nil || updated.Injection.Header.HeaderName == nil || *updated.Injection.Header.HeaderName != "Authorization" || updated.Injection.Header.Pattern == nil || *updated.Injection.Header.Pattern != "Token {}" || updated.Injection.EnvVar != nil {
		t.Fatalf("injection after corrective apply = %#v", updated.Injection)
	}
	requests := secretRequests(fake.recordedRequests(), "PUT")
	if len(requests) != 1 || strings.HasSuffix(requests[0].Path, "/mappings") {
		t.Fatalf("corrective requests = %#v", requests)
	}
	var body map[string]any
	decodeSecretRequest(t, requests[0], &body)
	if body["value"] != "configured" {
		t.Fatalf("kind-only restoration did not send the configured value: %#v", body)
	}
}

func TestAccSecretCLI_ImportUnsupportedKind(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	name, host, env := "test secret", "api.example.com", "TOKEN"
	fake.setSecret(&fakeSecret{
		ID: testSecretID, Name: name, HostPattern: host, CreateTime: "2026-01-02T03:04:05Z", UpdateTime: "2026-01-02T03:04:05Z",
		Injection: kimchiapi.InjectionConfig{EnvVar: &kimchiapi.EnvVarInjection{EnvVar: &env}},
	})
	cli := newSecretCLI(t, secretConfig(fake, `"configured"`, "me", secretHeaderInjection("")))
	output, err := cli.run(context.Background(), "import", "-no-color", "-input=false", testSecretAddress, testSecretID)
	if err == nil || !strings.Contains(output, "This kind of secret cannot be managed with Terraform") {
		t.Fatalf("unsupported import result: %v\n%s", err, output)
	}
}

func decodeSecretRequest(t *testing.T, request fakeRecordedRequest, target any) {
	t.Helper()
	if err := json.Unmarshal(request.Body, target); err != nil {
		t.Fatalf("decode %s %s: %v", request.Method, request.Path, err)
	}
}

func desiredInjectionJSON(t *testing.T, injection string) map[string]any {
	t.Helper()
	switch injection {
	case secretBasicInjection():
		return map[string]any{"basicAuth": map[string]any{"username": "robot"}}
	case secretQueryInjection():
		return map[string]any{"queryParam": map[string]any{"queryParam": "access_token"}}
	default:
		return map[string]any{"header": map[string]any{"headerName": "Authorization", "pattern": defaultSecretHeaderFormat}}
	}
}
