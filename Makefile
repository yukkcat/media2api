APP_VERSION := $(shell tr -d '\r\n' < VERSION)
GO_VERSION_LDFLAGS := -ldflags "-X main.version=$(APP_VERSION)"

.PHONY: bootstrap build generate init-db test sdk-example-test integration race vet run loadtest acceptance acceptance-compose

bootstrap:
	go run $(GO_VERSION_LDFLAGS) ./cmd/media2api bootstrap

build:
	go build $(GO_VERSION_LDFLAGS) ./cmd/media2api

generate:
	go generate ./...

init-db:
	go run $(GO_VERSION_LDFLAGS) ./cmd/media2api init-db

test:
	go test ./...

sdk-example-test:
	go test ./... -count=1
	cd examples/echo-provider && go test ./... -count=1
	cd examples/echo-client && go test ./... -count=1

integration:
	go test -count=1 ./internal/platform/postgres ./internal/platform/redis

race:
	go test -race ./...

vet:
	go vet ./...

run:
	go run $(GO_VERSION_LDFLAGS) ./cmd/media2api --role all

loadtest:
	go run ./cmd/media2api-loadtest $(LOADTEST_ARGS)

# Probe an already running disposable Compose topology. The command does not
# start, stop, or clean services; pass ACCEPTANCE_ARGS for endpoint/token data.
acceptance:
	go run ./cmd/media2api-acceptance $(ACCEPTANCE_ARGS)

acceptance-compose:
	bash scripts/acceptance-compose.sh
