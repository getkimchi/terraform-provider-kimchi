VERSION ?= dev
BINARY  := terraform-provider-kimchi
TF_ACC_TERRAFORM_PATH ?= $(HOME)/.local/bin/terraform

.PHONY: build test testacc lint generate

build:
	go build -ldflags "-X main.version=$(VERSION)" -o $(BINARY) .

test:
	go test ./... -count=1

testacc:
	TF_ACC=1 TF_ACC_TERRAFORM_PATH=$(TF_ACC_TERRAFORM_PATH) CHECKPOINT_DISABLE=1 go test ./... -count=1

lint:
	go vet ./...
	@unformatted=$$(gofmt -l .); \
	if [ -n "$$unformatted" ]; then \
		echo "gofmt needed on:"; echo "$$unformatted"; exit 1; \
	fi

generate:
	go generate ./...
