package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const testProviderServerEnv = "KIMCHI_PROVIDER_TEST_SERVER"

type testTerraformCLI struct {
	t           *testing.T
	dir         string
	terraform   string
	environment []string
}

func newTestTerraformCLI(t *testing.T, dir string, extraEnvironment ...string) *testTerraformCLI {
	t.Helper()
	terraformPath := findTerraform(t)

	overrideDir := filepath.Join(dir, "dev_overrides")
	if err := os.MkdirAll(overrideDir, 0o700); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(executable, filepath.Join(overrideDir, "terraform-provider-kimchi")); err != nil {
		t.Fatal(err)
	}

	cliConfig := filepath.Join(dir, "cli.tfrc")
	contents := fmt.Sprintf("provider_installation {\n  dev_overrides { \"getkimchi/kimchi\" = %q }\n  direct {}\n}\n", overrideDir)
	if err := os.WriteFile(cliConfig, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}

	environment := cleanTerraformEnvironment()
	environment = append(environment,
		"TF_CLI_CONFIG_FILE="+cliConfig,
		"TF_IN_AUTOMATION=1",
		"CHECKPOINT_DISABLE=1",
		testProviderServerEnv+"=1",
	)
	environment = append(environment, extraEnvironment...)
	return &testTerraformCLI{
		t:           t,
		dir:         dir,
		terraform:   terraformPath,
		environment: environment,
	}
}

func findTerraform(t *testing.T) string {
	t.Helper()
	if path := os.Getenv("TF_ACC_TERRAFORM_PATH"); path != "" {
		return path
	}
	if path, err := exec.LookPath("terraform"); err == nil {
		return path
	}
	home, err := os.UserHomeDir()
	if err == nil {
		fallback := filepath.Join(home, ".local", "bin", "terraform")
		if path, lookupErr := exec.LookPath(fallback); lookupErr == nil {
			return path
		}
	}
	t.Fatal("terraform not found: set TF_ACC_TERRAFORM_PATH to the Terraform binary, put terraform on PATH, or install it at ~/.local/bin/terraform")
	return ""
}

func requireTerraformAtLeast(t *testing.T, terraformPath string, major, minor int) { //nolint:unparam // the major version stays explicit even though every caller passes 1
	t.Helper()
	output, err := exec.Command(terraformPath, "version", "-json").Output()
	if err != nil {
		t.Fatalf("terraform version: %v", err)
	}
	var version struct {
		TerraformVersion string `json:"terraform_version"`
	}
	if err := json.Unmarshal(output, &version); err != nil {
		t.Fatalf("terraform version: %v", err)
	}
	parts := strings.SplitN(version.TerraformVersion, ".", 3)
	if len(parts) < 2 {
		t.Fatalf("unexpected Terraform version %q", version.TerraformVersion)
	}
	minorDigits := strings.FieldsFunc(parts[1], func(r rune) bool { return r < '0' || r > '9' })
	if len(minorDigits) != 1 {
		t.Fatalf("unexpected Terraform version %q", version.TerraformVersion)
	}
	actualMajor, majorErr := strconv.Atoi(parts[0])
	actualMinor, minorErr := strconv.Atoi(minorDigits[0])
	if majorErr != nil || minorErr != nil {
		t.Fatalf("unexpected Terraform version %q", version.TerraformVersion)
	}
	if actualMajor < major || (actualMajor == major && actualMinor < minor) {
		t.Skipf("write-only attributes need Terraform %d.%d or later", major, minor)
	}
}

func cleanTerraformEnvironment() []string {
	environment := make([]string, 0, len(os.Environ()))
	for _, item := range os.Environ() {
		name, _, _ := strings.Cut(item, "=")
		if strings.HasPrefix(name, "KIMCHI_") || strings.HasPrefix(name, "TF_") {
			continue
		}
		environment = append(environment, item)
	}
	return environment
}

func (c *testTerraformCLI) command(args ...string) *exec.Cmd {
	return c.commandContext(context.Background(), args...)
}

func (c *testTerraformCLI) commandContext(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.terraform, args...)
	cmd.Dir = c.dir
	cmd.Env = c.environment
	return cmd
}

func (c *testTerraformCLI) run(ctx context.Context, args ...string) (string, error) {
	c.t.Helper()
	output, err := c.commandContext(ctx, args...).CombinedOutput()
	return string(output), err
}

func (c *testTerraformCLI) mustRun(args ...string) string {
	c.t.Helper()
	output, err := c.run(context.Background(), args...)
	if err != nil {
		c.t.Fatalf("terraform %s: %v\n%s", strings.Join(args, " "), err, output)
	}
	return output
}
