# Dev tools are pinned here and run via `go run pkg@version`; they are never in go.mod.
STATICCHECK_VERSION ?= v0.7.0
VEGETA_VERSION ?= v12.12.0

.PHONY: build test bench lint up down tla tla-full failover-test metrics-test discovery-test load-test soak-test tf-plan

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

# M7: TLC on tla/LoadBalancer.tla (correct, retry-off, mutations, witnesses).
# Downloads a pinned, checksum-verified tla2tools.jar to bin/; needs Java 11+.
tla:
	tla/tlc.sh

# Slow: also checks that retry-off and each safety mutation violate nothing
# but their target (four more full 3 x 3 safety searches).
tla-full:
	TLA_FULL=1 tla/tlc.sh

# RETRY=off make failover-test runs the negative control (retry disabled).
failover-test:
	VEGETA_VERSION=$(VEGETA_VERSION) bench/failover.sh

# M5 acceptance: load run, then the routing-decision p99 from Prometheus.
metrics-test:
	VEGETA_VERSION=$(VEGETA_VERSION) bench/metrics.sh

# M6 acceptance: static hot-reload (add, remove, invalid write) under load.
discovery-test:
	VEGETA_VERSION=$(VEGETA_VERSION) bench/discovery.sh

# M8 acceptance: 1k/5k/10k rps x 3 reps against the LB and the no-LB baselines,
# vegeta in a container on the compose network, containers pinned to VM vCPUs.
load-test:
	VEGETA_VERSION=$(VEGETA_VERSION) bench/load.sh

# M8.5: 5k rps for 30 min on the pinned setup; leak verdict from the LB's
# goroutines, heap, fds and RSS (SOAK_DURATION=180 for a sanity run).
soak-test:
	VEGETA_VERSION=$(VEGETA_VERSION) bench/soak.sh

tf-plan:
	@echo "make tf-plan: not implemented until M9" >&2; exit 1
