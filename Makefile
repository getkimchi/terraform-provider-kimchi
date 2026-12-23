VERSION ?= dev
BINARY  := terraform-provider-kimchi
TF_ACC_TERRAFORM_PATH ?= $(shell \
	if command -v terraform >/dev/null 2>&1; then \
		command -v terraform; \
	elif [ -x "$(HOME)/.local/bin/terraform" ]; then \
		printf '%s\n' "$(HOME)/.local/bin/terraform"; \
	fi)

.PHONY: build test testacc lint generate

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
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt needed on:"; echo "$$unformatted"; exit 1; \
	fi

generate:
	go generate ./...
