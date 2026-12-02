GO ?= go

.PHONY: run test test-redis cover bench lint fmt up stop loadtest

run: ## run one node against local Redis
	$(GO) run ./cmd/server

test: ## unit + integration tests on miniredis, race detector on
	$(GO) test -race -count=1 ./...

test-redis: ## also run against a real Redis (default localhost:6379)
	REDIS_TEST_ADDR=$${REDIS_TEST_ADDR:-localhost:6379} $(GO) test -race -count=1 ./...

cover:
	$(GO) test -coverprofile=coverage.out -coverpkg=./... ./...
	$(GO) tool cover -func=coverage.out | tail -1

bench: ## micro-benchmarks; the Redis ones need REDIS_TEST_ADDR
	$(GO) test -run '^$$' -bench . -benchmem ./...

lint:
	golangci-lint run

fmt:
	gofmt -w .

up: ## 3 nodes + nginx + Redis + dashboard + Prometheus + Grafana
	docker compose up -d --build

stop:
	docker compose stop

loadtest: ## k6 against the running cluster
	docker run --rm -i --network sentinel_sentinel -e TARGET=http://lb:8080 grafana/k6 run - < loadtest/k6.js
