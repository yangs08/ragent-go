GO ?= go

.PHONY: run migrate db-up db-down test vet build fmt tidy

run:
	$(GO) run ./cmd/server

migrate:
	$(GO) run ./cmd/server -migrate

db-up:
	docker compose -f deploy/compose.yaml up -d

db-down:
	docker compose -f deploy/compose.yaml down

test:
	$(GO) test -race -timeout=45s ./...

vet:
	$(GO) vet ./...

build:
	$(GO) build -o bin/ragent-server ./cmd/server

fmt:
	$(GO) fmt ./...

tidy:
	$(GO) mod tidy
