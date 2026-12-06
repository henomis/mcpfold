# mcpfold — common tasks. Run "make help" for the list.

.DEFAULT_GOAL := check
.PHONY: help test race fmt vet lint check site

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

site: ## Serve the website in web/ on http://localhost:8000
	python3 -m http.server 8000 --directory web
