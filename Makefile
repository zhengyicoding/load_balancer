# Dev tools are pinned here and run via `go run pkg@version`; they are never in go.mod.
STATICCHECK_VERSION ?= v0.7.0
VEGETA_VERSION ?= v12.12.0

.PHONY: build test bench lint up down tla failover-test metrics-test discovery-test tf-plan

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

COMPOSE ?= docker compose -f deploy/docker/docker-compose.yml

up:
	$(COMPOSE) up -d --build --wait

down:
	$(COMPOSE) down --remove-orphans

tla:
	@echo "make tla: not implemented until M7" >&2; exit 1

# RETRY=off make failover-test runs the negative control (retry disabled).
failover-test:
	VEGETA_VERSION=$(VEGETA_VERSION) bench/failover.sh

# M5 acceptance: load run, then the routing-decision p99 from Prometheus.
metrics-test:
	VEGETA_VERSION=$(VEGETA_VERSION) bench/metrics.sh

# M6 acceptance: static hot-reload (add, remove, invalid write) under load.
discovery-test:
	VEGETA_VERSION=$(VEGETA_VERSION) bench/discovery.sh

tf-plan:
	@echo "make tf-plan: not implemented until M9" >&2; exit 1
