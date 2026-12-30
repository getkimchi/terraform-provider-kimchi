package provider

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"testing"
)

// terraformExampleTestSummary matches a test summary with at least one passed
// run and no failed or skipped runs.
var terraformExampleTestSummary = regexp.MustCompile(`Success! [1-9][0-9]* passed, 0 failed\.`)

func TestAccExamples(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test disabled")
	}
	t.Parallel()

	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	examplesRoot := filepath.Join(root, "examples")
	entries, err := os.ReadDir(examplesRoot)
	if err != nil {
		t.Fatal(err)
	}
	temporaryRoot := t.TempDir()
	fake := newFakeAPI(t, emptyOmitted)

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		// Single-page examples for the registry documentation; they have no
		// Terraform tests of their own. TestAccExampleFiles validates them.
		if name == "resources" || name == "data-sources" || name == "provider" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			exampleDir := filepath.Join(temporaryRoot, name)
			source := filepath.Join(examplesRoot, name)
			if err := os.CopyFS(exampleDir, os.DirFS(source)); err != nil {
				t.Fatal(err)
			}

			if name == "image" {
				fake.setTemplateImagesAlwaysReady(true)
				defer fake.setTemplateImagesAlwaysReady(false)
			}
			cli := newTestTerraformCLI(t, exampleDir,
				"KIMCHI_API_KEY=test-key",
				"KIMCHI_ORGANIZATION_ID=org1",
				"KIMCHI_API_URL="+fake.server.URL,
			)
			if name == "secret" || name == "image" {
				requireTerraformAtLeast(t, cli.terraform, 1, 11)
			}
			cli.mustRun("fmt", "-check", "-recursive")
			cli.mustRun("validate", "-no-color")
			output := cli.mustRun("test", "-no-color")
			t.Logf("terraform test output:\n%s", output)
			if !terraformExampleTestSummary.MatchString(output) {
				t.Fatalf("terraform test output has no successful run summary:\n%s", output)
			}
		})
	}

	if count := fake.templateCount(); count != 0 {
		t.Errorf("fake API still holds %d templates after the example tests", count)
	}
	fake.mu.Lock()
	workspaceCount := len(fake.workspaces)
	secretCount := len(fake.secrets)
	registryCount := len(fake.imageRegistries)
	fake.mu.Unlock()
	if workspaceCount != 0 {
		t.Errorf("fake API still holds %d workspaces after the example tests", workspaceCount)
	}
	if secretCount != 0 {
		t.Errorf("fake API still holds %d secrets after the example tests", secretCount)
	}
	if registryCount != 0 {
		t.Errorf("fake API still holds %d image registries after the example tests", registryCount)
	}
	settings := fake.getWorkspaceSettings()
	if settings.ArchiveRetention != fakeWorkspaceSettingsDefaultRetention || !settings.TemplateArchiveRetentionEnabled {
		t.Errorf("fake API workspace settings after the example tests = %#v, want platform defaults", settings)
	}
}

// TestAccExampleFiles validates every example module under
// examples/resources, examples/data-sources and examples/provider with the
// same Terraform CLI and dev-override setup as TestAccExamples. These files
// end up in the registry documentation, so they must keep passing
// `terraform validate`.
func TestAccExampleFiles(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test disabled")
	}
	t.Parallel()

	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}

	// exampleModules maps each example module to its path relative to the
	// repository root.
	exampleModules := map[string]string{}
	for _, group := range []string{"resources", "data-sources"} {
		groupDir := filepath.Join(root, "examples", group)
		entries, err := os.ReadDir(groupDir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.IsDir() {
				exampleModules[entry.Name()] = filepath.Join("examples", group, entry.Name())
			}
		}
	}
	exampleModules["provider"] = filepath.Join("examples", "provider")

	temporaryRoot := t.TempDir()
	fake := newFakeAPI(t, emptyOmitted)

	names := make([]string, 0, len(exampleModules))
	for name := range exampleModules {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			exampleDir := filepath.Join(temporaryRoot, name)
			source := filepath.Join(root, exampleModules[name])
			if err := os.CopyFS(exampleDir, os.DirFS(source)); err != nil {
				t.Fatal(err)
			}

			cli := newTestTerraformCLI(t, exampleDir,
				"KIMCHI_API_KEY=test-key",
				"KIMCHI_ORGANIZATION_ID=org1",
				"KIMCHI_API_URL="+fake.server.URL,
			)
			if name == "kimchi_secret" || name == "kimchi_image_registry" {
				requireTerraformAtLeast(t, cli.terraform, 1, 11)
			}
			cli.mustRun("fmt", "-check", "-recursive")
			output := cli.mustRun("validate", "-no-color")
			t.Logf("terraform validate output:\n%s", output)
		})
	}
}
