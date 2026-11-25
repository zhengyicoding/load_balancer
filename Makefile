# Dev tools are pinned here and run via `go run pkg@version`; they are never in go.mod.
STATICCHECK_VERSION ?= v0.7.0

.PHONY: build test bench lint up down tla failover-test tf-plan

build:
	go build -o bin/ ./cmd/...

test:
	go test -race ./...

bench:
	go test -bench=. -run='^$$' ./...

lint:
	@out="$$(gofmt -l .)"; \
	if [ -n "$$out" ]; then echo "gofmt needed on:"; echo "$$out"; exit 1; fi
	go vet ./...
	GOTOOLCHAIN=local go run honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION) ./...

up:
	@echo "make up: not implemented until M2" >&2; exit 1

down:
	@echo "make down: not implemented until M2" >&2; exit 1

tla:
	@echo "make tla: not implemented until M7" >&2; exit 1

failover-test:
	@echo "make failover-test: not implemented until M4" >&2; exit 1

tf-plan:
	@echo "make tf-plan: not implemented until M9" >&2; exit 1
