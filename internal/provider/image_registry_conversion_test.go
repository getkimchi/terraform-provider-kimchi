package provider

import (
	"strings"
	"testing"
	"time"

	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/tfsdk"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/getkimchi/terraform-provider-kimchi/internal/kimchiapi"
)

func TestImageRegistryValidators(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		value   string
		valid   bool
		check   func(string) error
		message string
	}{
		{name: "trimmed", value: "Company registry", valid: true, check: validateImageRegistryTrimmedString},
		{name: "255 multibyte", value: strings.Repeat("é", 255), valid: true, check: validateImageRegistryTrimmedString},
		{name: "empty", check: validateImageRegistryTrimmedString, message: "blank"},
		{name: "spaces only", value: " \t\n", check: validateImageRegistryTrimmedString, message: "blank"},
		{name: "leading", value: " company", check: validateImageRegistryTrimmedString, message: "start or end"},
		{name: "trailing", value: "company\t", check: validateImageRegistryTrimmedString, message: "trimmed value"},
		{name: "too long", value: strings.Repeat("é", 256), check: validateImageRegistryTrimmedString, message: "255"},
		{name: "token", value: "token\n", valid: true, check: validateImageRegistryToken},
		{name: "8192 token", value: strings.Repeat("é", 8192), valid: true, check: validateImageRegistryToken},
		{name: "blank token", value: " \n", check: validateImageRegistryToken, message: "blank"},
		{name: "long token", value: strings.Repeat("é", 8193), check: validateImageRegistryToken, message: "8192"},
		{name: "host", value: "registry.example.com", valid: true, check: validateImageRegistryHost},
		{name: "docker", value: "docker.io", valid: true, check: validateImageRegistryHost},
		{name: "other port", value: "registry.example.com:5000", valid: true, check: validateImageRegistryHost},
		{name: "empty host", check: validateImageRegistryHost, message: "empty"},
		{name: "long host", value: strings.Repeat("a", 256), check: validateImageRegistryHost, message: "255"},
		{name: "upper case", value: "Registry.example.com", check: validateImageRegistryHost, message: "lower case"},
		{name: "host whitespace", value: "registry .example.com", check: validateImageRegistryHost, message: "white space"},
		{name: "host scheme", value: "https://registry.example.com", check: validateImageRegistryHost, message: "remove the scheme"},
		{name: "host path", value: "registry.example.com/v2", check: validateImageRegistryHost, message: "remove the path"},
		{name: "host default port", value: "registry.example.com:443", check: validateImageRegistryHost, message: "remove :443"},
		{name: "host final dot", value: "registry.example.com.", check: validateImageRegistryHost, message: "final dot"},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.check(test.value)
			if test.valid && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !test.valid && (err == nil || !strings.Contains(err.Error(), test.message)) {
				t.Fatalf("error = %v, want %q", err, test.message)
			}
		})
	}
}

func TestImageRegistryHostReplacement(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name        string
		state       string
		plan        string
		planUnknown bool
		replace     bool
		keptState   bool
	}{
		{name: "same", state: "registry.example.com", plan: "registry.example.com", keptState: true},
		{name: "docker spelling", state: "index.docker.io", plan: "docker.io", keptState: true},
		{name: "reverse docker spelling", state: "docker.io", plan: "index.docker.io", keptState: true},
		{name: "another host", state: "registry.example.com", plan: "other.example.com", replace: true},
		{name: "unknown host", state: "registry.example.com", planUnknown: true, replace: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			plan := types.StringValue(test.plan)
			if test.planUnknown {
				plan = types.StringUnknown()
			}
			req := planmodifier.StringRequest{
				State:      tfsdk.State{Raw: tftypes.NewValue(tftypes.String, "present")},
				Plan:       tfsdk.Plan{Raw: tftypes.NewValue(tftypes.String, "present")},
				StateValue: types.StringValue(test.state),
				PlanValue:  plan,
			}
			var resp planmodifier.StringResponse
			imageRegistryHostReplacement{}.PlanModifyString(t.Context(), req, &resp)
			if resp.RequiresReplace != test.replace {
				t.Fatalf("RequiresReplace = %t, want %t", resp.RequiresReplace, test.replace)
			}
			if test.keptState && !resp.PlanValue.Equal(req.StateValue) {
				t.Fatalf("PlanValue = %s, want state value %s", resp.PlanValue, req.StateValue)
			}
		})
	}
}

func TestImageRegistryModelPreservesConfiguredDockerSpelling(t *testing.T) {
	t.Parallel()
	id, name, remoteHost, username := "id1", "Company", "index.docker.io", "robot"
	updated := time.Date(2026, 1, 2, 3, 4, 5, 123456789, time.UTC)
	registry := &kimchiapi.ImageRegistry{Id: &id, Name: &name, Host: &remoteHost, Username: &username, UpdateTime: &updated}
	prior := imageRegistryModel{Host: types.StringValue("docker.io"), TokenUpdatedAt: types.StringValue("before")}
	model := imageRegistryModelFromAPI(registry, prior)
	if model.Host.ValueString() != "docker.io" || model.TokenUpdatedAt.ValueString() != "before" || !model.Token.IsNull() {
		t.Fatalf("model = %#v", model)
	}
	imported := imageRegistryModelFromAPI(registry, imageRegistryModel{})
	if imported.Host.ValueString() != "index.docker.io" {
		t.Fatalf("import host = %q", imported.Host.ValueString())
	}
	if got := imageRegistryUpdateTime(registry).ValueString(); got != "2026-01-02T03:04:05.123456789Z" {
		t.Fatalf("update time = %q", got)
	}
}

func TestSameImageRegistryUpdateTime(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name    string
		current string
		private string
		same    bool
	}{
		{name: "equal", current: "2026-01-02T03:04:05.123456789Z", private: "2026-01-02T03:04:05.123456789Z", same: true},
		{name: "rounded up", current: "2026-01-02T03:04:05.123457Z", private: "2026-01-02T03:04:05.123456789Z", same: true},
		{name: "rounded down", current: "2026-01-02T03:04:05.123456Z", private: "2026-01-02T03:04:05.123456499Z", same: true},
		{name: "exactly half a microsecond", current: "2026-01-02T03:04:05.123457Z", private: "2026-01-02T03:04:05.1234565Z", same: true},
		{name: "two microseconds", current: "2026-01-02T03:04:05.123459Z", private: "2026-01-02T03:04:05.123457Z"},
		{name: "one second", current: "2026-01-02T03:04:06.123457Z", private: "2026-01-02T03:04:05.123457Z"},
		{name: "empty private", current: "2026-01-02T03:04:05.123457Z", same: true},
		{name: "unreadable private", current: "2026-01-02T03:04:05.123457Z", private: "unreadable", same: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := sameImageRegistryUpdateTime(test.current, test.private); got != test.same {
				t.Fatalf("sameImageRegistryUpdateTime(%q, %q) = %t, want %t", test.current, test.private, got, test.same)
			}
		})
	}
}

func TestImageRegistryFullChange(t *testing.T) {
	firstValue := types.StringValue("one")
	secondValue := types.StringValue("two")
	unknownValue := types.StringUnknown()
	plan := imageRegistryModel{Username: types.StringValue("robot")}
	state := imageRegistryModel{Username: types.StringValue("robot")}
	fingerprint, err := newSecretFingerprint("one")
	if err != nil {
		t.Fatal(err)
	}
	private := secretPrivateState{Fingerprint: fingerprint}
	if imageRegistryFullChange(plan, state, firstValue, private) {
		t.Fatal("unchanged username and token need a full update")
	}
	changedPlan := plan
	changedPlan.Username = types.StringValue("other")
	for _, test := range []struct {
		name       string
		plan       imageRegistryModel
		tokenValue types.String
		private    secretPrivateState
	}{
		{name: "username", plan: changedPlan, tokenValue: firstValue, private: private},
		{name: "token", plan: plan, tokenValue: secondValue, private: private},
		{name: "unknown token", plan: plan, tokenValue: unknownValue, private: private},
		{name: "import", plan: plan, tokenValue: firstValue},
		{name: "outside change", plan: plan, tokenValue: firstValue, private: secretPrivateState{Fingerprint: fingerprint, ChangedElsewhere: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if !imageRegistryFullChange(test.plan, state, test.tokenValue, test.private) {
				t.Fatal("full update was not detected")
			}
		})
	}
}
