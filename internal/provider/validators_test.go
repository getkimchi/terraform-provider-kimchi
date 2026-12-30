package provider

import (
	"strings"
	"testing"
)

func TestValidateName(t *testing.T) {
	t.Parallel()

	valid := []string{"a", "backend", "my-template", "a.b", "a1", "0", "a-b.c-d"}
	for _, value := range valid {
		if err := validateName(value); err != nil {
			t.Errorf("validateName(%q) unexpected error: %v", value, err)
		}
	}

	invalid := []string{"", "-abc", "abc-", ".abc", "abc.", "ABC", "a_b", "a b", strings.Repeat("a", 64)}
	for _, value := range invalid {
		if err := validateName(value); err == nil {
			t.Errorf("validateName(%q) expected error", value)
		}
	}
}

func TestValidatePackage(t *testing.T) {
	t.Parallel()

	valid := []string{"jq", "node@22", "python@3.12.4", "npm:typescript-language-server@0.12.0", "custom:tool@1.0.0-rc1+build", "tool@latest", "npm:@scope/tool@1.2.0", "npm:@scope/tool"}
	for _, value := range valid {
		if err := validatePackage(value); err != nil {
			t.Errorf("validatePackage(%q) unexpected error: %v", value, err)
		}
	}

	invalid := []string{"", "@1", "@1.2.0", "@latest", "npm:@1.2.3", "npm:@latest", "node@next", "NPM:tool", "tool@", ":tool", "tool:", "bad tool", strings.Repeat("a", 129)}
	for _, value := range invalid {
		if err := validatePackage(value); err == nil {
			t.Errorf("validatePackage(%q) expected error", value)
		}
	}
}

func TestValidateQuantities(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"1", "500m", "0.5", "4"} {
		if err := validateCPU(value); err != nil {
			t.Errorf("validateCPU(%q) unexpected error: %v", value, err)
		}
	}
	for _, value := range []string{"0", "-1", "abc", ""} {
		if err := validateCPU(value); err == nil {
			t.Errorf("validateCPU(%q) expected error", value)
		}
	}

	for _, value := range []string{"1Mi", "8Gi", "1048576"} {
		if err := validateMemory(value); err != nil {
			t.Errorf("validateMemory(%q) unexpected error: %v", value, err)
		}
	}
	for _, value := range []string{"1Ki", "0", "-1Mi"} {
		if err := validateMemory(value); err == nil {
			t.Errorf("validateMemory(%q) expected error", value)
		}
	}

	for _, value := range []string{"4Gi", "20Gi", "4096Mi"} {
		if err := validateStorage(value); err != nil {
			t.Errorf("validateStorage(%q) unexpected error: %v", value, err)
		}
	}
	for _, value := range []string{"3Gi", "1Gi", "0"} {
		if err := validateStorage(value); err == nil {
			t.Errorf("validateStorage(%q) expected error", value)
		}
	}
}

func TestValidateKeepDeletedFor(t *testing.T) {
	t.Parallel()

	valid := []string{"0s", "1h", "168h", "168h0m0s", "60m", "2160h"}
	for _, value := range valid {
		if err := validateKeepDeletedFor(value); err != nil {
			t.Errorf("validateKeepDeletedFor(%q) unexpected error: %v", value, err)
		}
	}

	invalid := []string{"", "0", "0h", "0m", "1m", "1h30m", "2161h", "-1h", "1.5h", "abc"}
	for _, value := range invalid {
		if err := validateKeepDeletedFor(value); err == nil {
			t.Errorf("validateKeepDeletedFor(%q) expected error", value)
		}
	}
}

func TestValidateAPIURL(t *testing.T) {
	t.Parallel()

	valid := []string{
		"https://api.kimchi.dev",
		"https://api.kimchi.dev/",
		"https://example.com/prefix",
		"http://localhost:8080",
		"http://127.0.0.1:8080",
		"http://[::1]:8080",
	}
	for _, value := range valid {
		if err := validateAPIURL(value); err != nil {
			t.Errorf("validateAPIURL(%q) unexpected error: %v", value, err)
		}
	}

	invalid := []string{
		"",
		"api.kimchi.dev",
		"ftp://api.kimchi.dev",
		"http://example.com",
		"http://192.168.1.1",
		"https://",
		"https://api.kimchi.dev?x=1",
		"https://api.kimchi.dev#fragment",
	}
	for _, value := range invalid {
		if err := validateAPIURL(value); err == nil {
			t.Errorf("validateAPIURL(%q) expected error", value)
		}
	}
}

func TestValidateLowercase(t *testing.T) {
	t.Parallel()

	if err := validateLowercase("github.com"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := validateLowercase("GitHub.com"); err == nil {
		t.Fatal("expected error for uppercase")
	}
	if err := validateLowercase(""); err == nil {
		t.Fatal("expected error for empty")
	}
}
