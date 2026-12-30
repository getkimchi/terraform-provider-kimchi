//go:build ignore

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"time"
)

const publishedSpecURL = "https://api.cast.ai/v1/spec/openapi.json"

func main() {
	if len(os.Args) == 3 && os.Args[1] != "-url" {
		if err := prepareFile(os.Args[1], os.Args[2]); err != nil {
			fatal(err)
		}
		return
	}
	url := flag.String("url", publishedSpecURL, "published OpenAPI description URL")
	flag.Parse()
	if flag.NArg() != 0 {
		fatal(fmt.Errorf("usage: go run prepare_spec.go [-url URL], or go run prepare_spec.go input.json output.json"))
	}
	if err := generate(*url); err != nil {
		fatal(err)
	}
}

func fatal(err error) {
	_, _ = fmt.Fprintln(os.Stderr, "unable to generate organization API client:", err)
	os.Exit(1)
}

func generate(url string) error {
	client := &http.Client{Timeout: 2 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return fmt.Errorf("download published API description: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("download published API description: unexpected HTTP status %s", resp.Status)
	}
	var document any
	if err := json.NewDecoder(resp.Body).Decode(&document); err != nil {
		return fmt.Errorf("decode published API description: %w", err)
	}
	stripDescriptions(document)

	temporary, err := os.CreateTemp("", "kimchi-orgapi-*.json")
	if err != nil {
		return fmt.Errorf("create temporary API description: %w", err)
	}
	name := temporary.Name()
	defer func() {
		_ = temporary.Close()
		_ = os.Remove(name)
	}()
	if err := json.NewEncoder(temporary).Encode(document); err != nil {
		return fmt.Errorf("prepare API description: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close temporary API description: %w", err)
	}

	command := exec.Command("go", "run", "github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.5.0",
		"-config", "oapi-codegen.yaml", "-o", "client_gen.go", name)
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Run(); err != nil {
		return fmt.Errorf("run oapi-codegen: %w", err)
	}
	return nil
}

func prepareFile(inputName, outputName string) error {
	input, err := os.Open(inputName)
	if err != nil {
		return err
	}
	var document any
	decodeErr := json.NewDecoder(input).Decode(&document)
	closeErr := input.Close()
	if decodeErr != nil {
		return decodeErr
	}
	if closeErr != nil {
		return closeErr
	}
	stripDescriptions(document)
	output, err := os.Create(outputName)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(output).Encode(document); err != nil {
		_ = output.Close()
		return err
	}
	return output.Close()
}

// The loader converts description text to YAML before applying the overlay.
// Some text in the published document cannot be parsed after that conversion.
func stripDescriptions(value any) {
	switch value := value.(type) {
	case map[string]any:
		if description, exists := value["description"]; exists {
			if _, isString := description.(string); isString {
				delete(value, "description")
			}
		}
		for _, child := range value {
			stripDescriptions(child)
		}
	case []any:
		for _, child := range value {
			stripDescriptions(child)
		}
	}
}
