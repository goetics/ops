.PHONY: check fmt lint test build

GOCACHE ?= /tmp/go-build
GOPATH ?= /tmp/go
export GOCACHE
export GOPATH

check:
	@test -f README.md && test -f LICENSE && test -f AGENTS.md && test -f .gitignore
	@! grep -En '\[If this repo|\[e\.g\.,' AGENTS.md README.md
	@if [ -f go.mod ]; then \
		command -v go >/dev/null 2>&1 || { echo "ERROR: go.mod exists but 'go' is not on PATH"; exit 1; }; \
		unformatted="$$(gofmt -l .)"; \
		if [ -n "$$unformatted" ]; then echo "Unformatted Go files:"; echo "$$unformatted"; exit 1; fi; \
		go vet ./...; \
		go test -race -count=1 ./...; \
	else \
		echo "Scaffold hygiene check passed (no go.mod yet)."; \
	fi

fmt:
	@gofmt -w .

lint:
	@go vet ./...

test:
	@go test -race -count=1 ./...

build:
	@mkdir -p bin
	@CGO_ENABLED=0 go build -trimpath -o bin/ops ./cmd/ops
