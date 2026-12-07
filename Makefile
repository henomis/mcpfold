# mcpfold — common tasks. Run "make help" for the list.

.DEFAULT_GOAL := check
.PHONY: help test race fmt vet lint check build docker snapshot site license

help: ## List the targets
	@awk -F ':.*## ' '/^[a-z-]+:.*## /{printf "  %-10s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

test: ## Run the tests
	go test ./...

race: ## Run the tests with the race detector
	go test -race ./...

fmt: ## Format the code
	gofmt -w .

vet: ## Run go vet
	go vet ./...

lint: ## Run golangci-lint, as the CI does
	golangci-lint run ./...

check: vet race ## Check formatting, vet and test with -race: what to run before a commit
	@test -z "$$(gofmt -l .)" || { echo "not formatted:"; gofmt -l .; exit 1; }

build: ## Build the mcpfold command into ./mcpfold
	go build -o mcpfold ./cmd/mcpfold

docker: ## Build the mcpfold Docker image
	docker build -t mcpfold .

# GoReleaser runs in its image, as you, so dist/ is yours and not root's.
snapshot: ## Dry-run a release into dist/, nothing published
	docker run --rm --user $$(id -u):$$(id -g) -e HOME=/tmp -v "$$PWD":/src -w /src goreleaser/goreleaser:latest release --snapshot --clean --skip=publish

site: ## Serve the website in web/ on http://localhost:8000
	python3 -m http.server 8000 --directory web

license: ## Add Apache license headers to all Go files
	find . -type f -name '*.go' -exec addlicense -c "Simone Vellei" -l apache {} +
