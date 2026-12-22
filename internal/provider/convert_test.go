package provider

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func stringPointer(value string) *string { return &value }
func boolPointer(value bool) *bool       { return &value }

func TestDurationToAPI(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"0s":       "0s",
		"1h":       "3600s",
		"168h":     "604800s",
		"168h0m0s": "604800s",
		"60m":      "3600s",
		"2160h":    "7776000s",
	}
	for input, expected := range cases {
		actual, err := durationToAPI(input)
		if err != nil {
			t.Errorf("durationToAPI(%q) unexpected error: %v", input, err)
			continue
		}
		if actual != expected {
			t.Errorf("durationToAPI(%q) = %q, want %q", input, actual, expected)
		}
	}

	for _, input := range []string{"", "0h", "1h30m", "2161h", "-1h", "abc"} {
		if _, err := durationToAPI(input); err == nil {
			t.Errorf("durationToAPI(%q) expected error", input)
		}
	}
}

func TestCanonicalDuration(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"0s":       "0s",
		"1h0m0s":   "1h",
		"168h0m0s": "168h",
		"1h30m0s":  "1h30m0s",
	}
	for input, expected := range cases {
		d := mustDuration(t, input)
		if actual := canonicalDuration(d); actual != expected {
			t.Errorf("canonicalDuration(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestAPITemplateFromModelNameOnly(t *testing.T) {
	t.Parallel()

	model := workspaceTemplateModel{
		Name:           types.StringValue("backend"),
		Description:    types.StringNull(),
		CPU:            quantityStringNull(),
		Memory:         quantityStringNull(),
		Storage:        quantityStringNull(),
		Packages:       types.SetNull(types.StringType),
		Network:        types.ObjectNull(networkAttrTypes),
		StartupScript:  types.StringNull(),
		Files:          types.MapNull(types.StringType),
		KeepDeletedFor: types.StringNull(),
	}

	template, diags := apiTemplateFromModel(context.Background(), &model)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if template.Name == nil || *template.Name != "backend" {
		t.Fatalf("name = %v", template.Name)
	}
	if template.Spec == nil {
		t.Fatal("spec must be present for a name-only template")
	}
	encoded, err := json.Marshal(template)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"spec":{}`) {
		t.Fatalf("empty spec missing from JSON: %s", encoded)
	}
}

func TestAPITemplateFromModelFull(t *testing.T) {
	t.Parallel()

	model := workspaceTemplateModel{
		Name:        types.StringValue("backend"),
		Description: types.StringValue("Backend services"),
		CPU:         quantityStringValue("4"),
		Memory:      quantityStringValue("8Gi"),
		Storage:     quantityStringValue("20Gi"),
		Packages: types.SetValueMust(types.StringType, []attr.Value{
			types.StringValue("python@3.12.4"),
			types.StringValue("node@22.11.0"),
		}),
		Network: types.ObjectValueMust(networkAttrTypes, map[string]attr.Value{
			"default": types.StringValue("deny"),
			"allowed": types.SetValueMust(types.StringType, []attr.Value{
				types.StringValue("github.com"),
				types.StringValue("example.com"),
			}),
			"denied": types.SetValueMust(types.StringType, []attr.Value{}),
		}),
		StartupScript: types.StringValue("echo hello\n"),
		Files: types.MapValueMust(types.StringType, map[string]attr.Value{
			".config/tool.toml": types.StringValue("a = 1\n"),
		}),
		KeepDeletedFor: types.StringValue("168h0m0s"),
	}

	template, diags := apiTemplateFromModel(context.Background(), &model)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	if template.Spec == nil {
		t.Fatal("spec is nil")
	}
	if template.Spec.Resources == nil || template.Spec.Resources.Cpu == nil || *template.Spec.Resources.Cpu != "4" {
		t.Fatalf("cpu not preserved: %#v", template.Spec.Resources)
	}
	if template.Spec.Dependencies == nil {
		t.Fatal("dependencies is nil")
	}
	dependencies := *template.Spec.Dependencies
	if len(dependencies) != 2 || dependencies[0] != "node@22.11.0" || dependencies[1] != "python@3.12.4" {
		t.Fatalf("dependencies not sorted: %v", dependencies)
	}
	if template.Spec.EgressPolicy == nil || template.Spec.EgressPolicy.DenyByDefault == nil || !*template.Spec.EgressPolicy.DenyByDefault {
		t.Fatalf("denyByDefault not explicitly true: %#v", template.Spec.EgressPolicy)
	}
	allowed := *template.Spec.EgressPolicy.Allowed
	if len(allowed) != 2 || allowed[0] != "example.com" || allowed[1] != "github.com" {
		t.Fatalf("allowed not sorted: %v", allowed)
	}
	if template.Spec.ArchiveRetention == nil || *template.Spec.ArchiveRetention != "604800s" {
		t.Fatalf("archiveRetention = %v", template.Spec.ArchiveRetention)
	}
	if template.Spec.InitScript == nil || *template.Spec.InitScript != "echo hello\n" {
		t.Fatalf("initScript = %v", template.Spec.InitScript)
	}
	if template.Spec.Files == nil || (*template.Spec.Files)[".config/tool.toml"] != "a = 1\n" {
		t.Fatalf("files = %v", template.Spec.Files)
	}

	encoded, err := json.Marshal(template)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"denyByDefault":true`) {
		t.Fatalf("denyByDefault missing from JSON: %s", encoded)
	}
}

func TestAPITemplateFromModelExplicitEmpty(t *testing.T) {
	t.Parallel()

	model := workspaceTemplateModel{
		Name:           types.StringValue("empty"),
		Description:    types.StringValue(""),
		CPU:            quantityStringNull(),
		Memory:         quantityStringNull(),
		Storage:        quantityStringNull(),
		Packages:       types.SetValueMust(types.StringType, []attr.Value{}),
		Network:        types.ObjectNull(networkAttrTypes),
		StartupScript:  types.StringValue(""),
		Files:          types.MapValueMust(types.StringType, map[string]attr.Value{}),
		KeepDeletedFor: types.StringNull(),
	}

	template, diags := apiTemplateFromModel(context.Background(), &model)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if template.Description == nil || *template.Description != "" {
		t.Fatalf("description = %v", template.Description)
	}
	if template.Spec == nil {
		t.Fatal("spec is nil")
	}
	if template.Spec.Dependencies == nil || len(*template.Spec.Dependencies) != 0 {
		t.Fatalf("dependencies = %v", template.Spec.Dependencies)
	}
	if template.Spec.Files == nil || len(*template.Spec.Files) != 0 {
		t.Fatalf("files = %v", template.Spec.Files)
	}
	if template.Spec.InitScript == nil || *template.Spec.InitScript != "" {
		t.Fatalf("initScript = %v", template.Spec.InitScript)
	}
	if template.Spec.EgressPolicy != nil {
		t.Fatalf("egressPolicy should be nil when network is unset: %#v", template.Spec.EgressPolicy)
	}

	encoded, err := json.Marshal(template)
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{`"description":""`, `"dependencies":[]`, `"files":{}`, `"initScript":""`} {
		if !strings.Contains(string(encoded), fragment) {
			t.Fatalf("JSON missing %s: %s", fragment, encoded)
		}
	}
}

func TestAPITemplateFromModelNetworkAllow(t *testing.T) {
	t.Parallel()

	model := workspaceTemplateModel{
		Name: types.StringValue("backend"),
		Network: types.ObjectValueMust(networkAttrTypes, map[string]attr.Value{
			"default": types.StringValue("allow"),
			"allowed": types.SetNull(types.StringType),
			"denied":  types.SetValueMust(types.StringType, []attr.Value{types.StringValue("example.com")}),
		}),
		Packages:       types.SetNull(types.StringType),
		Files:          types.MapNull(types.StringType),
		Description:    types.StringNull(),
		CPU:            quantityStringNull(),
		Memory:         quantityStringNull(),
		Storage:        quantityStringNull(),
		StartupScript:  types.StringNull(),
		KeepDeletedFor: types.StringNull(),
	}

	template, diags := apiTemplateFromModel(context.Background(), &model)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}
	if template.Spec == nil || template.Spec.EgressPolicy == nil {
		t.Fatal("egressPolicy is nil")
	}
	if template.Spec.EgressPolicy.DenyByDefault == nil || *template.Spec.EgressPolicy.DenyByDefault {
		t.Fatalf("denyByDefault = %v, want explicit false", template.Spec.EgressPolicy.DenyByDefault)
	}

	encoded, err := json.Marshal(template)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"denyByDefault":false`) {
		t.Fatalf("explicit false missing from JSON: %s", encoded)
	}
}

func TestModelFromAPIEmptyVariants(t *testing.T) {
	t.Parallel()

	emptySet := types.SetValueMust(types.StringType, []attr.Value{})
	emptyMap := types.MapValueMust(types.StringType, map[string]attr.Value{})

	prior := workspaceTemplateModel{
		ID:             types.StringValue("tpl-1"),
		Name:           types.StringValue("backend"),
		Description:    types.StringValue(""),
		CPU:            quantityStringValue(""),
		Memory:         quantityStringNull(),
		Storage:        quantityStringValue(""),
		Packages:       emptySet,
		Network:        types.ObjectNull(networkAttrTypes),
		StartupScript:  types.StringValue(""),
		Files:          emptyMap,
		KeepDeletedFor: types.StringNull(),
	}

	// Omitted and null are both represented by nil pointers; empty values by
	// pointers to empty values. All must preserve the prior empty spelling.
	template := &kimchiapi.WorkspaceTemplate{
		Id:          stringPointer("tpl-1"),
		Name:        stringPointer("backend"),
		Description: stringPointer(""),
		Spec: &kimchiapi.TemplateSpec{
			Dependencies: &[]string{},
			Files:        &map[string]string{},
			InitScript:   stringPointer(""),
		},
	}

	model, diags := modelFromAPI(context.Background(), template, prior, false)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	if !model.Description.Equal(types.StringValue("")) {
		t.Errorf("description = %v", model.Description)
	}
	if !model.CPU.Equal(quantityStringValue("")) {
		t.Errorf("cpu = %v", model.CPU)
	}
	if !model.Memory.IsNull() {
		t.Errorf("memory = %v, want null", model.Memory)
	}
	if !model.Storage.Equal(quantityStringValue("")) {
		t.Errorf("storage = %v", model.Storage)
	}
	if !model.Packages.Equal(emptySet) {
		t.Errorf("packages = %v", model.Packages)
	}
	if !model.StartupScript.Equal(types.StringValue("")) {
		t.Errorf("startup_script = %v", model.StartupScript)
	}
	if !model.Files.Equal(emptyMap) {
		t.Errorf("files = %v", model.Files)
	}
	if !model.Network.IsNull() {
		t.Errorf("network = %v, want null", model.Network)
	}
	if !model.KeepDeletedFor.IsNull() {
		t.Errorf("keep_deleted_for = %v, want null", model.KeepDeletedFor)
	}
}

func TestModelFromAPIEmptyIsCanonical(t *testing.T) {
	t.Parallel()

	prior := workspaceTemplateModel{
		ID:             types.StringValue("tpl-1"),
		Name:           types.StringValue("backend"),
		Description:    types.StringNull(),
		CPU:            quantityStringNull(),
		Memory:         quantityStringNull(),
		Storage:        quantityStringNull(),
		Packages:       types.SetNull(types.StringType),
		Network:        types.ObjectNull(networkAttrTypes),
		StartupScript:  types.StringNull(),
		Files:          types.MapNull(types.StringType),
		KeepDeletedFor: types.StringNull(),
	}

	template := &kimchiapi.WorkspaceTemplate{
		Id:          stringPointer("tpl-1"),
		Name:        stringPointer("backend"),
		Description: stringPointer(""),
		Spec: &kimchiapi.TemplateSpec{
			Dependencies: &[]string{},
			Files:        &map[string]string{},
			InitScript:   stringPointer(""),
		},
	}

	model, diags := modelFromAPI(context.Background(), template, prior, true)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	if !model.Description.Equal(types.StringValue("")) || !model.StartupScript.Equal(types.StringValue("")) {
		t.Errorf("expected empty free-form strings, got %#v", model)
	}
	if !model.CPU.IsNull() || !model.Memory.IsNull() || !model.Storage.IsNull() {
		t.Errorf("expected unset quantities, got %#v", model)
	}
	if !model.Packages.Equal(types.SetValueMust(types.StringType, []attr.Value{})) ||
		!model.Files.Equal(types.MapValueMust(types.StringType, map[string]attr.Value{})) {
		t.Errorf("expected empty collections, got %#v", model)
	}
}

func TestModelFromAPINonEmptyOverridesEmptyPrior(t *testing.T) {
	t.Parallel()

	prior := workspaceTemplateModel{
		ID:             types.StringValue("tpl-1"),
		Name:           types.StringValue("backend"),
		Description:    types.StringValue(""),
		CPU:            quantityStringValue(""),
		Memory:         quantityStringValue(""),
		Storage:        quantityStringValue(""),
		Packages:       types.SetValueMust(types.StringType, []attr.Value{}),
		Network:        types.ObjectNull(networkAttrTypes),
		StartupScript:  types.StringValue(""),
		Files:          types.MapValueMust(types.StringType, map[string]attr.Value{}),
		KeepDeletedFor: types.StringNull(),
	}

	template := &kimchiapi.WorkspaceTemplate{
		Id:          stringPointer("tpl-1"),
		Name:        stringPointer("backend"),
		Description: stringPointer("changed"),
		Spec: &kimchiapi.TemplateSpec{
			Resources: &kimchiapi.WorkspaceResources{
				Cpu:     stringPointer("2"),
				Memory:  stringPointer("2Gi"),
				PvcSize: stringPointer("10Gi"),
			},
			Dependencies:     &[]string{"jq"},
			InitScript:       stringPointer("echo changed"),
			Files:            &map[string]string{"a": "b"},
			ArchiveRetention: stringPointer("864000s"),
			EgressPolicy: &kimchiapi.EgressPolicy{
				DenyByDefault: boolPointer(false),
				Allowed:       &[]string{"example.com"},
				Denied:        &[]string{"bad.example"},
			},
		},
	}

	model, diags := modelFromAPI(context.Background(), template, prior, false)
	if diags.HasError() {
		t.Fatalf("unexpected diagnostics: %v", diags)
	}

	if model.Description.ValueString() != "changed" || model.CPU.ValueString() != "2" || model.Memory.ValueString() != "2Gi" || model.Storage.ValueString() != "10Gi" {
		t.Errorf("scalars not updated: %#v", model)
	}
	if len(model.Packages.Elements()) != 1 || model.StartupScript.ValueString() != "echo changed" || len(model.Files.Elements()) != 1 {
		t.Errorf("collections not updated: %#v", model)
	}
	if model.Network.IsNull() {
		t.Fatal("network is null")
	}
	var network networkModel
	if diags := model.Network.As(context.Background(), &network, basetypes.ObjectAsOptions{}); diags.HasError() {
		t.Fatalf("network decode: %v", diags)
	}
	if network.Default.ValueString() != "allow" {
		t.Errorf("network default = %v", network.Default)
	}
	if model.KeepDeletedFor.ValueString() != "240h" {
		t.Errorf("keep_deleted_for = %v, want 240h", model.KeepDeletedFor)
	}
}

func TestKeepDeletedForFromAPI(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		api      *string
		prior    types.String
		expected types.String
	}{
		{name: "unset", api: nil, prior: types.StringNull(), expected: types.StringNull()},
		{name: "empty", api: stringPointer(""), prior: types.StringNull(), expected: types.StringNull()},
		{name: "zero", api: stringPointer("0s"), prior: types.StringNull(), expected: types.StringValue("0s")},
		{name: "import hours", api: stringPointer("604800s"), prior: types.StringNull(), expected: types.StringValue("168h")},
		{name: "keep spelling", api: stringPointer("604800s"), prior: types.StringValue("168h0m0s"), expected: types.StringValue("168h0m0s")},
		{name: "keep canonical", api: stringPointer("604800s"), prior: types.StringValue("168h"), expected: types.StringValue("168h")},
		{name: "changed", api: stringPointer("864000s"), prior: types.StringValue("168h"), expected: types.StringValue("240h")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			actual := keepDeletedForFromAPI(tc.api, tc.prior)
			if !actual.Equal(tc.expected) {
				t.Fatalf("got %v, want %v", actual, tc.expected)
			}
		})
	}
}

func TestNetworkFromAPIEmptyPolicy(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		priorDefault types.String
		expectedNull bool
	}{
		{name: "no prior network", priorDefault: types.StringNull(), expectedNull: true},
		{name: "prior deny is equivalent", priorDefault: types.StringValue("deny")},
		{name: "prior allow is preserved", priorDefault: types.StringValue("allow")},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			prior := types.ObjectNull(networkAttrTypes)
			if tc.name != "no prior network" {
				prior = types.ObjectValueMust(networkAttrTypes, map[string]attr.Value{
					"default": tc.priorDefault,
					"allowed": types.SetNull(types.StringType),
					"denied":  types.SetNull(types.StringType),
				})
			}
			object, diags := networkFromAPI(context.Background(), &kimchiapi.EgressPolicy{}, prior, false)
			if diags.HasError() {
				t.Fatalf("unexpected diagnostics: %v", diags)
			}
			if object.IsNull() != tc.expectedNull {
				t.Fatalf("network = %v, null = %t, want null = %t", object, object.IsNull(), tc.expectedNull)
			}
		})
	}
}

func mustDuration(t *testing.T, value string) time.Duration {
	t.Helper()
	d, err := time.ParseDuration(value)
	if err != nil {
		t.Fatalf("parse duration %q: %v", value, err)
	}
	return d
}
