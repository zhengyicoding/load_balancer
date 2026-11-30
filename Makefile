# Dev tools are pinned here and run via `go run pkg@version`; they are never in go.mod.
STATICCHECK_VERSION ?= v0.7.0
VEGETA_VERSION ?= v12.12.0

.PHONY: build test bench lint up down tla tla-full tla-demo failover-test metrics-test discovery-test load-test soak-test tf-init tf-fmt tf-validate tf-plan tf-apply tf-destroy aws-spread aws-replace aws-rss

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

# M10 demo: only the retry-off model (about a second), with TLC's counterexample.
tla-demo:
	TLA_DEMO=1 tla/tlc.sh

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

# M9: Terraform for deploy/terraform. Credentials come only from the AWS CLI
# profile (never hard-coded); region is fixed to us-east-2 in the config.
# Instances clone and build TF_VAR_git_commit from GitHub, so tf-plan requires
# a clean tree whose HEAD is on origin.
#
# The AWS variables are target-specific: they apply only to the tf-* and aws-*
# targets (and their prerequisites), never to build/test/lint, so CI (which
# has no lb-project profile) and the Go tests don't see them.
TF_DIR ?= deploy/terraform
TF ?= terraform -chdir=$(TF_DIR)
AWS_TARGETS := tf-init tf-fmt tf-validate tf-plan tf-apply tf-destroy aws-spread aws-replace aws-rss
$(AWS_TARGETS): export AWS_PROFILE ?= lb-project
$(AWS_TARGETS): export AWS_REGION := us-east-2
$(AWS_TARGETS): export TF_VAR_git_commit ?= $(shell git rev-parse HEAD)

tf-init:
	$(TF) init -input=false

tf-fmt:
	$(TF) fmt -check -recursive -diff

tf-validate: tf-init
	$(TF) validate

tf-plan: tf-fmt tf-validate
	@if [ -n "$$(git status --porcelain)" ] && [ "$(ALLOW_DIRTY)" != 1 ]; then \
		echo "tf-plan: working tree is dirty; instances build $(TF_VAR_git_commit) from GitHub, not your tree (ALLOW_DIRTY=1 to plan anyway)" >&2; exit 1; fi
	@git fetch -q origin && git merge-base --is-ancestor $(TF_VAR_git_commit) origin/main || \
		{ echo "tf-plan: commit $(TF_VAR_git_commit) is not on origin/main; push it first" >&2; exit 1; }
	@aws sts get-caller-identity --query Arn --output text >/dev/null || \
		{ echo "tf-plan: AWS credentials for profile $(AWS_PROFILE) missing or expired; run: aws login --profile $(AWS_PROFILE)" >&2; exit 1; }
	$(TF) plan -input=false -out=m9.tfplan

# Applies the saved plan from tf-plan. Never run without the owner's approval.
tf-apply:
	@[ "$(CONFIRM)" = yes ] || { echo "tf-apply: set CONFIRM=yes (apply needs explicit approval)" >&2; exit 1; }
	$(TF) apply -input=false m9.tfplan

tf-destroy:
	@[ "$(CONFIRM)" = yes ] || { echo "tf-destroy: set CONFIRM=yes (destroy needs explicit approval)" >&2; exit 1; }
	$(TF) destroy -input=false -auto-approve

# M9 acceptance helpers (bench/aws/); they read Terraform outputs.
aws-spread:
	bench/aws/spread.sh

# Terminates one backend instance (ASG replaces it). Ask first.
aws-replace:
	bench/aws/replace.sh

aws-rss:
	VEGETA_VERSION=$(VEGETA_VERSION) bench/aws/rss.sh
