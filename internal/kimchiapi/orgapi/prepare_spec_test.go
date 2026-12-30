package orgapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrepareSpecRemovesOnlyStringDescriptions(t *testing.T) {
	directory := t.TempDir()
	input := filepath.Join(directory, "input.json")
	output := filepath.Join(directory, "output.json")
	document := `{"description":"top level","components":{"schemas":{"Person":{"description":"schema text","properties":{"description":{"type":"string","description":"property text"}}}}}}`
	if err := os.WriteFile(input, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	command := exec.Command("go", "run", "prepare_spec.go", input, output)
	if combined, err := command.CombinedOutput(); err != nil {
		t.Fatalf("prepare spec: %v\n%s", err, combined)
	}
	prepared, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(prepared, &decoded); err != nil {
		t.Fatal(err)
	}
	if _, found := decoded["description"]; found {
		t.Fatal("top-level string description was retained")
	}
	person := decoded["components"].(map[string]any)["schemas"].(map[string]any)["Person"].(map[string]any)
	if _, found := person["description"]; found {
		t.Fatal("schema string description was retained")
	}
	properties := person["properties"].(map[string]any)
	property, found := properties["description"].(map[string]any)
	if !found || property["type"] != "string" {
		t.Fatalf("property named description was removed: %#v", properties)
	}
	if _, found := property["description"]; found {
		t.Fatal("nested property documentation was retained")
	}
}

func TestPrepareSpecReportsDownloadStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	command := exec.Command("go", "run", "prepare_spec.go", "-url", server.URL)
	combined, err := command.CombinedOutput()
	if err == nil {
		t.Fatalf("failing download succeeded: %s", combined)
	}
	if !strings.Contains(string(combined), "download published API description: unexpected HTTP status 503") {
		t.Fatalf("unclear download error: %s", combined)
	}
}
