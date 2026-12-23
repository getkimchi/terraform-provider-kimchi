package provider

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestFormatEgressPolicyUsesConfigurationWords(t *testing.T) {
	t.Parallel()
	deny := true
	allowed := []string{"github.com"}
	policy := &kimchiapi.EgressPolicy{DenyByDefault: &deny, Allowed: &allowed}
	if got, want := formatEgressPolicy(policy), `default = "deny", allowed = ["github.com"], denied = []`; got != want {
		t.Fatalf("formatEgressPolicy() = %q, want %q", got, want)
	}
}

func TestWorkspaceTemplateConversionHandlesUnknownQuantities(t *testing.T) {
	t.Parallel()
	object := types.ObjectValueMust(workspaceTemplateAttrTypes, map[string]attr.Value{
		"id":      types.StringValue("00000000-0000-0000-0000-000000000001"),
		"cpu":     quantityValue{StringValue: basetypes.NewStringUnknown()},
		"memory":  quantityStringNull(),
		"storage": quantityStringValue("20Gi"),
		"network": types.ObjectNull(networkAttrTypes),
	})
	values, known := workspaceTemplateFromObject(object)
	if !known || !values.CPU.IsUnknown() {
		t.Fatalf("unknown quantity became %v", values.CPU)
	}
}

func TestValidateWorkspaceName(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"backend", " backend dev ", "\tname\n"} {
		if err := validateWorkspaceName(value); err != nil {
			t.Errorf("validateWorkspaceName(%q): %v", value, err)
		}
	}
	for _, value := range []string{"", " ", "\t\n"} {
		if err := validateWorkspaceName(value); err == nil {
			t.Errorf("validateWorkspaceName(%q) accepted a blank name", value)
		}
	}
}

func TestValidateTemplateID(t *testing.T) {
	t.Parallel()
	if err := validateTemplateID("00000000-0000-0000-0000-000000000001"); err != nil {
		t.Fatalf("UUID rejected: %v", err)
	}
	if err := validateTemplateID("backend"); err == nil {
		t.Fatal("template name accepted instead of its UUID")
	}
}

func TestValidateWorkspaceIdleTimeout(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"0s", "1h", "90m", "876000h", "1h0m1s", "3600s"} {
		if err := validateWorkspaceIdleTimeout(value); err != nil {
			t.Errorf("validateWorkspaceIdleTimeout(%q): %v", value, err)
		}
	}
	for _, value := range []string{"30m", "0", "-1h", "1h0.5s", "876001h", "0h", "1h0m0.5s"} {
		if err := validateWorkspaceIdleTimeout(value); err == nil {
			t.Errorf("validateWorkspaceIdleTimeout(%q) accepted an invalid duration", value)
		}
	}
	for input, expected := range map[string]string{"0s": "0s", "1h": "3600s", "90m": "5400s", "4h": "14400s"} {
		actual, err := workspaceIdleTimeoutToAPI(input)
		if err != nil || actual != expected {
			t.Errorf("workspaceIdleTimeoutToAPI(%q) = %q, %v; want %q", input, actual, err, expected)
		}
	}
}

func TestWorkspaceIdleTimeoutFromAPIPreservesSpelling(t *testing.T) {
	t.Parallel()
	value := workspaceIdleTimeoutFromAPI(stringPointer("14400s"), types.StringValue("240m"))
	if !value.Equal(types.StringValue("240m")) {
		t.Fatalf("idle timeout = %v, want 240m", value)
	}
}
