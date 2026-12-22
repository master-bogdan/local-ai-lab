.DEFAULT_GOAL := start

CLI := .local/bin/local-ai-lab
GO_FILES := $(shell find cmd internal -name '*.go' -type f)
RETIRED_TARGETS := install stop status logs doctor models comfy monitoring opencode index delete build help

.PHONY: start test check check-deploy $(RETIRED_TARGETS)

$(CLI): $(GO_FILES) go.mod go.sum
	@mkdir -p .local/bin
	@go build -trimpath \
		-ldflags "-X github.com/master-bogdan/local-ai-lab/internal/buildinfo.Commit=$$(git rev-parse --short=12 HEAD)" \
		-o $(CLI) ./cmd/local-ai-lab

start: $(CLI)
	@LOCAL_AI_LAB_APP_ROOT="$(CURDIR)" $(CLI) start

$(RETIRED_TARGETS):
	@printf '%s\n' 'Direct commands were removed. Run make start and use the interactive menu.'
	@exit 2

test:
	@go test ./...

check:
	@go mod tidy -diff
	@go mod verify
	@test -z "$$(gofmt -l cmd internal)" || (gofmt -l cmd internal; exit 1)
	@go vet ./...
	@go tool staticcheck ./...
	@go test -race ./...
	@go tool govulncheck ./...

check-deploy: export LOCAL_AI_DATA_DIR := /tmp/local-ai-lab-ci
check-deploy: export SEARXNG_SECRET := config-check
check-deploy: export GRAFANA_PASSWORD := config-check
check-deploy:
	@set -e; for overlay in deploy/compose.*.yaml deploy/upgrades/*.yaml; do \
		docker compose -f deploy/compose.yaml -f "$$overlay" config --quiet; \
	done
	@jq empty deploy/monitoring/grafana/dashboards/local-ai-lab.json
	@set -e; \
		image=$$(docker compose -f deploy/compose.yaml config --format json | jq -er '.services.prometheus.image'); \
		container=$$(docker create --network none --entrypoint /bin/promtool "$$image" check config /etc/prometheus/prometheus.yml); \
		trap 'docker rm -fv "$$container" >/dev/null' EXIT; \
		docker cp deploy/monitoring/prometheus/. "$$container:/etc/prometheus/"; \
		docker start -a "$$container"
