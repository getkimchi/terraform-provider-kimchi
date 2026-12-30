VERSION ?= dev
BINARY  := terraform-provider-kimchi
GORELEASER_VERSION := v2.20.7
GOVULNCHECK_VERSION := v1.11.0
TF_ACC_TERRAFORM_PATH ?= $(shell \
	if command -v terraform >/dev/null 2>&1; then \
		command -v terraform; \
	elif [ -x "$(HOME)/.local/bin/terraform" ]; then \
		printf '%s\n' "$(HOME)/.local/bin/terraform"; \
	fi)

.PHONY: build test testacc lint release-check vuln generate docs

build:
	go build -ldflags "-X main.version=$(VERSION)" -o $(BINARY) .

test:
	go test ./... -count=1

testacc:
	@if [ -z "$(TF_ACC_TERRAFORM_PATH)" ]; then \
		echo "terraform not found: set TF_ACC_TERRAFORM_PATH to the Terraform binary, put terraform on PATH, or install it at ~/.local/bin/terraform" >&2; \
		exit 1; \
	fi
	TF_ACC=1 TF_ACC_TERRAFORM_PATH="$(TF_ACC_TERRAFORM_PATH)" CHECKPOINT_DISABLE=1 go test ./... -count=1

lint:
	go vet ./...
	@files=$$(git ls-files --cached --others --exclude-standard -- '*.go'); \
	if [ -n "$$files" ]; then \
		unformatted=$$(gofmt -l $$files); \
		if [ -n "$$unformatted" ]; then \
			echo "gofmt needed on:"; echo "$$unformatted"; exit 1; \
		fi; \
	fi
	@if ! command -v golangci-lint >/dev/null 2>&1; then \
		echo "golangci-lint is not installed: install it from https://golangci-lint.run/welcome/install/ and run make lint again" >&2; \
		exit 1; \
	fi
	golangci-lint run

release-check:
	go run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION) check
	go run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION) release --snapshot --clean --skip=publish,sign
	./scripts/check-release.sh

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

generate:
	go generate ./...

docs:
	go generate .
