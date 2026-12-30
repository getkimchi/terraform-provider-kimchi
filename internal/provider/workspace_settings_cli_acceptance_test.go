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
)

const testWorkspaceSettingsAddress = "kimchi_workspace_settings.test"

type workspaceSettingsCLI struct {
	*testTerraformCLI
}

func newWorkspaceSettingsCLI(t *testing.T, config string) *workspaceSettingsCLI {
	t.Helper()
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test disabled")
	}
	dir := t.TempDir()
	cli := &workspaceSettingsCLI{testTerraformCLI: newTestTerraformCLI(t, dir)}
	if err := os.WriteFile(filepath.Join(dir, "main.tf"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	return cli
}

func (c *workspaceSettingsCLI) write(config string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, "main.tf"), []byte(config), 0o600); err != nil {
		c.t.Fatal(err)
	}
}

func workspaceSettingsConfig(fake *fakeAPI, retention, allowTemplate string) string {
	allow := ""
	if allowTemplate != "" {
		allow = "  allow_template_keep_deleted_for = " + allowTemplate + "\n"
	}
	return testAccProviderConfig(fake.server.URL) + fmt.Sprintf(`
resource "kimchi_workspace_settings" "test" {
  keep_deleted_for = %q
%s}
`, retention, allow)
}

func requireWorkspaceSettingsPut(t *testing.T, requests []fakeRecordedRequest, retention string, allowTemplate bool) {
	t.Helper()
	puts := workspaceSettingsRequests(requests, http.MethodPut)
	if len(puts) != 1 {
		t.Fatalf("PUT requests = %#v, want exactly one", puts)
	}
	var body map[string]any
	if err := json.Unmarshal(puts[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"deletion": map[string]any{
		"archiveRetention":                retention,
		"templateArchiveRetentionEnabled": allowTemplate,
	}}
	if !reflect.DeepEqual(body, want) {
		t.Fatalf("PUT body = %#v, want %#v", body, want)
	}
}

func requireWorkspaceSettingsState(t *testing.T, cli *workspaceSettingsCLI, retention string, allowTemplate bool) {
	t.Helper()
	state := strings.Join(strings.Fields(cli.mustRun("state", "show", testWorkspaceSettingsAddress)), " ")
	wantRetention := fmt.Sprintf("keep_deleted_for = %q", retention)
	wantAllow := fmt.Sprintf("allow_template_keep_deleted_for = %t", allowTemplate)
	for _, want := range []string{`id = "org1"`, wantRetention, wantAllow} {
		if !strings.Contains(state, want) {
			t.Errorf("state lacks %q:\n%s", want, state)
		}
	}
}

func TestAccWorkspaceSettingsCLI_CreateUpdateAndNoChange(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "720h", ""))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	created := fake.getWorkspaceSettings()
	if created.ArchiveRetention != "2592000s" || !created.TemplateArchiveRetentionEnabled || created.UpdateTime == nil {
		t.Fatalf("created settings = %#v", created)
	}
	requireWorkspaceSettingsPut(t, fake.recordedRequests(), "2592000s", true)
	requireWorkspaceSettingsState(t, cli, "720h", true)

	fake.clearRecordedRequests()
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("second plan was not empty:\n%s", output)
	}
	if got := len(workspaceSettingsRequests(fake.recordedRequests(), http.MethodPut)); got != 0 {
		t.Fatalf("unchanged plan sent %d PUT requests", got)
	}

	cli.write(workspaceSettingsConfig(fake, "720h", "false"))
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requireWorkspaceSettingsPut(t, fake.recordedRequests(), "2592000s", false)
	if got := fake.getWorkspaceSettings().TemplateArchiveRetentionEnabled; got {
		t.Fatal("template permission was not changed to false")
	}
	requireWorkspaceSettingsState(t, cli, "720h", false)

	cli.write(workspaceSettingsConfig(fake, "24h", "false"))
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requireWorkspaceSettingsPut(t, fake.recordedRequests(), "86400s", false)
	if got := fake.getWorkspaceSettings().ArchiveRetention; got != "86400s" {
		t.Fatalf("retention after update = %q", got)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("updates did not settle:\n%s", output)
	}
}

func TestAccWorkspaceSettingsCLI_EqualDurationSpellings(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "168h", "true"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requireWorkspaceSettingsState(t, cli, "168h", true)

	cli.write(workspaceSettingsConfig(fake, "168h0m0s", "true"))
	fake.clearRecordedRequests()
	output := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(output, "No changes.") {
		t.Fatalf("equal duration spelling caused a diff:\n%s", output)
	}
	requireWorkspaceSettingsState(t, cli, "168h", true)
	if got := len(workspaceSettingsRequests(fake.recordedRequests(), http.MethodPut)); got != 0 {
		t.Fatalf("equal durations sent %d PUT requests", got)
	}
}

func TestAccWorkspaceSettingsCLI_OutsideChangeIsPutBack(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "168h", "true"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.changeWorkspaceSettingsOutside("1209600s", false)

	plan := cli.mustRun("plan", "-no-color", "-input=false")
	if !strings.Contains(plan, "will be updated in-place") || !strings.Contains(plan, "336h") {
		t.Fatalf("outside change was not shown:\n%s", plan)
	}
	fake.clearRecordedRequests()
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	requireWorkspaceSettingsPut(t, fake.recordedRequests(), "604800s", true)
	current := fake.getWorkspaceSettings()
	if current.ArchiveRetention != "604800s" || !current.TemplateArchiveRetentionEnabled {
		t.Fatalf("corrected settings = %#v", current)
	}
	if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
		t.Fatalf("corrected settings did not settle:\n%s", output)
	}
}

func TestAccWorkspaceSettingsCLI_ReplacementWarning(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name        string
		prepare     func(*fakeAPI)
		retention   string
		allow       string
		wantWarning bool
	}{
		{name: "never saved", prepare: func(*fakeAPI) {}, retention: "168h", allow: "true"},
		{name: "equal values", prepare: func(f *fakeAPI) { f.changeWorkspaceSettingsOutside("604800s", true) }, retention: "168h", allow: "true"},
		{name: "saved platform defaults", prepare: func(f *fakeAPI) { f.changeWorkspaceSettingsOutside(fakeWorkspaceSettingsDefaultRetention, true) }, retention: "168h", allow: "false"},
		{name: "saved custom values", prepare: func(f *fakeAPI) { f.changeWorkspaceSettingsOutside("3600s", false) }, retention: "720h", allow: "true", wantWarning: true},
		{name: "read failure", prepare: func(f *fakeAPI) { f.setWorkspaceSettingsReadErrors(http.StatusInternalServerError) }, retention: "168h", allow: "true"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			test.prepare(fake)
			cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, test.retention, test.allow))
			output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
			if err != nil {
				t.Fatalf("plan failed: %v\n%s", err, output)
			}
			warning := strings.Contains(output, workspaceSettingsReplacementWarning)
			if warning != test.wantWarning {
				t.Fatalf("warning present = %t, want %t:\n%s", warning, test.wantWarning, output)
			}
			if test.wantWarning {
				normalized := strings.Join(strings.Fields(output), " ")
				for _, want := range []string{`keep_deleted_for = "1h"`, "allow_template_keep_deleted_for = false", "Applying replaces them", "To keep the current values instead, use these values in the configuration."} {
					if !strings.Contains(normalized, want) {
						t.Errorf("warning lacks %q:\n%s", want, output)
					}
				}
			}
			if got := len(workspaceSettingsRequests(fake.recordedRequests(), http.MethodPut)); got != 0 {
				t.Fatalf("plan sent %d PUT requests", got)
			}
		})
	}
}

func TestAccWorkspaceSettingsCLI_WarningOnlyBeforeManaging(t *testing.T) {
	t.Parallel()
	planWithoutWarning := func(t *testing.T, fake *fakeAPI, cli *workspaceSettingsCLI, wantDiff string) {
		t.Helper()
		output := cli.mustRun("plan", "-no-color", "-input=false")
		if strings.Contains(output, workspaceSettingsReplacementWarning) {
			t.Fatalf("plan warned about replacing outside values:\n%s", output)
		}
		if !strings.Contains(output, wantDiff) {
			t.Fatalf("plan lacks %q:\n%s", wantDiff, output)
		}
		if got := len(workspaceSettingsRequests(fake.recordedRequests(), http.MethodPut)); got != 0 {
			t.Fatalf("plan sent %d PUT requests", got)
		}
	}

	t.Run("ordinary change of keep_deleted_for", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "168h", "true"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		cli.write(workspaceSettingsConfig(fake, "720h", "true"))
		fake.clearRecordedRequests()
		planWithoutWarning(t, fake, cli, "720h")
	})

	t.Run("ordinary change of allow_template_keep_deleted_for", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "168h", "true"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		cli.write(workspaceSettingsConfig(fake, "168h", "false"))
		fake.clearRecordedRequests()
		planWithoutWarning(t, fake, cli, "false")
	})

	t.Run("console change on managed resource", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "168h", "true"))
		cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
		fake.changeWorkspaceSettingsOutside("3600s", false)
		fake.clearRecordedRequests()
		planWithoutWarning(t, fake, cli, "will be updated in-place")
	})

	t.Run("plan right after import", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.changeWorkspaceSettingsOutside("172800s", false)
		cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "168h", "true"))
		cli.mustRun("import", "-no-color", "-input=false", testWorkspaceSettingsAddress, "org1")
		fake.clearRecordedRequests()
		planWithoutWarning(t, fake, cli, "will be updated in-place")
	})

	t.Run("first plan with different saved settings", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.changeWorkspaceSettingsOutside("3600s", false)
		cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "168h", "true"))
		output := cli.mustRun("plan", "-no-color", "-input=false")
		if !strings.Contains(output, workspaceSettingsReplacementWarning) {
			t.Fatalf("first plan did not warn about replacing outside values:\n%s", output)
		}
		if got := len(workspaceSettingsRequests(fake.recordedRequests(), http.MethodPut)); got != 0 {
			t.Fatalf("plan sent %d PUT requests", got)
		}
	})
}

func TestAccWorkspaceSettingsCLI_DestroyRestoresDefaults(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "24h", "false"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.clearRecordedRequests()
	cli.mustRun("destroy", "-auto-approve", "-no-color", "-input=false")
	requireWorkspaceSettingsPut(t, fake.recordedRequests(), fakeWorkspaceSettingsDefaultRetention, true)
	current := fake.getWorkspaceSettings()
	if current.ArchiveRetention != fakeWorkspaceSettingsDefaultRetention || !current.TemplateArchiveRetentionEnabled {
		t.Fatalf("settings after destroy = %#v", current)
	}
}

func TestAccWorkspaceSettingsCLI_DestroyRequiresAPIDefault(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "24h", "false"))
	cli.mustRun("apply", "-auto-approve", "-no-color", "-input=false")
	fake.setWorkspaceSettingsOmitDefault(true)
	fake.clearRecordedRequests()
	output, err := cli.run(context.Background(), "destroy", "-auto-approve", "-no-color", "-input=false")
	if err == nil || !strings.Contains(output, "did not return defaultArchiveRetention") || !strings.Contains(output, "No settings were changed") {
		t.Fatalf("destroy without default: %v\n%s", err, output)
	}
	if got := len(workspaceSettingsRequests(fake.recordedRequests(), http.MethodPut)); got != 0 {
		t.Fatalf("destroy without default sent %d PUT requests", got)
	}
}

func TestAccWorkspaceSettingsCLI_Import(t *testing.T) {
	t.Parallel()
	t.Run("configured organization", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		fake.changeWorkspaceSettingsOutside("172800s", false)
		cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "48h", "false"))
		cli.mustRun("import", "-no-color", "-input=false", testWorkspaceSettingsAddress, "org1")
		requireWorkspaceSettingsState(t, cli, "48h", false)
		if output := cli.mustRun("plan", "-no-color", "-input=false"); !strings.Contains(output, "No changes.") {
			t.Fatalf("matching import caused a diff:\n%s", output)
		}
		if got := len(workspaceSettingsRequests(fake.recordedRequests(), http.MethodPut)); got != 0 {
			t.Fatalf("import sent %d PUT requests", got)
		}
	})

	t.Run("another organization", func(t *testing.T) {
		fake := newFakeAPI(t, emptyOmitted)
		cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "48h", "true"))
		output, err := cli.run(context.Background(), "import", "-no-color", "-input=false", testWorkspaceSettingsAddress, "org2")
		if err == nil || !strings.Contains(output, "not the configured provider organization") || !strings.Contains(output, `"org2"`) || !strings.Contains(output, `"org1"`) {
			t.Fatalf("wrong-organization import: %v\n%s", err, output)
		}
		if got := len(workspaceSettingsRequests(fake.recordedRequests(), http.MethodPut)); got != 0 {
			t.Fatalf("refused import sent %d PUT requests", got)
		}
	})
}

func TestAccWorkspaceSettingsCLI_PlanValidation(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		value string
		want  string
	}{
		{value: "0s", want: "organization-wide keep_deleted_for value cannot be zero; a workspace template may use"},
		{value: "90m", want: "whole number of hours"},
		{value: "2161h", want: "whole number of hours"},
	} {
		t.Run(test.value, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, test.value, "true"))
			output, err := cli.run(context.Background(), "plan", "-no-color", "-input=false")
			normalized := strings.Join(strings.Fields(output), " ")
			if err == nil || !strings.Contains(normalized, test.want) {
				t.Fatalf("validation result: %v\n%s", err, output)
			}
			if got := len(workspaceSettingsRequests(fake.recordedRequests(), http.MethodPut)); got != 0 {
				t.Fatalf("invalid configuration sent %d PUT requests", got)
			}
		})
	}
}

func TestAccWorkspaceSettingsCLI_UnclearWritesReadBackOnce(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name        string
		afterChange bool
	}{
		{name: "before change", afterChange: false},
		{name: "after change", afterChange: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			fake.setWorkspaceSettingsWriteError(http.StatusServiceUnavailable, test.afterChange)
			cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "168h", "false"))
			fake.clearRecordedRequests()
			output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
			if test.afterChange && err != nil {
				t.Fatalf("confirmed write failed: %v\n%s", err, output)
			}
			if !test.afterChange && (err == nil || !strings.Contains(output, "Workspace settings change may have been applied") || !strings.Contains(output, "Only one update request was sent")) {
				t.Fatalf("unconfirmed write: %v\n%s", err, output)
			}
			if got := len(workspaceSettingsRequests(fake.recordedRequests(), http.MethodPut)); got != 1 {
				t.Fatalf("PUT count = %d, want 1", got)
			}
			requests := fake.recordedRequests()
			putIndex := -1
			for i, request := range requests {
				if request.Method == http.MethodPut && strings.HasSuffix(request.Path, "/workspace-settings") {
					putIndex = i
					break
				}
			}
			if putIndex < 0 {
				t.Fatalf("PUT request not found: %#v", requests)
			}
			getsAfterPut := len(workspaceSettingsRequests(requests[putIndex+1:], http.MethodGet))
			if getsAfterPut != 1 {
				t.Fatalf("read-back GET count = %d, want 1; requests %#v", getsAfterPut, requests)
			}
			current := fake.getWorkspaceSettings()
			if test.afterChange && (current.ArchiveRetention != "604800s" || current.TemplateArchiveRetentionEnabled) {
				t.Fatalf("confirmed settings = %#v", current)
			}
		})
	}
}

func TestAccWorkspaceSettingsCLI_WriteErrors(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		prepare func(*fakeAPI)
		apiKey  string
		want    string
	}{
		{name: "forbidden", prepare: func(f *fakeAPI) { f.setWorkspaceSettingsForbidWrite(true) }, want: workspaceSettingsForbiddenDetail},
		{name: "rate limited", prepare: func(f *fakeAPI) { f.setWorkspaceSettingsWriteError(http.StatusTooManyRequests, false) }, want: "Too many workspace settings requests"},
		{name: "unauthorized", prepare: func(*fakeAPI) {}, apiKey: "wrong-key", want: apiUnauthorizedDetail},
	} {
		t.Run(test.name, func(t *testing.T) {
			fake := newFakeAPI(t, emptyOmitted)
			test.prepare(fake)
			config := workspaceSettingsConfig(fake, "168h", "true")
			if test.apiKey != "" {
				config = strings.Replace(config, `api_key         = "test-key"`, `api_key         = "`+test.apiKey+`"`, 1)
			}
			cli := newWorkspaceSettingsCLI(t, config)
			output, err := cli.run(context.Background(), "apply", "-auto-approve", "-no-color", "-input=false")
			normalized := strings.Join(strings.Fields(output), " ")
			if err == nil || !strings.Contains(normalized, test.want) {
				t.Fatalf("write error: %v\n%s", err, output)
			}
			if strings.Contains(output, "<html>") {
				t.Fatalf("HTML error was shown:\n%s", output)
			}
			if got := len(workspaceSettingsRequests(fake.recordedRequests(), http.MethodPut)); got != 1 {
				t.Fatalf("PUT count = %d, want 1", got)
			}
		})
	}
}

func TestAccWorkspaceSettingsCLI_ImportRejectsInvalidID(t *testing.T) {
	t.Parallel()
	fake := newFakeAPI(t, emptyOmitted)
	cli := newWorkspaceSettingsCLI(t, workspaceSettingsConfig(fake, "168h", "true"))
	output, err := cli.run(context.Background(), "import", "-no-color", "-input=false", testWorkspaceSettingsAddress, "bad/id")
	if err == nil || !regexp.MustCompile(`Invalid import ID`).MatchString(output) {
		t.Fatalf("invalid import: %v\n%s", err, output)
	}
}
